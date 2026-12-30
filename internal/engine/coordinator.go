package engine

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/backoff"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/storage"
)

const (
	attemptLimit = 30 * time.Second
	tunnelLimit  = 15 * time.Second
	secondLook   = time.Second            // before one failed check counts
	unprovenGap  = 3 * time.Second        // to the next look at a guard that was not seen at work, and longer every time
	quickLooks   = 4                      // until it is looked at like everything else
	renewTries   = 3                      // times that a guard is set again at once
	renewGap     = 30 * time.Second       // after them, doubled every time
	renewRest    = 2 * time.Minute        // when it has helped
	countLimit   = 250 * time.Millisecond // to read the counters of the tunnel
	guardLimit   = 3 * time.Second        // to look at the guard; a Mac starts ten programs for that
)

// coordinator is what the one goroutine that changes the system knows. Nobody
// else touches it, except for busy and consent.
type coordinator struct {
	want *target // what should be up; nil means nothing
	cur  *link   // what is up and proven
	back *link   // where to return to when a change does not work
	last *link   // the link our guard was made for
	// guard is the plan the guard was given last, for as long as it has to stay
	// in place. Checking it against another one would report a difference that is
	// not there.
	guard *platform.Plan
	// shut says that the guard in place lets no application out. It ends before
	// a call that opens the guard, and begins after one that closed it.
	shut bool
	// theirs says that somebody else changed the guard. Then a person decides
	// about it, and until then nobody touches it.
	theirs bool
	// renewals counts how often the guard of a connection that goes on without
	// it was set again, and unproven the looks in a row that did not see it work.
	renewals  int
	renewedAt time.Duration
	unproven  int

	op      string // running operation
	then    *hooks // what depends on how it ends
	was     bool   // want was up since it was asked for
	tries   int
	retryAt time.Duration // 0 when nothing is planned

	pauseEnd  time.Duration
	pauseWall time.Time
	paused    *link // what was up before the pause
	bare      bool  // the guard was set without a tunnel, and none was made since

	nextCheck   time.Duration
	nextProof   time.Duration // when to look at a guard again that was not seen working
	proofs      int           // and how often that was done
	nextFlow    time.Duration
	silence     bool          // the next check is because nothing comes back
	lateSince   time.Duration // since when no name is answered, 0 when they are
	quietSince  time.Duration // since when the tunnel brings nothing in such checks
	quietAt     uint64        // and what it had brought until then
	nextAddress time.Duration
	addressFail int
	owed        bool          // the address is to be asked for, and no check has got that far
	names       names         // what was wrong about them, until the right answer comes
	made        bool          // the last attempt made its tunnel, so it can be looked at
	rule        string        // the strict profile that is to connect by itself, and could not even begin
	asked       bool          // a person asked for this attempt
	nextSpent   time.Duration // when to note again how much of the exceptions is used up
	portal      bool          // the network had a sign-in page
	nameBy      time.Duration // until when a Wi-Fi network has time to tell who it is
	nameless    bool          // it did not
	dnsOwner    string        // whose names are in the resolver's memory

	refused bool     // the gateway no longer offers what is wanted
	found   struct { // what the name of an exit led to when it was last looked up
		name string
		at   []netip.AddrPort
	}
	pathTries int

	known   map[string]string // addresses of exits by name, as they are stored
	busy    chan struct{}
	consent consent
	request onRequest
}

// hooks belong to an operation that changed settings together with the
// connection: they are kept when it works and taken back when it does not.
// What they return closes when the settings are stored and shown.
type hooks struct {
	ok, failed func() (stored <-chan struct{})
}

// settled ends the running operation and runs what depends on it.
//
// Whoever hears of the end may read the state at once, so the model has to be
// right before this is called.
func (e *Engine) settled(result, reason string) {
	c := &e.co
	op, h := c.op, c.then
	c.op, c.then = "", nil
	var stored <-chan struct{}
	if h != nil && result == "ok" && h.ok != nil {
		stored = h.ok()
	}
	if h != nil && result != "ok" && h.failed != nil {
		stored = h.failed()
	}
	e.finishAfter(stored, op, result, reason)
}

// finishAfter ends an operation once the settings that go with it are stored.
// The coordinator does not wait for that itself: a request that is being stored
// may be waiting for the coordinator.
func (e *Engine) finishAfter(stored <-chan struct{}, op, result, reason string) {
	if stored == nil {
		e.finish(op, result, reason)
		return
	}
	e.bg(func() { <-stored; e.finish(op, result, reason) })
}

func (c *coordinator) init(*Engine) {
	c.busy = make(chan struct{}, 1)
	c.known = map[string]string{}
}

func (e *Engine) run() {
	// The first start of a new program can take seconds, because the system may
	// check it. Asking now means that no connection has to wait for that.
	e.o.Resolver.Program()
	e.unfinishedPolicy()
	e.recover()
	e.bg(e.observe)
	e.bg(e.sweepSecrets)
	e.bg(e.upkeep)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		if j := e.take(); j != nil {
			j.run()
			continue
		}
		if evs, moved := e.takeEvents(); len(evs) > 0 {
			e.react(evs, moved)
			continue
		}
		if todo := e.takeTodo(); len(todo) > 0 {
			for _, f := range todo {
				f()
			}
			continue
		}
		timer.Reset(e.due())
		select {
		case <-e.ctx.Done():
			return
		case <-e.jobs.wake:
		case <-e.o.Resolver.Changed():
			e.resolverChanged()
		case <-timer.C:
		}
	}
}

