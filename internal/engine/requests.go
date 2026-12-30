package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/storage"
)

// register names the owner of every command. Modules get what is left.
func (e *Engine) register() {
	e.readers = map[string]reader{
		"operations.get": e.operationsGet, "profiles.list": e.profilesList, "exits.list": e.exitsList, "networks.list": e.networksList,
		"filters.list": e.filtersList, "exceptions.list": e.exceptionsList, "personalRules.list": e.personalRulesList,
		"policy.preview": e.policyPreview, "dns.explain": e.dnsExplain, "service.status": e.serviceStatus,
	}
	e.mutations = map[string]mutation{
		"favorites.set": e.favoritesSet, "preferences.patch": e.preferencesPatch,
		"profiles.save": e.profilesSave, "profiles.clone": e.profilesClone, "profiles.remove": e.profilesRemove,
		"filters.setCategory": e.filtersSetCategory, "filters.update": e.filtersUpdate, "resolver.setUpstream": e.resolverSetUpstream,
		"exceptions.add": e.exceptionsAdd, "exceptions.remove": e.exceptionsRemove,
		"personalRules.add": e.personalRulesAdd, "personalRules.remove": e.personalRulesRemove,
		"exits.inspect": e.exitsInspect, "exits.deviceKey": e.exitsDeviceKey, "exits.save": e.exitsSave, "exits.confirmIp": e.exitsConfirmIP,
		"exits.measure": e.exitsMeasure, "exits.remove": e.exitsRemove,
		"connection.connect": e.connectionConnect, "connection.switch": e.connectionSwitch, "connection.cancel": e.connectionCancel,
		"connection.disconnect": e.connectionDisconnect, "connection.pause": e.connectionPause, "connection.resume": e.connectionResume,
		"policy.apply": e.policyApply, "policy.confirm": e.policyConfirm, "policy.rollback": e.policyRollback,
		"speed.run": e.speedRun, "speed.cancel": e.speedCancel,
		"health.run": e.healthRun, "advice.ask": e.adviceAsk, "recovery.restore": e.recoveryRestore,
	}
}

// capabilities is what the system allows, and whether the program is there that
// answers names for the local filters. The adapter sees only the system. An
// attempt does not ask here: it goes on and says what is missing when it fails.
func (e *Engine) capabilities(c *call) (any, *agentapi.Error) {
	all := e.o.Adapter.Capabilities(c.ctx)
	if e.o.Resolver.Program().State != resolver.ProgramMissing {
		return all, nil
	}
	all.Items = slices.Clone(all.Items)
	for i := range all.Items {
		if it := &all.Items[i]; it.Name == "local-filters" && it.Supported {
			it.Supported, it.ReasonCode = false, opt("DNS_PROGRAM_MISSING")
		}
	}
	return all, nil
}

// These answers come from the system and may take a moment.
func (e *Engine) slowReader(name string) reader {
	switch name {
	case "capabilities.get":
		return e.capabilities
	case "speed.results":
		return e.speedResults // the first time it reads a file
	case "recovery.inspect":
		return func(c *call) (any, *agentapi.Error) { return anyError(e.report(c.ctx)) }
	}
	return nil
}

func anyError[T any](v T, err *agentapi.Error) (any, *agentapi.Error) { return v, err }

// filtersOnly is what "keep the filters" means without a profile for it.
var filtersOnly = target{profile: contracts.Profile{RoutingMode: profileFilters, DNSPolicy: "local-filter", FailureMode: "manual", Preset: "none"}}

// active describes the connection for a change that affects it. busy means
// that something is on its way and nobody can say yet what will be up.
func (e *Engine) active() (t target, busy, on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.m.f.phase == phaseIdle || e.m.f.phase == phaseFailed || e.m.f.phase == phasePaused {
		return t, false, false
	}
	if e.m.f.phase != phaseActive {
		return t, true, true
	}
	return e.m.link, false, true
}

func (e *Engine) operationsGet(c *call) (any, *agentapi.Error) {
	var req contracts.OperationsGetRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	o, ok := e.m.ops[req.OperationID]
	if !ok || e.m.others(req.OperationID, c.who) {
		return nil, refuse("NOT_FOUND")
	}
	return o, nil
}

