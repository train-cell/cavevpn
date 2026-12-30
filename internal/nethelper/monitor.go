package nethelper

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Checks are rare while nothing happens and frequent while something is
// wrong, so an idle machine stays idle.
const (
	checkUsed   = 15 * time.Second // somebody uses the tunnel
	checkIdle   = 60 * time.Second
	checkBroken = 5 * time.Second
	usedWindow  = 3 * time.Minute // a WireGuard session lasts this long
)

func (e *Engine) watchMachine(ctx context.Context, changes <-chan string) {
	delay := time.Duration(0)
	retry := checkBroken
	for {
		var kind string
		if delay == 0 {
			delay = checkUsed
		}
		tick := make(chan struct{})
		stop := e.clock.AfterFunc(delay, func() { close(tick) })
		select {
		case <-ctx.Done():
			stop()
			return
		case k, ok := <-changes:
			if !ok {
				changes = nil
			}
			kind = k
		case <-e.wake:
		case <-tick:
		}
		stop()
		if ctx.Err() != nil {
			return
		}

		switch kind {
		case "network":
			e.networkChanged(ctx)
		case "rules":
			e.rulesTouched(ctx)
		}
		e.keepSettings(ctx)
		e.mu.RLock()
		healthy := e.healthy
		e.mu.RUnlock()
		if !healthy {
			if err := e.Repair(ctx); err != nil {
				delay, retry = retry, min(retry*2, time.Minute)
				continue
			}
			retry = checkBroken
		}
		delay = e.checkAll(ctx)
	}
}

// keepSettings turns forwarding on again when another program reset it, for
// example by loading the settings of the whole system. Nobody is interrupted.
func (e *Engine) keepSettings(ctx context.Context) {
	if m, err := e.sys.Machine(); err != nil || !m.SettingsLost {
		return
	}
	if e.take() != nil {
		return
	}
	defer e.change.Unlock()
	e.log.Warn("another program changed kernel settings the gateway needs, they are being put back")
	if err := e.sys.Base(ctx, e.view()); err != nil {
		e.log.Error("the settings could not be put back", "cause", cause(err))
		e.setHealthy(false)
	}
}

// networkChanged refreshes which public ranges count as local, because the
// home network can hand out a new one at any time.
func (e *Engine) networkChanged(ctx context.Context) {
	m, err := e.sys.Machine()
	if err != nil {
		return
	}
	if e.take() != nil {
		return
	}
	defer e.change.Unlock()
	e.mu.Lock()
	same := slices.Equal(m.OnLink, e.machine.OnLink)
	e.machine = m
	e.mu.Unlock()
	if same {
		return
	}
	if err := e.sys.Rules(ctx, e.view()); err != nil {
		e.log.Error("the rules do not know the new network yet", "cause", cause(err))
		e.setHealthy(false)
	}
}

// rulesTouched puts the project's own rules back when another program changed
// or removed them, for example by reloading the whole firewall. After a few
// times it stops: fighting another program helps nobody, and devices without
// rules have no way out anyway.
func (e *Engine) rulesTouched(ctx context.Context) {
	if e.take() != nil {
		return
	}
	defer e.change.Unlock()
	v := e.view()
	if ok, err := e.sys.Intact(ctx, v); err != nil || ok {
		if err == nil {
			e.setForeign(false)
		}
		return
	}
	now := e.clock.Mono()
	e.restored = slices.DeleteFunc(e.restored, func(t time.Duration) bool { return now-t > 10*time.Minute })
	if len(e.restored) >= 5 {
		e.log.Error("another program keeps changing the gateway's rules")
		e.setForeign(true)
		e.publish(Event{Kind: "rules"})
		return
	}
	e.restored = append(e.restored, now)
	e.log.Warn("another program changed the gateway's rules, they are being put back")
	if err := e.sys.Rules(ctx, v); err != nil {
		e.log.Error("the rules could not be put back", "cause", cause(err))
		e.setHealthy(false)
		e.poke()
	}
	e.publish(Event{Kind: "rules"})
}

// Repair rebuilds the machine from the confirmed state. Devices are closed
// while it runs.
func (e *Engine) Repair(ctx context.Context) error {
	if err := e.take(); err != nil {
		return err
	}
	defer e.change.Unlock()
	e.mu.RLock()
	waiting := e.pending != nil
	e.mu.RUnlock()
	if waiting {
		return fail("BUSY", "change-waiting")
	}
	if err := e.build(context.WithoutCancel(ctx)); err != nil {
		e.log.Error("the machine is closed for devices until a retry succeeds", "code", Code(err), "detail", Detail(err), "cause", cause(err))
		e.publish(Event{Kind: "policy"})
		return err
	}
	e.publish(Event{Kind: "policy"})
	return nil
}