// attempt brings a target up and proves it. On success the link is committed.
// On failure everything stays as it is at that point; the caller decides.
func (e *Engine) attempt(base context.Context, op string, t target) (failed *failure) {
	c := &e.co
	ctx, whole, done := withLimit(base, nil, attemptLimit)
	defer done()
	var back func() // shows again what was shown before the guard was opened
	defer func() {
		if failed == nil {
			return
		}
		if !failed.untouched && !c.shut && e.mustStop(c.last, failed) {
			e.update(e.stop(c.last))
		}
		if back != nil {
			back()
		}
		if e.jn() != nil {
			// An open entry at the next start means that the agent died in here.
			e.settle()
		}
	}()
	if op == "" { // the way back has no operation of its own, the journal needs a name
		op = randomID("op")
	}
	ctx = e.withPrompt(ctx, op, whole)
	e.stage(op, "PREFLIGHT")
	links, f := e.links(ctx, t)
	if f != nil {
		return f.before()
	}
	if f := e.barred(links[0]); f != nil {
		return f.before()
	}
	var l *link
	for _, l = range links {
		// What was closed stays closed until this has been checked, also in manual
		// mode.
		l.hold = l.hold || l.canHold && c.shut
		plan := l.plan
		plan.OperationID, plan.Generation, plan.Hold = op, e.generation(), l.hold
		if err := e.system(ctx, func(ctx context.Context) error { return e.o.Adapter.Prepare(ctx, plan, e.recorder(op)) }); err != nil {
			if f = failedWith(ctx, err); f.detail == "NO_ROUTE_TO_EXIT" {
				continue
			}
			return f.before()
		}
		f = nil
		break
	}
	if f != nil {
		return f.before()
	}
	l.plan.OperationID, l.plan.Generation = op, e.generation()

	e.stage(op, "PREPARING")
	if f := e.intend(op, t); f != nil {
		return f.before()
	}
	e.show(phaseConnecting, l)

	// The resolver is a process of its own and changes nothing on the system,
	// so it can start while the guard is put in place.
	ready := make(chan error, 1)
	if l.local() {
		rc, cancel := context.WithCancel(ctx)
		finished := make(chan struct{})
		go func() { defer close(finished); defer crash.Report(); ready <- e.startResolver(rc, l) }()
		defer func() { cancel(); <-finished }()
	} else {
		ready <- nil
	}

	held := l.plan
	held.Hold = l.hold
	c.last = l
	if err := e.protect(ctx, op, held); err != nil {
		return failedWith(ctx, err)
	}
	e.stage(op, "GUARDED")
	if l.mode() != ModeFilters {
		if f := e.proveBlock(ctx, l, held); f != nil {
			return f
		}
	}
	select {
	case err := <-ready:
		if err != nil {
			return e.dnsFailure(ctx, err)
		}
	case <-ctx.Done():
		return failedWith(ctx, context.Cause(ctx))
	}
	if l.mode() == ModeFilters {
		// Nothing may point at a resolver that does not answer.
		if err := e.o.Resolver.Check(ctx); err != nil {
			return e.dnsFailure(ctx, err)
		}
	}

	e.stage(op, "TUNNELING")
	actx, part, partDone := withLimit(ctx, whole, tunnelLimit)
	c.bare = false
	err := e.system(e.withPrompt(actx, op, part), func(ctx context.Context) error { return e.o.Adapter.Activate(ctx, held, e.recorder(op)) })
	e.co.made = err == nil
	if err != nil {
		f := failedWith(actx, err)
		partDone()
		return f
	}
	partDone()
	l.around = held.LAN

	e.stage(op, "VERIFYING")
	e.show(phaseChecking, l)
	began := e.mono()
	before, counted := e.received(ctx)
	found := e.check(ctx, l, held, true)
	if ctx.Err() != nil {
		return failedWith(ctx, context.Cause(ctx))
	}
	bad := found.judge()
	if unanswered(bad) && l.mode() != ModeFilters {
		// The handshake from before the tunnel fell silent still counts here.
		if e.quiet(ctx, began, before, counted) >= deadLimit {
			bad = e.noHandshake(found)
		}
	}
	e.learned(l, found)
	if bad != nil {
		return bad
	}
	if f := addressFailure(l, found.ip); f != nil {
		return f
	}

	e.stage(op, "COMMITTING")
	e.countFrom(ctx)
	if l.hold {
		// From here on applications may use the tunnel. A newer request ends ctx,
		// and then this call is not made any more. The call may also work although
		// its answer comes too late. When this does not become the connection, the
		// guard is closed again above.
		back = e.opening()
		if err := e.protect(ctx, op, l.plan); err != nil {
			return failedWith(ctx, err)
		}
	}
	if !e.commitLink(ctx, op, l, found) {
		return &failure{interrupted: true}
	}
	return nil
}

