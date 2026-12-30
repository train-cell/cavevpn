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
	if e.unproven() && at(c.nextProof-mono, e.proveSoon) {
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
	if n := e.co.unproven; e.co.cur != nil && 0 < n && n <= quickLooks {
		gap = time.Duration(n) * unprovenGap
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
		address = address || e.asksAddress(l)
	}
	// Something newer may have ended this the last time. Then the guard still
	// lets out what was allowed on the network before.
	if f := e.renewGuard(ctx, l, reason != ""); f != nil && !f.interrupted {
		e.lost(l, f, nil)
		return findings{}
	}
	// Many things can end this before the address was asked for. Then the next
	// check does it.
	c.owed = c.owed || address
	silence, known := c.silence, c.names.wrong() != ""
	c.silence = false
	began := e.mono()
	before, counted := e.received(ctx)
	f := e.look(ctx, l)
	if c.cur == nil {
		return f
	}
	bad := f.judge()
	if !l.strict() && l.mode() != ModeFilters && f.proofs[CheckBlock].status != pass && !interrupted(ctx) {
		// The tunnel can work without its guard, and nobody has to lose it for that.
		// Setting the guard again helps when another program took it away.
		if f.proofs[CheckBlock].status == failed && e.mayRenew() {
			_ = e.renewGuard(ctx, l, true)
		}
		if bad == nil { // otherwise everything is looked at again below
			select {
			case <-ctx.Done():
			case <-time.After(secondLook):
				ip := f.ip
				if f = e.look(ctx, l); f.ip.status == "" {
					f.ip = ip
				}
				if c.cur == nil {
					return f
				}
				bad = f.judge()
			}
		}
	}
	// What was wrong before and still is needs no second look.
	if still := known && c.names.wrong() != ""; bad != nil && !still && !interrupted(ctx) {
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
			ip := f.ip
			f = e.look(ctx, l)
			if f.ip.status == "" {
				f.ip = ip
			}
			if c.cur == nil {
				return f
			}
			bad = f.judge()
		}
	}
	late := false
	if unanswered(bad) && l.mode() != ModeFilters && !interrupted(ctx) {
		others, rest := f.withoutNames(bad)
		if silence {
			began -= silenceLimit // that long the counters had stood still already
		}
		switch quiet := e.quiet(ctx, began, before, counted); {
		case interrupted(ctx):
		case quiet >= deadLimit:
			bad = e.noHandshake(f)
		case rest != nil:
			bad = rest // silence excuses the names and nothing else
		case quiet >= silenceLimit:
			e.waitForTunnel()
			return f
		default:
			late, bad, f = true, nil, others
		}
	}
	switch {
	case interrupted(ctx):
		c.nextCheck = e.mono() + 1 // still to be done
		return findings{}
	case bad != nil:
		e.lost(l, bad, &f)
		return f
	}
	if c.owed {
		c.owed = false
		f.ip = e.weigh(ctx, l, f.ip)
		if c.cur == nil {
			return f
		}
	}
	e.update(func(m *model) {
		switch p := f.proofs[CheckBlock]; {
		case p.status == pass || l.strict() || l.mode() == ModeFilters:
			c.unproven = 0
			if e.mono()-c.renewedAt >= renewRest {
				c.renewals = 0 // the last time helped
			}
		default:
			// Not seen is not gone. What was proven a moment ago counts until the
			// next look, which is due in seconds.
			if c.unproven++; c.unproven == 1 && p.status == unknown && m.f.proofs[CheckBlock].now(e.mono()) == pass {
				f.proofs[CheckBlock] = m.f.proofs[CheckBlock]
			}
		}
		e.adopt(m, l, f)
	})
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

// look is one round of checks of the connection that is up. A wrong address is
// dealt with at once, whatever else was found or got no answer.
func (e *Engine) look(ctx context.Context, l *link) findings {
	f := e.check(ctx, l, l.plan, e.co.owed)
	if f.ip.status == ipMismatch {
		e.co.owed = false
		f.ip = e.weigh(ctx, l, f.ip)
	}
	return f
}