// mend puts back what somebody removed from the machine by hand, such as a
// tunnel or a route. Without it a profile would stay cut until the next change.
// Every step leaves alone what is right, so other profiles notice nothing.
func (e *Engine) mend(ctx context.Context, gen uint64, list []Health) bool {
	broken, routes := false, false
	for _, h := range list {
		broken = broken || !h.Local()
		routes = routes || h.Route.Status == "fail"
	}
	if !broken {
		e.mendWait = 0
		return false
	}
	if e.clock.Mono() < e.nextMend || !e.tryTake() {
		return false
	}
	defer e.change.Unlock()
	e.mu.RLock()
	same := e.gen == gen
	e.mu.RUnlock()
	v := e.view()
	part := e.sys.Missing(v)
	if part == "" && routes {
		part = "route"
	}
	if !same || part == "" {
		return false
	}
	// Somebody may keep removing it. Then trying gets rarer.
	e.mendWait = min(max(checkBroken, e.mendWait*2), 5*time.Minute)
	e.nextMend = e.clock.Mono() + e.mendWait
	e.log.Warn("a part of the gateway is gone, it is being put back", "part", part)
	for _, step := range []func(context.Context, netstate.View) error{e.sys.Base, e.sys.SyncPeers, e.sys.Paths, e.sys.Resolvers} {
		if err := step(ctx, v); err != nil {
			e.log.Error("the part could not be put back", "part", part, "cause", cause(err))
			return false
		}
	}
	return true
}

// checkAll tests every profile in use and returns when to test again.
func (e *Engine) checkAll(ctx context.Context) time.Duration {
	e.mu.RLock()
	gen := e.gen
	e.mu.RUnlock()
	v := e.view()
	next, used := checkIdle, e.used(ctx, v)
	if used {
		next = checkUsed
	}
	list := e.probeAll(ctx, v)
	if e.mend(ctx, gen, list) {
		return time.Second
	}
	e.saveWrong() // once more, when the disk did not take it the last time
	silent, behind := false, false
	for _, h := range list {
		if ctx.Err() != nil {
			return next
		}
		silent = silent || h.Upstream.Status == "fail" && h.Tunnel.Status == "pass"
		if !h.Local() {
			next = checkBroken
		} else if used || h.Address.Status != "pass" {
			// Only through a tunnel that works, and rarely when nobody uses it.
			h.Address = e.address(ctx, v, *v.Policy.ProfileByID(h.ProfileID), false)
		}
		e.mu.Lock()
		if e.gen != gen {
			// The machine changed while this ran. The result describes a past one.
			e.mu.Unlock()
			e.saveWrong()
			return checkBroken
		}
		changed := !sameHealth(e.health[h.ProfileID], h)
		e.health[h.ProfileID] = h
		e.mu.Unlock()
		// The gate follows before anything slow, such as the disk or the
		// question about the next exit, which may take long to stay silent.
		var news bool
		behind, news = e.follow(ctx, gen)
		if changed || news {
			e.publish(Event{Kind: "health"})
		}
		e.saveWrong()
	}
	switch {
	case behind:
		next = time.Second
	case silent:
		// Nobody is cut off for it, so it has to be seen soon when the exit goes too.
		next = checkBroken
	}
	return next
}

// follow moves the gate to where the proofs say: a profile that promises
// everything closes when proof is missing and opens again when it returns.
// behind means that this has to be tried again soon. news means that people
// hear something else about a path now, which can be later than the proof.
func (e *Engine) follow(ctx context.Context, gen uint64) (behind, news bool) {
	if !e.gateWaits() {
		return false, false
	}
	if !e.tryTake() {
		return true, false // somebody changes something else right now
	}
	defer e.change.Unlock()
	e.mu.RLock()
	waiting, same, known := e.pending != nil, e.gen == gen, e.gated
	e.mu.RUnlock()
	if !same {
		return true, false
	}
	if err := e.openProven(ctx); err != nil {
		e.log.Error("the gate did not move, it is tried again", "cause", cause(err))
		if !waiting {
			e.setHealthy(false)
		}
		return true, known // nobody knows where the gate is from now on
	}
	return false, true
}

func (e *Engine) used(ctx context.Context, v netstate.View) bool {
	var st Status
	if err := e.sys.Observe(ctx, v, &st); err != nil {
		return true
	}
	now := e.clock.Now()
	for _, p := range st.Peers {
		if !p.LastHandshake.IsZero() && now.Sub(p.LastHandshake) < usedWindow {
			return true
		}
	}
	return false
}

func (e *Engine) setForeign(on bool) {
	e.mu.Lock()
	e.foreign = on
	e.mu.Unlock()
}

// probeAll tests all profiles at the same time, so one that has to wait for a
// silent exit does not hold up the others.
func (e *Engine) probeAll(ctx context.Context, v netstate.View) []Health {
	used := v.Policy.InUse()
	out := make([]Health, len(used))
	var wg sync.WaitGroup
	for i, p := range used {
		wg.Go(func() {
			defer crash.Report()
			out[i] = e.probe(ctx, v, p)
		})
	}
	wg.Wait()
	return out
}