// opening ends "blocked" before the guard is opened, so that nobody reads it
// while applications get through. What it returns takes that back.
func (e *Engine) opening() (back func()) {
	e.mu.Lock()
	phase, reason := e.m.f.phase, e.m.f.reason
	e.mu.Unlock()
	e.update(func(m *model) { m.f.phase, m.f.reason = phaseChecking, "" })
	return func() { e.update(func(m *model) { m.f.phase, m.f.reason = phase, reason }) }
}

// barred keeps an attempt from starting where it could only find out something
// by letting applications out: the system cannot hold them back alone, and the
// last answer was wrong. Then a person decides whether to try.
func (e *Engine) barred(l *link) *failure {
	switch {
	case !l.strict() || l.canHold || e.co.asked:
		return nil
	case e.seenWrong(l):
		return &failure{reason: ReasonMismatch}
	case e.co.names.wrong() != "":
		return broken(ReasonDNS, e.co.names.wrong())
	}
	return nil
}

// protect puts the guard in place, or changes it. Nothing else does.
func (e *Engine) protect(ctx context.Context, op string, plan platform.Plan) error {
	c := &e.co
	c.guard = &plan
	shuts := closes(plan)
	if !shuts && c.shut {
		c.shut = false
		e.update(func(m *model) {
			p := m.f.proofs[CheckBlock]
			p.shut = false
			m.f.set(CheckBlock, p)
		})
	}
	err := e.system(ctx, func(ctx context.Context) error { return e.o.Adapter.Guard(ctx, plan, e.recorder(op)) })
	if err == nil {
		c.shut = shuts
	}
	return err
}

// addressFailure decides whether the answer about the public address stops the
// connection. A wrong address does in strict mode, a missing one only when the
// profile says so.
func addressFailure(l *link, a addresses) *failure {
	switch {
	case a.status == ipMismatch && (l.strict() || l.needsIP()):
		return &failure{reason: ReasonMismatch}
	case !l.needsIP() || a.status == ipVerified || a.status == ipMismatch || l.skipIP:
		return nil
	case a.status == ipObserved:
		return &failure{reason: ReasonUnconfirmed}
	}
	return &failure{reason: ReasonVerifier}
}

func (e *Engine) withPrompt(ctx context.Context, op string, l *limit) context.Context {
	return platform.WithPrompt(ctx, func(open bool) {
		l.hold(open)
		e.prompt(op, open)
	})
}

func (e *Engine) generation() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.generation
}

func (e *Engine) recorder(op string) platform.Recorder { return e.jn().Recorder(op) }

// intend writes down what is about to happen, before it does.
func (e *Engine) intend(op string, t target) *failure {
	if !slices.ContainsFunc(e.jn().Pending(), func(p journal.Op) bool { return p.ID == op }) {
		if err := e.jn().Begin(journal.Op{ID: op, Kind: "connect", Generation: e.generation(), StartedAt: e.now()}); err != nil {
			return &failure{reason: "STORAGE_FULL"}
		}
	}
	return e.desire(t)
}

// desire writes down what has to be up after a restart.
func (e *Engine) desire(t target) *failure {
	d := journal.Desired{Mode: t.mode(), ProfileID: t.profile.ProfileID, ExitID: t.exit, Strict: t.strict(), Boot: e.o.Boot}
	if e.jn().Desired() != d {
		if err := e.jn().SetDesired(d); err != nil {
			return &failure{reason: "STORAGE_FULL"}
		}
	}
	return nil
}

// settle closes the open entries of the journal: what is on the system now is
// known and wanted.
func (e *Engine) settle() {
	for _, p := range e.jn().Pending() {
		_ = e.jn().End(p.ID)
	}
}

func (e *Engine) dnsFailure(ctx context.Context, err error) *failure {
	if ctx.Err() != nil {
		return failedWith(ctx, context.Cause(ctx))
	}
	detail := dnsDetail(err)
	e.mu.Lock()
	e.m.dnsTrouble = map[string]string{"DNS_PORT_IN_USE": "port-in-use", "DNS_PROGRAM_MISSING": "missing"}[detail]
	// Attempts may go on for minutes with the general reason alone.
	e.m.f.set(CheckDNS, proof{status: failed, detail: detail, wall: e.now(), at: e.mono(), ttl: localTTL})
	e.mu.Unlock()
	return broken(ReasonDNS, detail)
}

// startResolver gets the local resolver ready. Another profile gets a fresh
// one, so no answer of the old profile is left.
func (e *Engine) startResolver(ctx context.Context, l *link) error {
	owner := l.profile.ProfileID + "\x00" + l.exit
	if err := e.o.Resolver.SetRules(ctx, e.activeLists(), e.exceptions()); err != nil {
		return err
	}
	if err := e.o.Resolver.Start(ctx, l.provider, e.co.dnsOwner != owner); err != nil {
		return err
	}
	e.co.dnsOwner = owner
	e.mu.Lock()
	e.m.dnsTrouble = ""
	e.mu.Unlock()
	return e.o.Resolver.CheckFilter(ctx)
}