// needOf is what a profile requires of an exit.
func needOf(p *storage.Profile) exits.Need {
	return exits.Need{Allowed: p.AllowedExitIDs, DNS: p.DNSPolicy == "tunnel", ExpectedIP: target{profile: p.Profile}.needsIP(), KeepInUse: p.Preset == "movie"}
}

// pick chooses the exit of a profile. An exit the person named is never
// replaced by another one: if it does not fit, the answer says what is missing.
func (e *Engine) pick(p *storage.Profile, asked string) (string, *agentapi.Error) {
	if p.RoutingMode != ModeDirect {
		if asked != "" {
			return "", because("INVALID_REQUEST", "ROUTE_HAS_NO_EXIT")
		}
		return "", nil
	}
	need := needOf(p)
	e.mu.Lock()
	defer e.mu.Unlock()
	options := slices.DeleteFunc(e.m.options(e.now()), func(o exits.Option) bool { return e.m.exits[o.ID].Owner != p.Owner })
	if want := orElse(asked, val(p.PreferredExitID)); want != "" {
		i := slices.IndexFunc(options, func(o exits.Option) bool { return o.ID == want })
		if i < 0 {
			return "", refuse("NOT_FOUND")
		}
		if missing := need.Fits(options[i]); len(missing) > 0 {
			return "", refuseWith("NO_SAFE_EXIT", map[string]any{"missing": missing})
		}
		return want, nil
	}
	id, missing := need.Choose(options)
	if id == "" {
		return "", refuseWith("NO_SAFE_EXIT", map[string]any{"missing": missing})
	}
	return id, nil
}

// aim turns a request into a target, or says why it cannot work.
func (e *Engine) aim(p *storage.Profile, asked string, skipIP bool) (target, *agentapi.Error) {
	t, low := target{profile: p.Profile, skipIP: skipIP}, e.below(p.Profile, skipIP)
	e.mu.Lock()
	t.resolver = val(e.m.prefs.ResolverID)
	url, frozen := val(e.m.prefs.ExitIPVerifierURL), e.m.frozen
	e.mu.Unlock()
	switch {
	case frozen:
		return t, &agentapi.Error{Code: "RESTORE_CONFLICT", NextAction: "recovery.inspect"}
	case e.jn() == nil:
		return t, &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": ReasonJournal}, NextAction: "recovery.inspect"}
	case low != "":
		return t, tooLow(low)
	case t.combined():
		if missing, next := e.unready(t, url); len(missing) > 0 {
			return t, &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": missing}, NextAction: next}
		}
	case t.local() && t.resolver == "":
		return t, &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"dns-provider"}}, NextAction: "resolver.setUpstream"}
	case t.needsIP() && url == "":
		return t, refuseWith("PROFILE_UNSUPPORTED", map[string]any{"missing": []string{"exit-ip-verifier"}})
	}
	exit, err := e.pick(p, asked)
	if err != nil {
		return t, err
	}
	t.exit = exit
	if missing := e.lacks(e.ctx, t); len(missing) > 0 {
		e.abilities.forget() // the person may be installing it right now
		return t, refuseWith("PROFILE_UNSUPPORTED", map[string]any{"missing": missing})
	}
	return t, nil
}

// sameRequest answers a double click with the operation that already runs.
func (e *Engine) sameRequest(c *call) *ipc.Reply {
	if c.name != "connection.connect" && c.name != "connection.switch" {
		return nil
	}
	e.mu.Lock()
	r := e.jobs.request
	o, ok := e.m.ops[r.op]
	e.mu.Unlock()
	// It may be over already, as long as nothing else was changed since.
	if !ok || o.Result != "pending" && val64(o.Revision) != e.revision() || r.uid != c.who.UID || r.name != c.name || c.base != r.base {
		return nil
	}
	if d, err := e.digest(c); err != nil || string(d) != r.digest {
		return nil
	}
	return e.answer(started{o.OperationID, o}, nil)
}