func (e *Engine) probe(ctx context.Context, v netstate.View, p netstate.Profile) Health {
	short, cancel := context.WithTimeout(ctx, 8*time.Second) // two questions to a silent provider, and a rest
	defer cancel()
	h := e.sys.Probe(short, v, p)
	e.mu.RLock()
	h.ProfileID, h.Address = p.ID, e.addressLocked(p)
	h.Gate = e.gateLocked(p.Slot)
	e.mu.RUnlock()
	return h
}

func (e *Engine) keepHealth(h Health) {
	e.mu.Lock()
	e.health[h.ProfileID] = h
	e.mu.Unlock()
}

func sameHealth(a, b Health) bool {
	eq := func(x, y Finding) bool {
		return x.Status == y.Status && x.Code == y.Code && slices.Equal(x.Missing, y.Missing)
	}
	return a.Gate == b.Gate && eq(a.Resolver, b.Resolver) && eq(a.Filters, b.Filters) && eq(a.Upstream, b.Upstream) &&
		eq(a.Tunnel, b.Tunnel) && eq(a.Route, b.Route) && eq(a.IPv4, b.IPv4) && eq(a.IPv6, b.IPv6) && eq(a.Address, b.Address)
}

// Probe tests one profile now and returns the result.
func (e *Engine) Probe(ctx context.Context, profile string) (Health, error) {
	v := e.view()
	p := v.Policy.ProfileByID(profile)
	if p == nil {
		return Health{}, fail("NOT_FOUND", "profile")
	}
	inUse := false
	for _, u := range v.Policy.InUse() {
		inUse = inUse || u.ID == profile
	}
	if !inUse {
		return Health{}, fail("NOT_FOUND", "profile-not-in-use")
	}
	h := e.probe(ctx, v, *p)
	e.keepHealth(h)
	return h, nil
}

// schedule sets the timers for the next expiry of a rule and an invitation.
func (e *Engine) schedule() {
	now := e.now()
	e.mu.RLock()
	next, ok := e.running.NextExpiry()
	var peer time.Time
	for _, p := range e.peers {
		if p.State == netstate.PeerPending && p.ExpiresAt != nil && (peer.IsZero() || p.ExpiresAt.Before(peer)) {
			peer = *p.ExpiresAt
		}
	}
	e.mu.RUnlock()
	if ok && next.After(now) {
		e.after("expiry", next.Sub(now), e.expireRules)
	} else {
		e.cancel("expiry")
		if ok {
			e.after("expiry", e.untilNextExpiry(now), e.expireRules)
		}
	}
	if !peer.IsZero() {
		e.after("peers", max(0, peer.Sub(now)), func() { e.dropExpired(context.Background()) })
	} else {
		e.cancel("peers")
	}
}

// untilNextExpiry skips entries that already ended and are kept in the policy
// only as a record.
func (e *Engine) untilNextExpiry(now time.Time) time.Duration {
	v := e.view()
	if next, ok := v.Policy.NextExpiry(); ok {
		return max(0, next.Sub(now))
	}
	return 24 * time.Hour
}

// expireRules writes rules and exceptions again without the ones that ended.
func (e *Engine) expireRules() {
	if e.take() != nil {
		return
	}
	defer e.change.Unlock()
	ctx := context.Background()
	now := e.now() // also raises the saved time, which is written below
	e.mu.Lock()
	e.gen++
	var ended []netstate.Peer
	for _, r := range e.running.Rules {
		if r.ExpiresAt != nil && !now.Before(*r.ExpiresAt) {
			for _, p := range e.peers {
				if e.running.GroupOf(p) == r.GroupID {
					ended = append(ended, p)
				}
			}
		}
	}
	st := e.st
	e.mu.Unlock()
	if err := e.files.write(fileState, st); err != nil {
		e.log.Error("the time of the last expiry was not saved", "cause", cause(err))
	}
	v := e.view()
	err := e.sys.Rules(ctx, v)
	if err == nil {
		err = e.sys.Exceptions(ctx, v)
	}
	for _, p := range ended {
		if err == nil {
			err = e.sys.ForgetFlows(ctx, addresses(p))
		}
	}
	if err != nil {
		e.log.Error("an expired rule is still in force", "cause", cause(err))
		e.setHealthy(false)
		e.poke()
	}
	e.schedule()
	e.publish(Event{Kind: "policy"})
}

func (e *Engine) poke() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) after(name string, d time.Duration, f func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if stop, ok := e.timers[name]; ok {
		stop()
	}
	e.timers[name] = e.clock.AfterFunc(d, f)
}

func (e *Engine) cancel(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if stop, ok := e.timers[name]; ok {
		stop()
		delete(e.timers, name)
	}
}

// Watch returns events until stop is called. A watcher that does not keep up
// loses events and must read the status again, which it does anyway.
func (e *Engine) Watch() (<-chan Event, func()) {
	c := make(chan Event, 16)
	e.mu.Lock()
	e.watchers[c] = struct{}{}
	e.mu.Unlock()
	return c, func() {
		e.mu.Lock()
		delete(e.watchers, c)
		e.mu.Unlock()
	}
}

func (e *Engine) publish(ev Event) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for c := range e.watchers {
		select {
		case c <- ev:
		default:
		}
	}
}