// exceptions are the names a person let through for a while.
func (e *Engine) exceptions() []dns.Exception {
	e.mu.Lock()
	defer e.mu.Unlock()
	return exceptionsOf(e.m.leases)
}

// proveBlock checks the guard alone. The rest of the answer is not waited for:
// the new tunnel does not exist yet.
func (e *Engine) proveBlock(ctx context.Context, l *link, plan platform.Plan) *failure {
	b, ok := e.askBlock(ctx, plan)
	if interrupted(ctx) {
		return &failure{interrupted: true}
	}
	if !ok {
		return nil // no answer in time; it is checked again before the end
	}
	e.update(func(m *model) {
		// What passed was about the last tunnel. What failed is why there is none,
		// and stays until a new check says something else.
		kept := map[string]proof{CheckBlock: b}
		for name, p := range m.f.proofs {
			if name != CheckBlock && p.status == failed {
				kept[name] = p
			}
		}
		m.f.proofs = kept
	})
	if b.status == failed && l.strict() {
		return broken(ReasonBlock, b.detail)
	}
	return nil
}

// show changes the phase while a target comes up. A connection that was lost
// keeps saying that traffic is stopped until it is proven to be back.
func (e *Engine) show(p phase, l *link) {
	e.update(func(m *model) {
		m.f.mode = l.mode()
		if e.co.was && m.f.phase == phaseBlocked {
			return
		}
		m.f.phase = p
		if p == phaseChecking {
			m.f.reason = ""
			for _, c := range required(l, nil) {
				if p, ok := m.f.proofs[c]; !ok || c != CheckBlock && p.status == failed {
					m.f.set(c, proof{status: pending, at: e.mono(), ttl: attemptLimit})
				}
			}
			if val(m.prefs.ExitIPVerifierURL) != "" && l.mode() != ModeFilters && l.mode() != ModeHome {
				m.f.exitIP = ipPending
			}
		}
	})
}

func (f *facts) withoutFailures() map[string]proof {
	n := make(map[string]proof, len(f.proofs))
	for c, p := range f.proofs {
		if p.status != failed || c == CheckBlock {
			n[c] = p
		}
	}
	return n
}

func (f *facts) set(check string, p proof) {
	n := make(map[string]proof, len(f.proofs)+1)
	for k, v := range f.proofs {
		n[k] = v
	}
	n[check] = p
	f.proofs = n
}

// commitLink makes a proven link the current one, as one step everybody sees.
// It refuses when something newer was asked for or the network changed since:
// both end ctx under the same lock.
func (e *Engine) commitLink(ctx context.Context, op string, l *link, f findings) bool {
	c := &e.co
	e.mu.Lock()
	if interrupted(ctx) {
		e.mu.Unlock()
		return false
	}
	m := &e.m
	// The gateway may have spoken up while this attempt ran. That question is
	// answered after it, not by it.
	m.f = facts{phase: phaseActive, mode: l.mode(), exitIPNeeded: l.needsIP(), exitIPSkipped: l.skipIP, asking: m.f.asking}
	m.desired, m.pausedUntil, m.link, m.gatewayFilters, m.owner = l.mode(), time.Time{}, l.target, l.filters, l.by
	m.activeProfile, m.activeExit = l.profile.ProfileID, l.exit
	m.workedOn = m.network.ID
	m.requestedProfile, m.requestedExit = "", ""
	m.answeredBy, m.filtering = answerer(l.target), l.local()
	e.adopt(m, l, f)
	e.refresh()
	e.mu.Unlock()
	c.cur, c.last, c.back, c.was, c.tries, c.retryAt, c.lateSince, c.quietSince = l, l, nil, true, 0, 0, 0, 0
	c.want = &l.target
	c.addressFail, c.owed, c.asked, c.unproven = 0, false, false, 0
	if !l.strict() && l.mode() != ModeFilters && f.proofs[CheckBlock].status != pass {
		c.unproven = 1
	}
	e.askNext(l, f.ip)
	e.settle()
	if !l.local() {
		e.stopResolver()
	}
	if op == c.op {
		e.settled("ok", "")
	}
	e.planChecks()
	e.rememberAddress(l)
	return true
}

func answerer(t target) string {
	switch {
	case t.local():
		return "local"
	case t.mode() != ModeDirect:
		return "gateway"
	}
	return "tunnel"
}

// adopt writes new findings into the model. The caller holds mu.
func (e *Engine) adopt(m *model, l *link, f findings) {
	m.f.required, m.f.reason = f.required, ""
	proofs := e.sinceThen(f.proofs)
	if f.ip.status == "" { // it was not asked this time
		if p, ok := m.f.proofs[CheckExitIP]; ok {
			proofs[CheckExitIP] = p
		}
	} else {
		m.f.exitIP = f.ip.status
		m.saw(l.exit, f.ip)
		if p, ok := e.addressProof(l, f.ip); ok {
			proofs[CheckExitIP] = p
		}
	}
	// The address service was reached through the exit, so the families it saw
	// are carried on there, for as long as its answer counts.
	if proofs[CheckExitIP].fresh(e.mono()) && !m.seen.old {
		for c, seen := range map[string]netip.Addr{CheckV4: m.seen.v4, CheckV6: m.seen.v6} {
			if p, ok := proofs[c]; ok && p.detail == detailNoAnswer && seen.IsValid() {
				p.detail = ""
				proofs[c] = p
			}
		}
	}
	m.f.proofs = proofs
	if x := m.exits[l.exit]; x != nil {
		x.health, x.checkedAt = "up", e.now()
		if f.ip.status != "" && f.ip.status != ipUnreachable && f.ip.status != ipPending {
			x.ip = f.ip.status
		}
	}
}