func val64(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

// request is the latest connection somebody asked for.
type request struct {
	op, uid, name, digest string
	base                  int64
}

func (e *Engine) startConnect(c *call, kind string, t target) *change {
	op := e.newOp(kind)
	d, _ := e.digest(c)
	t.by = nameOf(c.who)
	return &change{bump: true, op: &op, audit: kind,
		db:  func(tx *storage.Tx) { tx.PutSetting(ownerKey, t.by) },
		job: &job{op: op.OperationID, gen: uint64(op.Generation), run: e.connect(op.OperationID, t)},
		apply: func(m *model) {
			m.requestedProfile, m.requestedExit, m.desired, m.op, m.owner = t.profile.ProfileID, t.exit, t.mode(), op.OperationID, t.by
			// Filters alone are a decision against the VPN on this network, and no
			// rule takes it back.
			e.jobs.quiet = t.mode() == ModeFilters
			e.jobs.request = request{op: op.OperationID, uid: c.who.UID, name: c.name, digest: string(d), base: c.base}
			if m.f.phase == phaseIdle || m.f.phase == phaseFailed || m.f.phase == phasePaused {
				m.f.phase, m.f.reason, m.pausedUntil = phaseConnecting, "", time.Time{}
			}
		}}
}

func (e *Engine) connectionConnect(c *call) (*change, *agentapi.Error) {
	var req contracts.ConnectionConnectRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if err := e.control(c.who); err != nil {
		return nil, err
	}
	p, err := e.ownProfile(c, req.ProfileID)
	if err != nil {
		return nil, err
	}
	t, err := e.aim(p, val(req.ExitID), req.AllowUnverifiedExitIP != nil && *req.AllowUnverifiedExitIP)
	if err != nil {
		return nil, err
	}
	return e.startConnect(c, "connect", t), nil
}

func (e *Engine) connectionSwitch(c *call) (*change, *agentapi.Error) {
	var req contracts.ConnectionSwitchRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if err := e.control(c.who); err != nil {
		return nil, err
	}
	e.mu.Lock()
	id := orElse(val(req.ProfileID), orElse(e.m.activeProfile, e.m.requestedProfile))
	starting := e.m.f.phase == phaseRecovering
	e.mu.Unlock()
	if id == "" && starting { // nobody knows yet whether there is a connection
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	}
	if id == "" {
		return nil, because("CONFLICT", "NOT_CONNECTED")
	}
	p, err := e.ownProfile(c, id)
	if err != nil {
		return nil, err
	}
	t, err := e.aim(p, req.ExitID, false)
	if err != nil {
		return nil, err
	}
	return e.startConnect(c, "switch", t), nil
}

func (e *Engine) connectionCancel(c *call) (*change, *agentapi.Error) {
	var req contracts.ConnectionCancelRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	e.mu.Lock()
	o, ok := e.m.ops[req.OperationID]
	ok = ok && !e.m.others(req.OperationID, c.who)
	stop := e.jobs.background[req.OperationID]
	ending := e.jobs.next != nil && slices.Contains([]string{"disconnect", "recovery-restore"}, e.m.ops[e.jobs.next.op].Type)
	e.mu.Unlock()
	if !ok {
		return nil, refuse("NOT_FOUND")
	}
	if o.Result != "pending" {
		return nil, because("CONFLICT", "ALREADY_OVER")
	}
	if stop == nil { // otherwise it has nothing to do with the connection
		if err := e.control(c.who); err != nil {
			return nil, err
		}
	}
	op := e.newOp("cancel")
	ch := &change{op: &op, always: true, audit: "cancel"}
	if ending {
		ch.after = func() { e.finish(op.OperationID, "ok", "") } // it is on its way out already
		return ch, nil
	}
	if stop != nil {
		ch.after = func() { stop(); e.finish(op.OperationID, "ok", "") }
		return ch, nil
	}
	if !slices.Contains([]string{"connect", "switch", "resume", "policy-apply", "policy-rollback"}, o.Type) {
		return nil, because("CONFLICT", "CANNOT_BE_CANCELLED")
	}
	ch.bump = true
	ch.job = &job{op: op.OperationID, gen: uint64(op.Generation), run: e.cancelWork(op.OperationID, req.OperationID)}
	return ch, nil
}

func (e *Engine) connectionDisconnect(c *call) (*change, *agentapi.Error) {
	var req contracts.ConnectionDisconnectRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if err := e.control(c.who); err != nil {
		return nil, err
	}
	op, owner := e.newOp("disconnect"), ""
	var keep *target
	if req.KeepFilters != nil && *req.KeepFilters {
		t := filtersOnly
		e.mu.Lock()
		t.resolver = val(e.m.prefs.ResolverID)
		e.mu.Unlock()
		if t.resolver == "" {
			return nil, &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"dns-provider"}}, NextAction: "resolver.setUpstream"}
		}
		owner = nameOf(c.who)
		t.by, keep = owner, &t
	}
	return &change{bump: true, op: &op, audit: "disconnect", always: true,
		db:  func(tx *storage.Tx) { tx.PutSetting(ownerKey, owner) },
		job: &job{op: op.OperationID, gen: uint64(op.Generation), run: e.disconnect(op.OperationID, keep)},
		apply: func(m *model) {
			m.desired, m.op, m.requestedProfile, m.requestedExit, m.owner = ModeOff, op.OperationID, "", "", owner
			if keep != nil {
				m.desired = ModeFilters
			}
			if m.f.phase != phaseIdle {
				m.f.phase, m.f.reason = phaseDisconnecting, ""
			}
			e.jobs.quiet = true // not reconnected by a rule behind the person's back
		}}, nil
}

