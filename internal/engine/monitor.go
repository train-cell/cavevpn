package engine

import (
	"context"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/backoff"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/storage"
)

// due does the first thing whose time has come and returns how long to sleep.
// With nothing planned the agent does not wake up by itself.
func (e *Engine) due() time.Duration {
	c := &e.co
	mono, now := e.mono(), e.now()
	wait := 24 * time.Hour
	at := func(left time.Duration, do func()) bool {
		if left <= 0 {
			do()
			return true
		}
		// A timer may stand still while the computer sleeps, so nothing planned
		// waits for longer than a minute without a look at the clock.
		wait = min(wait, left, time.Minute)
		return false
	}
	if left, ok := e.nextLease(now, mono); ok && at(left, e.endLeases) {
		return 0
	}
	if e.limited() && at(c.nextSpent-mono, e.noteSpent) {
		return 0
	}
	if c.nameBy != 0 && at(c.nameBy-mono, e.noName) {
		return 0
	}
	e.mu.Lock()
	confirm := e.m.confirm
	e.mu.Unlock()
	switch {
	case confirm != nil && at(min(confirm.deadline-mono, confirm.wall.Sub(now)), func() { e.unconfirmed(confirm.id) }):
		return 0
	case c.pauseEnd != 0:
		if at(min(c.pauseEnd-mono, c.pauseWall.Sub(now)), func() { e.resume(e.startOp("resume").OperationID)() }) {
			return 0
		}
	case c.want == nil && c.guard == nil:
	case c.retryAt != 0:
		if at(c.retryAt-mono, e.try) || c.cur == nil && c.guard != nil && at(c.nextCheck-mono, e.watchBlock) {
			return 0
		}
	case c.cur != nil && !slices.EqualFunc(c.cur.around, c.cur.plan.LAN, sameAllow):
		_ = e.lead()
		return 0
	default:
		if at(c.nextCheck-mono, e.heartbeat) || c.cur != nil && c.cur.mode() != ModeFilters && at(c.nextFlow-mono, e.listen) || c.cur != nil && c.nextAddress != 0 && at(c.nextAddress-mono, e.recheckAddress) {
			return 0
		}
	}
	return wait
}

// planChecks sets the next regular check. Nobody looking means fewer of them,
// but always enough to notice a problem before the last proof is too old.
func (e *Engine) planChecks() {
	gap := quietGap
	if e.hub.Watched() {
		gap = watchedGap
	}
	e.co.nextCheck = e.mono() + gap
	e.planAddress()
}

// planAddress sets the next question to the address service, unless one is
// planned already.
func (e *Engine) planAddress() {
	if l := e.co.cur; l != nil && e.co.nextAddress == 0 && e.asksAddress(l) {
		e.co.nextAddress = e.mono() + e.addressEvery(l)
	}
}

func (e *Engine) asksAddress(l *link) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return val(e.m.prefs.ExitIPVerifierURL) != "" && l.mode() != ModeFilters && l.mode() != ModeHome
}

func (e *Engine) addressEvery(l *link) time.Duration {
	if l.profile.Preset == "movie" {
		return addressGapMovie
	}
	return addressGap
}

func (e *Engine) heartbeat() {
	if e.co.cur != nil {
		e.recheck("", false)
		return
	}
	e.peek()
}