func (e *Engine) addressProof(l *link, a addresses) (proof, bool) {
	status, detail, ok := a.proven()
	return proof{status: status, detail: detail, wall: e.now(), at: e.mono(), ttl: 2*e.addressEvery(l) + time.Minute}, ok
}

// learned shows what an attempt found even when it did not work out.
func (e *Engine) learned(l *link, f findings) {
	e.update(func(m *model) { e.learn(m, l, f) })
}

// sinceThen keeps a look at a closed guard from counting for one that has been
// opened after it.
func (e *Engine) sinceThen(proofs map[string]proof) map[string]proof {
	if p := proofs[CheckBlock]; p.shut && !e.co.shut {
		p.shut = false
		proofs[CheckBlock] = p
	}
	return proofs
}

func (e *Engine) learn(m *model, l *link, f findings) {
	m.f.proofs = e.sinceThen(f.proofs)
	if f.ip.status != "" {
		m.f.exitIP = f.ip.status
		m.saw(l.exit, f.ip)
		if p, ok := e.addressProof(l, f.ip); ok {
			m.f.set(CheckExitIP, p)
		}
	}
	if x := m.exits[l.exit]; x != nil && f.proofs[CheckTunnel].status == failed {
		x.health, x.checkedAt = "down", e.now()
	}
}

// connect is what a request to connect or to switch does.
func (e *Engine) connect(op string, t target) func() { return e.bring(op, t, true) }

// bring begins with another target. asked says that a person wants it now, and
// not a rule they made once.
func (e *Engine) bring(op string, t target, asked bool) func() {
	return func() {
		c := &e.co
		e.stopMeasuring()
		e.replaceOp(op)
		// While traffic is stopped after a loss, another attempt that fails must
		// not end with an open connection.
		blocked := c.was && c.cur == nil && (c.guard != nil || e.holding())
		switch {
		case !asked && t.strict():
			c.back = nil // filters without a VPN, and those would leave everything open
		case c.cur != nil:
			c.back = c.cur
		case !asked && c.want != nil:
			c.back = &link{target: *c.want, down: true} // filters that were just made again
		}
		// Connecting during a pause ends it, and a pause ends closed. Filters never
		// stopped any traffic, so after them this is a first connection.
		over := c.pauseEnd != 0 && t.mode() != ModeFilters && c.paused.mode() != ModeFilters
		c.want, c.cur, c.was, c.tries, c.pauseEnd, c.refused = &t, nil, blocked || over, 0, 0, false
		c.nextProof, c.proofs = 0, 0
		c.asked, c.owed, c.names, c.rule, c.made = asked, false, names{}, "", false
		c.renewals, c.unproven = 0, 0
		e.update(func(m *model) { m.f.proofs = m.f.withoutFailures() }) // they are about another target
		if over {
			e.close(t, c.paused)
		} else if !asked && t.strict() {
			e.byItself(op, t)
		}
		e.try()
	}
}

// replaceOp makes op the running operation and ends the one before.
func (e *Engine) replaceOp(op string) {
	if e.co.op != "" && e.co.op != op {
		e.settled("cancelled", "")
	}
	e.co.op = op
}

// try makes one attempt for what is wanted and decides what follows.
func (e *Engine) try() {
	c := &e.co
	c.retryAt = 0
	ctx, done := e.begin(true)
	f := e.attempt(ctx, c.op, *c.want)
	moved := errors.Is(context.Cause(ctx), errMoved)
	done()
	switch {
	case c.cur != nil:
		return
	case moved, f.interrupted:
		// A failure on the way says nothing about the network we are on now.
		// Whoever interrupted takes over, or this goes on.
		c.retryAt = e.mono() + 1
		return
	}
	if e.portal() && (f.reason == ReasonTunnel || f.reason == ReasonOffline || f.reason == "TIMEOUT") {
		f = broken(ReasonPortal, f.detail)
	} else if f.detail == detailSilent && e.maybePortal() {
		f.detail = detailSilentWifi
	}
	if c.back != nil {
		told := func() { e.settled("error", f.exact()) }
		if f.untouched && !c.back.down {
			// Nothing was changed, so what was up still is.
			c.cur, c.want, c.back = c.back, &c.back.target, nil
			c.was = true
			if !c.cur.local() {
				e.stopResolver()
			}
			e.reshow()
			told()
			return
		}
		e.goBack(told)
		return
	}
	c.tries++
	wait, more := backoff.Delay(c.tries, jitter())
	if more && f.retry() {
		c.retryAt = e.mono() + wait
		e.update(func(m *model) {
			m.f.reason = f.shown(c.was)
			if c.was {
				m.f.phase = phaseBlocked
			} else {
				m.f.phase = phaseConnecting
			}
		})
		return
	}
	e.giveUp(f)
}