func (e *Engine) recheckAddress() {
	c := &e.co
	l := c.cur
	ctx, done := e.begin(true)
	defer done()
	c.nextAddress, c.owed = 0, true
	a := e.askAddress(ctx, l)
	if interrupted(ctx) && a.status != ipMismatch {
		c.nextAddress = e.mono() + time.Second
		return
	}
	c.owed = false
	a = e.weigh(ctx, l, a)
	if c.cur == nil {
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
// is asked for once more, and only the right answer to that lets a strict
// connection go on: neither silence nor somebody who interrupts it does.
func (e *Engine) weigh(ctx context.Context, l *link, a addresses) addresses {
	if a.status == ipMismatch && !a.old {
		a = e.askAddress(ctx, l)
	}
	e.askNext(l, a)
	switch a.status {
	case ipMismatch:
		if l.strict() || l.needsIP() {
			e.holdBack(l, ReasonMismatch, a)
		}
	case ipUnreachable:
		if !l.needsIP() || l.skipIP {
			return a
		}
		e.mu.Lock()
		confirmed := e.m.f.exitIP == ipVerified && e.m.f.proofs[CheckExitIP].now(e.mono()) == pass
		e.mu.Unlock()
		if confirmed {
			return addresses{} // the last confirmation still counts
		}
		e.holdBack(l, ReasonVerifier, a)
	}
	return a
}

// askNext decides when the address is asked for after an answer, or after none.
func (e *Engine) askNext(l *link, a addresses) {
	c := &e.co
	switch {
	case a.status == ipMismatch && !a.old:
		// Nobody should read "wrong address" for longer than it is true.
		c.addressFail, c.nextAddress = 0, e.mono()+quietGap
	case a.status == ipUnreachable || a.old:
		// Nobody said anything, so it is not long until the next question.
		c.addressFail++
		wait, ok := backoff.Delay(c.addressFail, jitter())
		if !ok {
			wait = e.addressEvery(l)
		}
		c.nextAddress = e.mono() + wait
	default:
		c.addressFail, c.nextAddress = 0, 0 // with the regular checks
	}
}

// holdBack stops traffic although the tunnel works, because it does not lead
// where it should. It stays that way until a check says otherwise.
func (e *Engine) holdBack(l *link, reason string, a addresses) {
	c := &e.co
	c.cur, c.was, c.asked, c.retryAt, c.tries = nil, true, false, 0, 0
	guard := e.stop(l)
	e.update(func(m *model) {
		guard(m)
		m.f.phase, m.f.reason, m.f.exitIP = phaseBlocked, reason, a.status
		m.saw(l.exit, a)
		if p, ok := e.addressProof(l, a); ok {
			m.f.set(CheckExitIP, p) // what was proven before is not true any more
		}
		if x := m.exits[l.exit]; x != nil {
			x.ip = orElse(map[string]string{ipMismatch: ipMismatch}[a.status], x.ip)
		}
	})
	e.askSoon(a)
}

// askSoon brings the next look at a closed connection forward when it is only
// closed because nobody answers, first after a second and then less and less
// often. One wrong answer may have been a mistake of the service.
func (e *Engine) askSoon(a addresses) {
	c := &e.co
	if a.status != ipUnreachable && !a.old {
		c.addressFail = 0
		return
	}
	c.addressFail = max(c.addressFail, 1)
	if wait, ok := backoff.Delay(c.addressFail, jitter()); ok {
		c.nextCheck = min(c.nextCheck, e.mono()+wait)
		c.addressFail++
	}
}

// peek looks whether a connection that was given up would work again. It also
// keeps the proof fresh that traffic is stopped, and sees to it that it is.
func (e *Engine) peek() {
	c := &e.co
	if e.retryRule(); c.cur != nil || c.retryAt != 0 {
		return // it could begin this time
	}
	l := c.last
	ctx, done := e.begin(true)
	defer done()
	if l == nil || c.guard == nil {
		c.nextCheck = e.mono() + quietGap
		if c.want != nil && !e.frozen() && e.couldTry(ctx, *c.want) {
			e.again() // filters stop nothing, so no guard is there to look at
		} else if c.want != nil && !e.frozen() && e.unguarded(ctx, *c.want) {
			e.close(*c.want, nil)
		}
		return
	}
	e.mend(ctx, l)
	plan := *c.guard
	if l.mode() != ModeFilters && (c.refused || !c.made || plan.Tunnel == nil) {
		// There is no tunnel, or not even our own questions get out. What can be
		// told without them is whether an attempt would get as far as that.
		_ = e.proveBlock(ctx, l, plan)
		e.mend(ctx, l)
		e.planChecks()
		if c.want != nil && !c.refused && !e.frozen() && e.couldTry(ctx, *c.want) {
			e.again()
		}
		return
	}
	// An attempt would ask for the address as well. Asking here first keeps one
	// from starting that can only end the same way.
	ask := l.needsIP() || l.strict() && e.seenWrong(l)
	f := e.check(ctx, l, plan, ask)
	if f.taken() && f.proofs[CheckBlock].status != failed && !c.theirs && !e.frozen() && !interrupted(ctx) {
		// Nobody can look through a tunnel that is not there, so the exit could
		// come back unnoticed and everything would stay closed.
		actx, cancel := context.WithTimeout(ctx, tunnelLimit)
		err := e.system(actx, func(ctx context.Context) error { return e.o.Adapter.Activate(ctx, plan, e.recorder(c.op)) })
		cancel()
		if err == nil {
			f = e.check(ctx, l, plan, ask)
		}
	}
	if interrupted(ctx) {
		c.nextCheck = e.mono() + 1
		return
	}
	e.learned(l, f)
	if l.mode() != ModeFilters {
		e.mend(ctx, l)
	}
	e.planChecks()
	if f.judge() != nil {
		return
	}
	if why := addressFailure(l, f.ip); why != nil {
		// Whatever closed it first is over, and this is what is left.
		e.update(func(m *model) {
			if m.f.phase == phaseBlocked && !m.frozen {
				m.f.reason = why.reason
			}
		})
		e.askSoon(f.ip)
	} else if !e.frozen() {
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

// unproven reports whether a guard was put in place that nobody has seen working
// since. On a slow computer, or while it joins a network, setting it may take
// too long, and the look at it may be cut short.
func (e *Engine) unproven() bool {
	c := &e.co
	if c.cur != nil || c.guard == nil || c.last == nil || c.theirs || c.pauseEnd != 0 || c.last.mode() == ModeFilters {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return c.shut != closes(*c.guard) || e.m.f.proofs[CheckBlock].now(e.mono()) != pass
}

// proveSoon does not leave that to the next regular check. Until then everything
// could go past a guard that is not there.
func (e *Engine) proveSoon() {
	c := &e.co
	e.watchBlock()
	c.nextProof = e.mono() + min(time.Second<<min(c.proofs, 6), quietGap)
	c.proofs++
}

// mend sets the guard again when a check has found that it stops nothing, or
// when it was to close and did not. The adapter does that by itself when it sees
// a change, but it may miss one, or the guard could not be set the first time.
func (e *Engine) mend(ctx context.Context, l *link) {
	e.mu.Lock()
	holds := e.m.f.proofs[CheckBlock].status != failed && e.co.shut == closes(*e.co.guard)
	e.mu.Unlock()
	if holds || interrupted(ctx) || e.co.theirs || l.mode() == ModeFilters {
		return
	}
	if e.fasten(*e.co.guard) == nil {
		_ = e.proveBlock(ctx, l, *e.co.guard)
	}
}

// unguarded reports whether the guard of an earlier run is gone. That one was
// left in place because its tunnel still worked, and nobody else watches it.
func (e *Engine) unguarded(ctx context.Context, t target) bool {
	if t.mode() == ModeFilters {
		return false
	}
	states, err := adapterCalls{e}.Inspect(ctx, e.jn().Resources())
	return err == nil && !slices.ContainsFunc(states, func(s platform.ResourceState) bool {
		return s.Resource.Kind == "firewall" && s.State != "missing"
	})
}

// couldTry reports whether what stopped the last attempt before it began is
// over: no way to the exit, or keys that could not be read.
func (e *Engine) couldTry(ctx context.Context, t target) bool {
	if e.reason() == "STORAGE_FULL" && !e.jn().HasRoom() {
		return false
	}
	// Nobody looks after the guard while this waits for a system without a word.
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()
	links, f := e.links(ctx, t)
	if f != nil || e.barred(links[0]) != nil {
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
	c.tries, c.retryAt, c.refused, c.asked = 0, e.mono()+1, false, false
}

// mayRenew says whether the guard is set again now for a connection that goes on
// without it. Three times that is done at once. After that it is not a mishap:
// another program takes it away or keeps it from working, and every time can cost
// the other programs their connections. So the time in between doubles, up to an
// hour. A guard that is proven two minutes later has helped, and the next time
// counts as the first one again.
func (e *Engine) mayRenew() bool {
	c := &e.co
	gap := time.Duration(0)
	if more := c.renewals - renewTries; more >= 0 {
		gap = renewGap << min(more, 7)
	}
	if c.renewals > 0 && e.mono()-c.renewedAt < gap {
		return false
	}
	c.renewals, c.renewedAt = c.renewals+1, e.mono()
	return true
}

// renewGuard adapts the exceptions for the local network to the network the
// computer is on now. After sleep and on another network the system may have
// changed underneath, so again sets the guard even when it should be the same.
func (e *Engine) renewGuard(ctx context.Context, l *link, again bool) *failure {
	lan := e.lan(l.target, l.plan)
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
			// Without a connection it is the tunnel of an attempt, which finds out
			// by itself that nobody answers. Counted as news, it would start the
			// attempts from the beginning, and the person would wait for longer.
			if c.cur != nil {
				reason = orElse(reason, ReasonTunnel)
			}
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
	// Its supervisor starts it again and reports back. Until then names do not
	// resolve, and nobody else is asked instead.
	f := e.heard(platform.Finding{Status: unknown}, err)
	if err == nil && f.Status == unknown {
		f.Status = pass // where this computer asks has not changed
	}
	e.update(func(m *model) {
		m.f.set(CheckDNS, proof{status: f.Status, detail: f.ReasonCode, wall: e.now(), at: e.mono(), ttl: localTTL})
	})
	switch {
	case c.names.wrong() != "":
		c.nextCheck = e.mono() + 1
	case err != nil:
		c.nextCheck = min(c.nextCheck, e.mono()+5*time.Second)
	}
}

func (e *Engine) portal() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.network.CaptivePortal != nil && *e.m.network.CaptivePortal
}

const (
	detailSilent     = "NO_HANDSHAKE"
	detailSilentWifi = "NO_HANDSHAKE_ON_WIFI"
)

// maybePortal reports whether a sign-in page could be what keeps the exit from
// answering. Not every system says that there is one. Where a connection worked
// already since the start, nobody has to think of it.
func (e *Engine) maybePortal() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := e.m.network
	return n.Kind == "wifi" && n.CaptivePortal == nil && (n.ID == "" || n.ID != e.m.workedOn)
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
		lan := e.lan(c.last.target, *c.guard)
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
		e.lost(l, f, nil)
	}
	return f
}