// recheck renews the proofs of the current link. With a reason the old ones do
// not count any more, because something happened to the system.
func (e *Engine) recheck(reason string, address bool) findings {
	c := &e.co
	l := c.cur
	ctx, done := e.begin(true)
	defer done()
	if reason != "" {
		e.update(func(m *model) { m.f.proofs, m.f.reason = nil, reason })
		if f := e.renewGuard(ctx, l, true); f != nil && !f.interrupted {
			e.lost(f)
			return findings{}
		}
		address = address || e.asksAddress(l)
	}
	silence := c.silence
	c.silence = false
	began := e.mono()
	before, counted := e.received(ctx)
	f := e.check(ctx, l, l.plan, address)
	bad := f.judge()
	if bad != nil && !interrupted(ctx) {
		if f.proofs[CheckRoute].status == failed {
			// Something took the routes away. Setting them again is quicker than a
			// new connection, and the second look tells whether it helped.
			actx, cancel := context.WithTimeout(ctx, tunnelLimit)
			_ = e.system(actx, func(ctx context.Context) error { return e.o.Adapter.Activate(ctx, l.plan, e.recorder(c.op)) })
			l.around = l.plan.LAN
			cancel()
		}
		// One lost packet is not a lost connection.
		select {
		case <-ctx.Done():
		case <-time.After(secondLook):
			f = e.check(ctx, l, l.plan, address)
			bad = f.judge()
		}
	}
	late := false
	if unanswered(bad) && l.mode() != ModeFilters && !interrupted(ctx) {
		if silence {
			began -= silenceLimit // that long the counters had stood still already
		}
		switch quiet := e.quiet(ctx, began, before, counted); {
		case interrupted(ctx):
		case quiet >= deadLimit:
			bad = e.noHandshake(f)
		case quiet >= silenceLimit:
			e.waitForTunnel()
			return f
		default:
			late, bad = true, f.withoutNames(bad)
		}
	}
	switch {
	case interrupted(ctx):
		c.nextCheck = e.mono() + 1 // still to be done
		return findings{}
	case bad != nil:
		e.learned(l, f)
		e.lost(bad)
		return f
	}
	if address {
		c.nextAddress = 0
		f.ip = e.weigh(ctx, l, f.ip)
		if c.cur == nil {
			return f
		}
	}
	e.update(func(m *model) { e.adopt(m, l, f) })
	e.planChecks()
	switch {
	case !late:
		c.lateSince, c.quietSince = 0, 0
	case c.lateSince == 0:
		c.lateSince = began
		fallthrough
	case e.mono()-c.lateSince < lateFast:
		c.nextCheck = e.mono() + lateGap
	}
	return f
}

func (e *Engine) recheckAddress() {
	l := e.co.cur
	ctx, done := e.begin(true)
	defer done()
	e.co.nextAddress = 0
	a := e.askAddress(ctx, l)
	if interrupted(ctx) {
		e.co.nextAddress = e.mono() + time.Second
		return
	}
	a = e.weigh(ctx, l, a)
	if e.co.cur == nil {
		return
	}
	e.update(func(m *model) {
		e.adopt(m, l, findings{proofs: m.f.kept(""), required: m.f.required, ip: a})
	})
	e.planAddress() // the regular checks keep their own time
}

// kept is a copy of the proofs without one of them.
func (f *facts) kept(without string) map[string]proof {
	n := make(map[string]proof, len(f.proofs))
	for c, p := range f.proofs {
		if c != without {
			n[c] = p
		}
	}
	return n
}

// weigh decides what an answer of the address service means for the
// connection. A service that does not answer never stops traffic, unless the
// profile asks for that and the last confirmation has run out. A wrong address
// is asked for twice and then taken seriously.
func (e *Engine) weigh(ctx context.Context, l *link, a addresses) addresses {
	c := &e.co
	switch a.status {
	case ipMismatch:
		if a = e.askAddress(ctx, l); a.status != ipMismatch || interrupted(ctx) {
			return a
		}
		if l.strict() || l.needsIP() {
			e.holdBack(ctx, l, ReasonMismatch, a)
		}
		return a
	case ipUnreachable:
		c.addressFail++
		wait, ok := backoff.Delay(c.addressFail, jitter())
		if !ok {
			wait = e.addressEvery(l)
		}
		c.nextAddress = e.mono() + wait
		if !l.needsIP() || l.skipIP {
			return a
		}
		e.mu.Lock()
		confirmed := e.m.f.exitIP == ipVerified && e.m.f.proofs[CheckExitIP].now(e.mono()) == pass
		e.mu.Unlock()
		if confirmed {
			return addresses{} // the last confirmation still counts
		}
		e.holdBack(ctx, l, ReasonVerifier, a)
		return a
	}
	c.addressFail = 0
	return a
}