// giveUp ends the attempts. From now on a person or another network decides.
func (e *Engine) giveUp(f *failure) {
	c := &e.co
	c.asked = false
	defer e.settled("error", f.exact())
	switch {
	case !e.holding() && !c.was:
		// Nothing was changed, so nothing is left to protect or to undo.
		c.want, c.last, c.guard, c.shut = nil, nil, nil, false
		e.forget()
		e.stopResolver()
		e.idle(f)
	case c.want.strict() || c.was:
		e.update(func(m *model) { m.f.phase, m.f.reason = phaseBlocked, f.shown(false) })
		e.planChecks()
	default:
		c.want = nil
		e.release(f)
	}
}

// idle shows that nothing is up. A refusal by the system is shown as an error,
// everything else as "off", with the reason next to it.
func (e *Engine) idle(f *failure) {
	e.update(func(m *model) {
		m.clear()
		e.free()
		if f != nil {
			m.f.reason = f.exact()
			if f.reason == "PERMISSION_DENIED" || f.reason == "INTERNAL" {
				m.f.phase, m.f.reason = phaseFailed, f.reason
			}
		}
	})
}

// clear resets everything that belongs to a connection.
func (m *model) clear() {
	m.f = facts{phase: phaseIdle, exitIP: ipNotConfigured}
	m.desired, m.answeredBy, m.filtering, m.pausedUntil = ModeOff, "system", false, time.Time{}
	m.activeProfile, m.activeExit, m.requestedProfile, m.requestedExit = "", "", "", ""
	m.seen, m.seenAt = addresses{}, ""
}

// saw keeps what the address service said about an exit, so that a person can
// accept it. When nobody says anything now, a wrong address is still the last
// thing that was said.
func (m *model) saw(exit string, a addresses) {
	if !a.old {
		m.seen, m.seenAt = a, exit
	}
	m.seen.old = a.old
}

// forget records that nothing is wanted any more.
func (e *Engine) forget() bool {
	if e.jn().Desired().Mode == ModeOff {
		return true
	}
	return e.jn().SetDesired(journal.Desired{Mode: ModeOff, Boot: e.o.Boot}) == nil
}

// goBack returns to the link that was up before. The guard stays the whole
// time, so nothing gets out in between.
func (e *Engine) goBack(told func()) {
	c := &e.co
	l := c.back
	c.back = nil
	c.want, c.was, c.tries = &l.target, true, 0
	e.update(func(m *model) {
		m.f.phase, m.f.reason = phaseConnecting, ""
		m.requestedProfile, m.requestedExit = "", ""
		if e.jobs.next == nil {
			m.owner = l.by
		}
	})
	e.keepOwner()
	told()
	ctx, done := e.begin(true)
	f := e.attempt(ctx, "", l.target)
	done()
	switch {
	case f == nil:
	case f.interrupted:
		c.retryAt = e.mono() + 1
	default:
		e.lost(l, f, nil)
	}
}

// reshow makes the model say again what the coordinator knows. It is needed
// when a request already changed what people see and then did not run.
func (e *Engine) reshow() {
	c := &e.co
	if c.want == nil {
		e.idle(nil)
		return
	}
	e.update(func(m *model) {
		m.desired = c.want.mode()
		m.requestedProfile, m.requestedExit = c.want.profile.ProfileID, c.want.exit
		switch {
		case c.cur != nil:
			m.f.phase, m.f.reason = phaseActive, ""
			m.requestedProfile, m.requestedExit = "", ""
		case c.pauseEnd != 0:
			m.f.phase, m.pausedUntil = phasePaused, c.pauseWall
		case c.was:
			m.f.phase = phaseBlocked
		default:
			m.f.phase = phaseConnecting
		}
	})
}

// lost is called when something that has to be true is not true any more, and
// the agent starts to bring the tunnel back. That can end before an attempt has
// touched the guard, so whoever has to wait is held back here. found is what
// told, if a check did. It is shown together with what follows from it.
func (e *Engine) lost(l *link, f *failure, found *findings) {
	c := &e.co
	c.cur, c.tries, c.was, c.owed, c.asked = nil, 0, true, false, false
	guard := func(*model) {}
	if e.mustStop(l, f) {
		guard = e.stop(l)
	}
	c.retryAt = e.mono() + 1
	e.update(func(m *model) {
		if found != nil {
			e.learn(m, l, *found)
		}
		guard(m) // the check saw the one from before
		m.f.phase, m.f.reason = phaseBlocked, orElse(f.reason, ReasonTunnel)
		if m.f.reason == ReasonBlock && m.f.proofs[CheckBlock].status == pass {
			m.f.reason = ReasonTampered // it was not there, and now it is
		}
	})
	e.replaceOp(e.startOp("connect").OperationID)
}