func (e *Engine) connectionPause(c *call) (*change, *agentapi.Error) {
	var req contracts.ConnectionPauseRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if err := e.control(c.who); err != nil {
		return nil, err
	}
	t, busy, on := e.active()
	switch {
	case busy:
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	case !on:
		return nil, because("CONFLICT", "NOT_CONNECTED")
	case t.strict() || t.needsIP():
		return nil, because("CONFLICT", "STRICT_CANNOT_PAUSE")
	}
	op := e.newOp("pause")
	return &change{bump: true, op: &op, audit: "pause", apply: func(m *model) { m.op = op.OperationID },
		job: &job{op: op.OperationID, gen: uint64(op.Generation), run: e.pause(op.OperationID, time.Duration(req.Minutes)*time.Minute)}}, nil
}

func (e *Engine) connectionResume(c *call) (*change, *agentapi.Error) {
	if err := e.control(c.who); err != nil {
		return nil, err
	}
	e.mu.Lock()
	paused := e.m.f.phase == phasePaused
	e.mu.Unlock()
	if !paused {
		return nil, because("CONFLICT", "NOT_PAUSED")
	}
	op := e.newOp("resume")
	return &change{bump: true, op: &op, audit: "resume",
		apply: func(m *model) { m.op = op.OperationID; m.f.phase, m.pausedUntil = phaseConnecting, time.Time{} },
		job:   &job{op: op.OperationID, gen: uint64(op.Generation), run: e.resume(op.OperationID)}}, nil
}

func (e *Engine) recoveryRestore(c *call) (*change, *agentapi.Error) {
	var req contracts.RecoveryRestoreRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if err := e.control(c.who); err != nil {
		return nil, err
	}
	op := e.newOp("recovery-restore")
	return &change{bump: true, op: &op, audit: "recovery", always: true,
		db:    func(tx *storage.Tx) { tx.PutSetting(ownerKey, "") },
		apply: func(m *model) { m.op, m.desired, m.owner = op.OperationID, ModeOff, ""; e.jobs.quiet = true },
		job:   &job{op: op.OperationID, gen: uint64(op.Generation), run: e.restore(op.OperationID, req.ResourceIDs, req.OverrideConflicts)}}, nil
}

// Anybody can ask for a check as often as they like, also a program that got
// stuck. Each check asks the DNS provider and the address service, and they
// belong to somebody else. Within these gaps the last result is the answer. The
// state says with each proof when it was made.
const (
	requestGap        = 2 * time.Second
	requestAddressGap = 10 * time.Second // also for a new look at a connection that is closed
)