// holdBack stops traffic although the tunnel works, because it does not lead
// where it should. It stays that way until a check says otherwise.
func (e *Engine) holdBack(ctx context.Context, l *link, reason string, a addresses) {
	c := &e.co
	plan := l.plan
	if l.hold {
		plan.Hold = true
	} else {
		// This system cannot stop only the applications, so everything stops.
		plan.Tunnel, plan.DNS = nil, platform.DNS{}
	}
	c.cur, c.was, c.retryAt, c.tries = nil, true, 0, 0
	err := e.protect(ctx, c.op, plan)
	e.update(func(m *model) {
		m.f.phase, m.f.reason, m.f.exitIP = phaseBlocked, reason, a.status
		if x := m.exits[l.exit]; x != nil {
			x.ip = orElse(map[string]string{ipMismatch: ipMismatch}[a.status], x.ip)
		}
		if err != nil {
			m.f.proofs = m.f.kept(CheckBlock)
		}
	})
	e.planChecks()
	if err != nil {
		e.lost(&failure{reason: reason})
	}
}

// peek looks whether a connection that was given up would work again. It also
// keeps the proof fresh that traffic is stopped, and sees to it that it is.
func (e *Engine) peek() {
	c := &e.co
	l := c.last
	if l == nil || c.guard == nil {
		c.nextCheck = e.mono() + quietGap
		return
	}
	ctx, done := e.begin(true)
	defer done()
	plan := *c.guard
	e.mu.Lock()
	wrong := e.m.f.reason == ReasonMismatch || e.m.f.reason == ReasonVerifier
	e.mu.Unlock()
	if c.refused || plan.Tunnel == nil && l.mode() != ModeFilters {
		// Not even our own questions get out. What can be told without them is
		// whether an attempt would get as far as its own guard.
		_ = e.proveBlock(ctx, l, plan)
		e.mend(ctx, l)
		e.planChecks()
		if c.want != nil && !c.refused && !wrong && !e.frozen() && e.couldTry(ctx, *c.want) {
			e.again()
		}
		return
	}
	f := e.check(ctx, l, plan, wrong)
	if interrupted(ctx) {
		c.nextCheck = e.mono() + 1
		return
	}
	e.learned(l, f)
	if l.mode() != ModeFilters {
		e.mend(ctx, l)
	}
	e.planChecks()
	if !e.frozen() && f.judge() == nil && addressFailure(l, f.ip) == nil {
		e.again()
	}
}

// watchBlock does the part of peek that cannot wait until the next attempt is
// over: is traffic really stopped?
func (e *Engine) watchBlock() {
	c := &e.co
	if c.last != nil && c.guard != nil && c.last.mode() != ModeFilters {
		ctx, done := e.begin(true)
		defer done()
		_ = e.proveBlock(ctx, c.last, *c.guard)
		e.mend(ctx, c.last)
	}
	e.planChecks()
}

// mend sets the guard again when a check has found that it stops nothing. The
// adapter does that by itself when it sees a change, but it may miss one, or
// the guard could not be set the first time.
func (e *Engine) mend(ctx context.Context, l *link) {
	e.mu.Lock()
	holds := e.m.f.proofs[CheckBlock].status != failed
	e.mu.Unlock()
	if holds || interrupted(ctx) || e.co.theirs {
		return
	}
	if e.fasten(*e.co.guard) == nil {
		_ = e.proveBlock(ctx, l, *e.co.guard)
	}
}

// couldTry reports whether what stopped the last attempt before it began is
// over: no way to the exit, or keys that could not be read.
func (e *Engine) couldTry(ctx context.Context, t target) bool {
	if e.reason() == "STORAGE_FULL" {
		return false // only an attempt can find out
	}
	links, f := e.links(ctx, t)
	if f != nil {
		return false
	}
	for _, l := range links {
		plan := l.plan
		plan.OperationID, plan.Generation, plan.Hold = randomID("op"), e.generation(), l.hold
		if e.system(ctx, func(ctx context.Context) error { return e.o.Adapter.Prepare(ctx, plan, nil) }) == nil {
			return true
		}
	}
	return false
}