// release takes everything of ours off the system and only then says so.
func (e *Engine) release(why *failure) bool {
	c := &e.co
	e.update(func(m *model) { m.f.phase, m.f.reason = phaseDisconnecting, "" })
	ok := e.forget()
	ctx, done := e.begin(false)
	defer done()
	f := e.teardown(ctx, false)
	if f != nil && f.interrupted {
		return false
	}
	if f != nil {
		e.stuck(f)
		return false
	}
	if ok = ok || e.forget(); !ok {
		// Nothing is stopped any more, but the next start would do what was wanted
		// before. Nobody may read that all is over.
		why = &failure{reason: "STORAGE_FULL"}
	}
	e.settle()
	c.cur, c.back, c.last, c.guard, c.shut, c.theirs, c.quietSince, c.names, c.rule = nil, nil, nil, nil, false, false, 0, names{}, ""
	e.stopResolver()
	e.idle(why)
	return ok
}

// stopResolver also gives back a port that was only reserved.
func (e *Engine) stopResolver() {
	e.o.Resolver.Stop()
	e.co.dnsOwner = ""
}

// teardown restores what the journal lists, and without a record what carries
// our mark. It succeeds when nothing of ours is left.
func (e *Engine) teardown(ctx context.Context, override bool) *failure {
	var states []platform.ResourceState
	var err error
	for range 2 {
		rs := e.jn().Resources()
		if len(rs) == 0 {
			left, err := e.leftovers(ctx)
			if err == nil && len(left) == 0 {
				return nil
			}
			if f := e.undo(ctx, e.co.op, nil, override); f != nil {
				return f
			}
			if left, _ = e.leftovers(ctx); len(left) == 0 {
				return nil
			}
			return &failure{reason: ReasonConflict} // the guard of somebody else
		}
		op := e.co.op
		states, err = ask(ctx, e, func(ctx context.Context) ([]platform.ResourceState, error) {
			return e.o.Adapter.Restore(ctx, rs, override, e.recorder(op))
		})
		if interrupted(ctx) {
			return &failure{interrupted: true}
		}
		if err == nil {
			break
		}
	}
	if err != nil {
		return failedWith(ctx, err)
	}
	if slices.ContainsFunc(states, func(s platform.ResourceState) bool {
		return s.State == "changed-by-other" && s.Resource.Kind == "firewall"
	}) {
		states = e.clearMarked(ctx, states)
	}
	if len(e.jn().Owned()) == 0 {
		return nil
	}
	if interrupted(ctx) {
		return &failure{interrupted: true}
	}
	if slices.ContainsFunc(states, func(s platform.ResourceState) bool { return s.State == "changed-by-other" }) {
		return &failure{reason: ReasonConflict}
	}
	return broken("INTERNAL", "STILL_THERE")
}

// clearMarked is for a guard in which somebody changed something. What carries
// our mark is still ours, and nobody gets out before it is gone. The adapter
// leaves the rules of others alone, and what they put in place stays in states.
func (e *Engine) clearMarked(ctx context.Context, states []platform.ResourceState) []platform.ResourceState {
	calls, rec := adapterCalls{e}, e.recorder(e.co.op)
	_ = calls.RemoveOwned(ctx) // only the look afterwards tells what is gone
	now, err := calls.Inspect(ctx, e.jn().Resources())
	if err != nil {
		return states
	}
	return slices.DeleteFunc(now, func(s platform.ResourceState) bool {
		return s.State == "missing" && rec.Released(s.Resource.ID) == nil
	})
}

// stuck shows that the system could not be put back.
func (e *Engine) stuck(f *failure) {
	e.co.cur, e.co.want, e.co.back, e.co.last, e.co.guard, e.co.shut, e.co.theirs, e.co.rule = nil, nil, nil, nil, nil, false, false, ""
	e.update(func(m *model) {
		m.clear()
		e.free()
		m.f.phase, m.f.reason = phaseFailed, f.reason
	})
	e.announceRecovery()
}

// disconnect is what a request to disconnect does. It always runs, also when
// nothing can be written down any more.
func (e *Engine) disconnect(op string, filters *target) func() {
	return func() {
		c := &e.co
		e.replaceOp(op)
		c.retryAt, c.pauseEnd, c.tries = 0, 0, 0
		e.stage(op, "DISCONNECTING")
		if filters != nil {
			// Straight from one to the other, so names stay filtered.
			e.connect(op, *filters)()
			return
		}
		c.want = nil
		if e.jn() == nil {
			e.stuck(broken(ReasonJournal, ""))
			e.settled("error", ReasonJournal)
			return
		}
		if !e.release(nil) {
			if c.op == op && e.pendingJob() {
				return // somebody asked for something newer
			}
			e.settled("error", e.reason())
			return
		}
		e.settled("ok", "")
	}
}

func (e *Engine) pendingJob() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.jobs.next != nil
}

func (e *Engine) reason() string {
	_, r := e.state()
	return r
}

func (e *Engine) state() (string, string) {
	s := e.current().snap
	return s.State, val(s.ReasonCode)
}