// onRequest is the last check that somebody asked for.
type onRequest struct {
	link    *link         // it was about, nil for one that was closed
	at      time.Duration // when it ended
	address time.Duration // the same for the last one that asked the address service
	ip      addresses     // and what that one said
}

// checkNow does what a person asked for, or gives the last answer again.
func (e *Engine) checkNow(address bool) addresses {
	c, now := &e.co, e.mono()
	if c.request.link != c.cur {
		c.request = onRequest{link: c.cur}
	}
	last := c.request
	soon := func(at, gap time.Duration) bool { return at != 0 && now-at < gap }
	switch {
	case c.cur != nil:
		address = address && e.asksAddress(c.cur)
		again := address && !soon(last.address, requestAddressGap)
		if again || !soon(last.at, requestGap) {
			ip := e.recheck("", again).ip
			c.request.at = e.mono()
			if again {
				c.request.address, c.request.ip = c.request.at, ip
			}
			if again && c.owed { // something came between, so it may be asked soon
				c.request.address -= requestAddressGap - requestGap
			}
		}
		if address {
			return c.request.ip
		}
	case soon(last.at, requestAddressGap):
	case c.want != nil && c.pauseEnd == 0 && c.op == "":
		e.peek()
		c.request.at = e.mono()
	case c.retryAt != 0:
		c.retryAt = now // whoever asks now does not want to wait for the next attempt
		c.request.at = now
	}
	return addresses{}
}

// healthRun checks now instead of at the next regular time.
func (e *Engine) healthRun(c *call) (*change, *agentapi.Error) {
	var req contracts.HealthRunRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	reveal := req.RevealExitIP != nil && *req.RevealExitIP
	closed := "" // the exit whose address keeps applications waiting
	address := reveal || slices.Contains(req.Checks, CheckExitIP)
	// The size of packets is asked for apart from the rest, and it takes its time.
	only := !reveal && len(req.Checks) > 0 && !slices.ContainsFunc(req.Checks, func(c string) bool { return c != CheckPathSize })
	done := make(chan addresses, 1)
	e.later(func() {
		var a addresses
		if !only {
			a = e.checkNow(address)
		}
		if e.co.cur == nil && e.co.want != nil && e.co.pauseEnd == 0 && e.co.op == "" {
			closed = e.co.want.exit
		}
		done <- a
	})
	var a addresses
	select {
	case a = <-done:
	case <-c.ctx.Done():
		return nil, &agentapi.Error{Code: "TIMEOUT", Retryable: true}
	}
	v := e.current()
	var out contracts.HealthRunResponse
	if reveal && closed != "" {
		// A person who is to accept the address wants to see it.
		if x, err := e.ownExit(c, closed); err == nil {
			if s, f := e.spec(c.ctx, x.SecretRef); f == nil {
				a, _ = e.seenAddress(x.ExitID, s)
			}
		}
	}
	out.Snapshot = v.forPerson(v.relation(c.who))
	out.Snapshot.StreamID, out.Snapshot.Sequence = "health", 0
	if slices.Contains(req.Checks, CheckPathSize) {
		out.PathSize = e.pathSize(c.ctx)
	}
	if reveal {
		if a.v4.IsValid() {
			out.ExitIPV4 = ptr(a.v4.String())
		}
		if a.v6.IsValid() {
			out.ExitIPV6 = ptr(a.v6.String())
		}
	}
	return &change{result: out}, nil
}

// seenAddress is where an exit was seen last. A wrong address is also known
// after a restart and with the service switched off, because then it is what
// keeps the exit closed.
func (e *Engine) seenAddress(exitID string, s exits.Spec) (addresses, bool) {
	var a addresses
	e.mu.Lock()
	if e.m.seenAt == exitID {
		a = e.m.seen
	}
	e.mu.Unlock()
	if !a.v4.IsValid() {
		a.v4 = e.seenWrongly(e.questionOf(exitID, s.PublicKey[:], "ipv4", s.ExpectedV4))
	}
	if !a.v6.IsValid() {
		a.v6 = e.seenWrongly(e.questionOf(exitID, s.PublicKey[:], "ipv6", s.ExpectedV6))
	}
	return a, a.v4.IsValid() || a.v6.IsValid()
}