// again starts the attempts from the beginning.
func (e *Engine) again() {
	c := &e.co
	if c.op == "" {
		e.replaceOp(e.startOp("connect").OperationID)
	}
	c.tries, c.retryAt, c.refused = 0, e.mono()+1, false
}

// renewGuard adapts the exceptions for the local network to the network the
// computer is on now. After sleep and on another network the system may have
// changed underneath, so again sets the guard even when it should be the same.
func (e *Engine) renewGuard(ctx context.Context, l *link, again bool) *failure {
	lan := e.lan(l.target)
	if !again && slices.EqualFunc(lan, l.plan.LAN, sameAllow) {
		return nil
	}
	plan := l.plan
	plan.LAN = lan
	if err := e.protect(ctx, e.co.op, plan); err != nil {
		return failedWith(ctx, err)
	}
	l.plan = plan
	return nil
}

// lead makes the routes follow the exceptions. The guard lets a device through;
// whether the way there leads around the tunnel is decided by the routes. It
// comes after the guard and is no part of closing something: what the guard
// stops goes nowhere, whatever the routes say.
func (e *Engine) lead() *failure {
	l := e.co.cur
	if l == nil || slices.EqualFunc(l.around, l.plan.LAN, sameAllow) {
		return nil
	}
	ctx, done := e.begin(true)
	defer done()
	actx, cancel := context.WithTimeout(ctx, tunnelLimit)
	defer cancel()
	err := e.system(actx, func(ctx context.Context) error { return e.o.Adapter.Activate(ctx, l.plan, e.recorder(e.co.op)) })
	if interrupted(ctx) {
		return &failure{interrupted: true} // still to be done
	}
	l.around = l.plan.LAN
	if err != nil {
		e.co.nextCheck = e.mono() + 1 // tells what is wrong, and tries once more
		return failedWith(actx, err)
	}
	return nil
}

func sameAllow(a, b platform.LANAllow) bool {
	return a.Prefix == b.Prefix && a.Protocol == b.Protocol && a.Port == b.Port &&
		(a.ExpiresAt == b.ExpiresAt || a.ExpiresAt != nil && b.ExpiresAt != nil && a.ExpiresAt.Equal(*b.ExpiresAt))
}

// react answers to what happened on the system.
func (e *Engine) react(evs []platform.Event, moved bool) {
	c := &e.co
	reason, asleep, tampered := "", false, false
	for _, ev := range evs {
		switch ev.Kind {
		case platform.EventNetworkChanged:
			signedIn := c.portal && !e.portal()
			c.portal = e.portal()
			if moved || signedIn {
				reason = ReasonNetwork
				e.abilities.forget()
			} else {
				_ = e.lanChanged()
			}
		case platform.EventResume:
			reason, asleep = orElse(reason, "WOKE_UP"), false
		case platform.EventSuspend:
			asleep = true
		case platform.EventTunnelLost:
			reason = orElse(reason, ReasonTunnel)
		case platform.EventGuardTampered:
			tampered = true
		}
	}
	if tampered && c.guard != nil && c.pauseEnd == 0 {
		// The adapter has put it back already. For a moment it was not there, and
		// somebody who looks later has to find that.
		e.update(func(m *model) {
			m.f.set(CheckBlock, proof{status: failed, reason: ReasonTampered, detail: ReasonTampered, wall: e.now(), at: e.mono(), ttl: localTTL})
		})
	}
	if moved && c.cur == nil {
		// What was allowed on the last network is closed before anything else.
		_ = e.lanChanged()
	}
	switch {
	case asleep:
		// Nothing is known about the time in between.
		e.update(func(m *model) { m.f.proofs = nil })
	case c.want == nil || c.pauseEnd != 0:
	case c.cur != nil && (reason != "" || tampered):
		e.recheck(reason, false)
	case reason != "" && !e.frozen():
		e.again()
	case tampered:
		e.watchBlock()
	}
	e.automate(evs, moved)
}