// cancelWork stops an attempt and returns to what was there before it.
func (e *Engine) cancelWork(op, victim string) func() {
	return func() {
		c := &e.co
		if c.op != victim {
			// It ended, or never began, while this request was on its way.
			e.reshow()
			e.finish(op, "ok", "")
			return
		}
		told := func() { e.settled("cancelled", "") }
		c.retryAt, c.tries = 0, 0
		switch {
		case c.back != nil:
			e.goBack(told)
		case c.was && c.want != nil:
			// The person stopped the repeated attempts. The guard stays.
			e.update(func(m *model) { m.f.phase = phaseBlocked })
			told()
			e.planChecks()
		default:
			c.want = nil
			e.update(func(m *model) {
				m.f.phase, m.f.reason = phaseDisconnecting, ""
				m.requestedProfile, m.requestedExit = "", ""
			})
			told()
			c.op = op
			e.release(nil)
			c.op = ""
		}
		if state, reason := e.state(); state == StateError {
			e.finish(op, "error", reason)
			return
		}
		e.finish(op, "ok", "")
	}
}

// pause takes the protection away for a while because the person said so.
func (e *Engine) pause(op string, d time.Duration) func() {
	return func() {
		c := &e.co
		if c.cur == nil {
			e.finish(op, "error", "CONFLICT")
			return
		}
		e.replaceOp(op)
		was := c.cur
		e.stage(op, "DISCONNECTING")
		e.update(func(m *model) { m.f.phase = phaseDisconnecting })
		ctx, done := e.begin(false)
		f := e.teardown(ctx, false)
		done()
		if f != nil {
			c.cur = nil
			if !f.interrupted {
				e.stuck(f)
				e.settled("error", f.reason)
			}
			return
		}
		e.settle()
		e.stopResolver()
		t := was.target
		c.cur, c.last, c.guard, c.shut, c.want = nil, nil, nil, false, &t
		c.pauseEnd, c.pauseWall, c.paused = e.mono()+d, e.now().Add(d), was
		e.update(func(m *model) {
			m.f = facts{phase: phasePaused, exitIP: ipNotConfigured}
			m.answeredBy, m.filtering, m.pausedUntil = "system", false, c.pauseWall
			m.activeProfile, m.activeExit = "", ""
			m.requestedProfile, m.requestedExit = was.profile.ProfileID, was.exit
		})
		e.settled("ok", "")
	}
}

// resume ends a pause, on request or because its time is over. When it does not
// work, traffic stays stopped: the person expects to be protected again. An
// attempt can end before it has set a guard, for example on a laptop that wakes
// up without a network, so everything is closed first.
func (e *Engine) resume(op string) func() {
	return func() {
		c := &e.co
		if c.want == nil || c.pauseEnd == 0 {
			e.finish(op, "error", "CONFLICT")
			return
		}
		e.replaceOp(op)
		c.was, c.tries, c.pauseEnd = true, 0, 0
		e.mu.Lock()
		c.want.resolver = val(e.m.prefs.ResolverID) // it may be another one by now
		e.mu.Unlock()
		e.close(*c.want, c.paused)
		e.try()
	}
}

// waitWith changes what a pause ends with. It is written down as well: when the
// computer is started again, the pause is over too.
func (e *Engine) waitWith(t target) *failure {
	if f := e.desire(t); f != nil {
		return f
	}
	e.co.want = &t
	e.update(func(m *model) { m.requestedExit, m.desired = t.exit, t.mode() })
	return nil
}

func (e *Engine) startOp(kind string) contracts.Operation {
	op := e.newOp(kind)
	e.update(func(m *model) {
		m.op = op.OperationID
		m.generation = max(m.generation, uint64(op.Generation))
		m.putOp(op)
		e.tellOp(nil, op)
	})
	return op
}

// reconnect builds the connection again after a setting changed. The hooks keep
// or take back the setting.
func (e *Engine) reconnect(op string, t target, h *hooks) func() {
	run := e.connect(op, t)
	return func() {
		e.replaceOp(op)
		e.co.then = h
		run()
	}
}

// rememberAddress keeps the address of an exit that is known by name. It is
// needed when the name cannot be looked up, for example after a restart with
// the guard up.
func (e *Engine) rememberAddress(l *link) {
	if l.mode() != ModeDirect || l.plan.Tunnel == nil {
		return
	}
	e.mu.Lock()
	x := e.m.exits[l.exit]
	e.mu.Unlock()
	at := l.plan.Tunnel.Endpoint.String()
	if x == nil || !l.byName || e.co.known[l.exit] == at {
		return
	}
	e.co.known[l.exit] = at
	e.bg(func() {
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		e.mu.Lock()
		x := e.m.exits[l.exit]
		e.mu.Unlock()
		if x == nil {
			return
		}
		ref, aerr := e.putSecret(e.ctx, sealAddress, []byte(at))
		if aerr != nil {
			return
		}
		s := x.Exit
		old := s.AddressRef
		s.AddressRef = ref
		if err := e.store(func(tx *storage.Tx) error { tx.PutExit(s); return nil }); err != nil {
			e.dropSecret(ref)
			return
		}
		e.mu.Lock()
		if x := e.m.exits[l.exit]; x != nil {
			x.AddressRef = ref
		}
		e.mu.Unlock()
		e.dropSecret(old)
	})
}