// verifierChanged reacts to another choice of the address service. Without one
// a profile that depends on it cannot go on.
func (e *Engine) verifierChanged() {
	c := &e.co
	c.request = onRequest{} // another service has not said anything yet
	l := c.cur
	if l == nil {
		return
	}
	if e.asksAddress(l) {
		c.addressFail = 0
		e.recheckAddress()
		return
	}
	c.nextAddress = 0
	e.update(func(m *model) {
		m.f.exitIP, m.seen, m.seenAt, m.f.proofs = ipNotConfigured, addresses{}, "", m.f.kept(CheckExitIP)
	})
	if l.needsIP() && !l.skipIP {
		e.holdBack(l, ReasonUnconfirmed, addresses{status: ipNotConfigured})
	}
}

// background runs an operation beside the coordinator that can be cancelled.
func (e *Engine) background(op string, f func(ctx context.Context) (reason string)) {
	ctx, cancel := context.WithCancel(e.ctx)
	e.mu.Lock()
	e.jobs.background[op] = cancel
	e.mu.Unlock()
	e.bg(func() {
		defer func() {
			e.mu.Lock()
			delete(e.jobs.background, op)
			e.mu.Unlock()
			cancel()
		}()
		reason := f(ctx)
		switch {
		case ctx.Err() != nil && reason != "":
			e.finish(op, "cancelled", "")
		case reason != "":
			e.finish(op, "error", reason)
		default:
			e.finish(op, "ok", "")
		}
	})
}

func (e *Engine) filtersUpdate(c *call) (*change, *agentapi.Error) {
	var req contracts.FiltersUpdateRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	src, ok := filters.FindSource(req.Category, req.SourceID)
	if !ok {
		return nil, refuseWith("NOT_FOUND", map[string]any{"field": "sourceId"})
	}
	if !e.lib.Begin(req.Category) {
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	}
	op := e.newOp("filter-update")
	return &change{op: &op, events: []string{"filters.changed"}, undo: func() { e.lib.End(req.Category) },
		after: func() {
			e.background(op.OperationID, func(ctx context.Context) string { return e.fetchList(ctx, op.OperationID, src) })
		}}, nil
}