// resolverChanged checks the DNS of this computer after one of its processes
// ended or came back.
func (e *Engine) resolverChanged() {
	c := &e.co
	l := c.cur
	if l == nil || !l.local() {
		if c.want != nil && c.want.local() && c.op == "" && c.pauseEnd == 0 {
			c.nextCheck = e.mono() + 1
		}
		return
	}
	e.update(func(m *model) {
		m.f.set(CheckDNS, proof{status: pending, wall: e.now(), at: e.mono(), ttl: localTTL})
	})
	ctx, done := e.begin(true)
	defer done()
	err := e.o.Resolver.Check(ctx)
	if interrupted(ctx) {
		c.nextCheck = e.mono() + 1
		return
	}
	e.update(func(m *model) {
		p := proof{status: pass, wall: e.now(), at: e.mono(), ttl: localTTL}
		if err != nil {
			// Its supervisor starts it again and reports back. Until then names do
			// not resolve, and nobody else is asked instead.
			p.status, p.detail = failed, dnsDetail(err)
		}
		m.f.set(CheckDNS, p)
	})
	if err != nil {
		c.nextCheck = min(c.nextCheck, e.mono()+5*time.Second)
	}
}

func (e *Engine) portal() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.network.CaptivePortal != nil && *e.m.network.CaptivePortal
}

// limited reports whether an exception with an end is in place.
func (e *Engine) limited() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.m.spent(0)) > 0
}

// noteSpent writes down once a minute how much of the exceptions is used up.
func (e *Engine) noteSpent() {
	e.co.nextSpent = e.mono() + spentEach
	e.bg(func() {
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		e.mu.Lock()
		spent := e.m.spent(e.mono())
		e.mu.Unlock()
		_ = e.store(func(tx *storage.Tx) error { tx.PutSetting(spentKey, spent); return nil })
	})
}

// nextLease is the time until the first exception ends.
func (e *Engine) nextLease(now time.Time, mono time.Duration) (time.Duration, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	left := forever
	for _, l := range e.m.leases {
		left = min(left, leaseLeft(l, now, mono))
	}
	return left, left != forever
}

// endLeases removes what has ended. The system and the resolver drop an expired
// exception by themselves; this keeps the lists in step.
func (e *Engine) endLeases() {
	now, mono := e.now(), e.mono()
	var gone []storage.Lease
	e.mu.Lock()
	for id, l := range e.m.leases {
		if leaseLeft(l, now, mono) <= 0 {
			gone = append(gone, l)
			delete(e.m.leases, id)
		}
	}
	e.mu.Unlock()
	names, rules := false, false
	for _, l := range gone {
		names, rules = names || l.Kind == leaseException, rules || l.Kind == leaseRule
	}
	stored := e.amend("filters.changed", func(*model) (any, func(*storage.Tx)) {
		return nil, func(tx *storage.Tx) {
			for _, l := range gone {
				tx.DeleteLease(l.ID)
			}
		}
	})
	e.bg(func() {
		<-stored
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		e.tidyPolicy()
		e.erased()
	})
	if names && e.o.Resolver.Running() {
		_ = e.o.Resolver.SetRules(e.ctx, e.activeLists(), e.exceptions())
	}
	if rules {
		_ = e.lanChanged()
	}
	for _, l := range gone {
		if k, ok := readKey(l); ok {
			e.dropSecret(k.Ref)
		}
	}
}

// lanChanged makes the guard follow the exceptions for the local network, with
// a connection or without one.
func (e *Engine) lanChanged() *failure {
	c := &e.co
	l := c.cur
	if l == nil {
		if c.guard == nil || c.last == nil {
			return nil
		}
		lan := e.lan(c.last.target)
		if slices.EqualFunc(lan, c.guard.LAN, sameAllow) {
			return nil
		}
		if c.theirs {
			return &failure{reason: ReasonConflict}
		}
		plan := *c.guard
		plan.LAN = lan
		f := e.fasten(plan)
		if f != nil {
			c.nextCheck = e.mono() + 1 // finds the difference and tries again
		}
		return f
	}
	ctx, done := e.begin(false)
	f := e.renewGuard(ctx, l, false)
	done()
	if f != nil && !f.interrupted {
		e.lost(f)
	}
	return f
}