// fetchList replaces a list only after everything about the new one is right
// and the resolver works with it.
func (e *Engine) fetchList(ctx context.Context, op string, src filters.Source) (reason string) {
	old := e.lib.Record(src.Category)
	defer func() {
		e.lib.End(src.Category)
		if reason != "" && ctx.Err() == nil {
			r := e.lib.Record(src.Category)
			r.Reason = reason
			_ = e.store(func(tx *storage.Tx) error { tx.PutFilter(src.Category, r); return nil })
			e.lib.SetRecord(src.Category, r)
		}
		e.mu.Lock()
		e.publish(nil, "filters.changed", nil)
		e.mu.Unlock()
	}()
	why := func(err error) string {
		var fe *filters.Error
		if errors.As(err, &fe) {
			return fe.Reason
		}
		return filters.ReasonBroken
	}
	etag := ""
	if old.SourceID == src.ID && old.File != "" {
		etag = old.ETag
	}
	e.stage(op, "PREPARING")
	list, err := e.o.Download(ctx, src, etag, e.now())
	if err != nil {
		return why(err)
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if list == nil { // the same as last time
		r := e.lib.Record(src.Category)
		r.Reason, r.LastGood = "", e.now()
		if err := e.store(func(tx *storage.Tx) error { tx.PutFilter(src.Category, r); return nil }); err != nil {
			return filters.ReasonStorage
		}
		e.lib.SetRecord(src.Category, r)
		return ""
	}
	e.stage(op, "VERIFYING")
	if err := e.lib.Check(src, list); err != nil {
		return why(err)
	}
	rec, err := e.lib.Save(src, list, e.now())
	if err != nil {
		return why(err)
	}
	rec.Enabled = e.lib.Record(src.Category).Enabled
	e.stage(op, "COMMITTING")
	running := e.o.Resolver.Running()
	if running {
		if err := e.o.Resolver.SetRules(ctx, e.lists(src.Category, nil, list.Index, e.personal()), e.exceptions()); err != nil {
			e.lib.Discard(src.Category, rec)
			return dnsDetail(err)
		}
	}
	rev := e.revision() + 1
	if err := e.store(func(tx *storage.Tx) error {
		tx.PutFilter(src.Category, rec)
		tx.PutSetting("revision", rev)
		return nil
	}); err != nil {
		if running {
			_ = e.o.Resolver.SetRules(e.ctx, e.activeLists(), e.exceptions())
		}
		e.lib.Discard(src.Category, rec)
		return filters.ReasonStorage
	}
	e.lib.Install(src.Category, rec, list.Index)
	e.update(func(m *model) { m.revision = rev })
	return ""
}

func (e *Engine) serviceStatus(c *call) (any, *agentapi.Error) {
	out := contracts.ServiceStatusResponse{Service: e.Status(), Updates: []contracts.UpdateStatus{}, Rules: e.rules()}
	out.Service.InstalledForUser = e.users[c.who.UID]
	e.mu.Lock()
	out.Preferences = e.m.prefsOf(c.who.UID)
	e.mu.Unlock()
	if e.o.Updates != nil {
		out.Updates = append(out.Updates, e.o.Updates()...)
	}
	return out, nil
}

// Status describes the service.
func (e *Engine) Status() contracts.ServiceStatus {
	e.mu.Lock()
	st := e.m.storage
	last := e.m.dnsTrouble
	e.mu.Unlock()
	s := contracts.ServiceStatus{AgentVersion: e.o.Version, SchemaVersion: contracts.SupportedSchemaVersion, Platform: e.o.Platform, StartedAt: stamp(e.started),
		Resolver: orElse(last, "stopped"), SecretStore: e.o.Secrets.State(), Storage: st}
	if e.o.Resolver.Running() {
		s.Resolver = "running"
	}
	if p := e.o.Resolver.Program(); p.State != resolver.ProgramMissing {
		s.ResolverProgram = &contracts.ServiceStatusResolverProgram{Origin: "system", State: p.State, Version: opt(p.Version)}
		if p.Bundled {
			s.ResolverProgram.Origin = "bundled"
		}
	}
	return s
}

// ClearAudit empties the administrative record, and the files that held it.
func (e *Engine) ClearAudit(ctx context.Context) error {
	if err := e.store(func(tx *storage.Tx) error { tx.ClearAudit(); return nil }); err != nil {
		return err
	}
	return e.db.Scrub(ctx) // the copies never had it
}

// FilterAge is the age of the oldest downloaded list in use. It is false when
// none is.
func (e *Engine) FilterAge() (time.Duration, bool) {
	var oldest time.Time
	for _, c := range []string{dns.Ads, dns.Trackers, dns.Phishing, dns.Malware} {
		r := e.lib.Record(c)
		if r.Enabled && r.File != "" && e.lib.Usable(c) && !r.LastGood.IsZero() && (oldest.IsZero() || r.LastGood.Before(oldest)) {
			oldest = r.LastGood
		}
	}
	return max(e.now().Sub(oldest), 0), !oldest.IsZero()
}

// Counters reads the tunnel and adds what the resolver counted.
func (e *Engine) Counters() agentapi.CounterSource { return counters{e} }

type counters struct{ e *Engine }

func (c counters) ReadCounters(ctx context.Context) (agentapi.Counters, error) {
	r, err := c.e.o.Adapter.ReadCounters(ctx)
	if err != nil {
		return r, err
	}
	c.e.flow.saw(r, c.e.mono())
	if t, ok := c.e.o.Resolver.Totals(ctx); ok {
		blocked := uint64(0)
		for _, n := range maps.All(t.Blocked) {
			blocked += n
		}
		r.DNSQueries, r.DNSBlocked = ptr(t.Queries), &blocked
	}
	return r, nil
}
