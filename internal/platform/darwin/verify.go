package darwin

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

// Verify looks at what really happens, not at what was configured.
func (a *Adapter) Verify(ctx context.Context, p platform.Plan) (platform.Verification, error) {
	var v platform.Verification
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return v, err
	}
	defer func() { a.keepChecks(v) }()
	v.Block = a.checkBlock(ctx, p)
	none := finding("unsupported", reasonNotApplicable)
	if p.Tunnel == nil {
		v.Tunnel, v.Route, v.EgressV4, v.EgressV6 = none, none, none, none
		v.DNS = a.checkDNS(ctx, p, a.askAll(ctx, p.DNS.Servers).any)
		return v, ctx.Err()
	}
	w := a.running()
	if w == nil {
		down := finding("fail", reasonLinkDown)
		v.Tunnel, v.Route, v.DNS, v.EgressV4, v.EgressV6 = down, down, down, down, down
		return v, nil
	}
	var got answers
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); got = a.askAll(ctx, p.DNS.Servers) }()
	v.Tunnel = waitHandshake(ctx, w, p.Tunnel)
	wg.Wait()
	v.Route = a.checkRoute(ctx, p)
	v.DNS = a.checkDNS(ctx, p, got.any)
	v.EgressV4 = a.checkFamily(ctx, p, false, v.Block, v.Tunnel, got.v4)
	v.EgressV6 = a.checkFamily(ctx, p, true, v.Block, v.Tunnel, got.v6)
	return v, ctx.Err()
}

func finding(status, reason string) platform.Finding {
	return platform.Finding{Status: status, ReasonCode: reason, CheckedAt: time.Now()}
}

func (a *Adapter) keepChecks(v platform.Verification) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.looked = time.Time{} // the check itself sent packets into the guard, and a new connection counts from here
	a.checks = map[string]platform.Finding{"tunnel": v.Tunnel, "route": v.Route, "dns": v.DNS, "block": v.Block,
		"egressV4": v.EgressV4, "egressV6": v.EgressV6}
}

func (a *Adapter) checkBlock(ctx context.Context, p platform.Plan) platform.Finding {
	g := policy.BuildGuard(p, time.Now())
	if g.Empty() {
		return finding("unsupported", reasonNotApplicable)
	}
	l := a.listing(ctx)
	if l == "" {
		return finding("fail", reasonGuardMissing)
	}
	if note := a.note(); note != "" && rulesDigest(l) != note {
		return finding("fail", reasonGuardChanged)
	}
	// The rules can look right and still not be asked.
	main, err := a.sys.run(ctx, "", pfctl, "-s", "rules")
	if err != nil {
		return finding("unknown", reasonGuardMissing)
	}
	if mainEvaluates(main) != nil {
		return finding("fail", reasonGuardIneffect)
	}
	if !g.Block {
		return finding("pass", "")
	}
	seen := false
	for _, to := range []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()} {
		up, err := a.uplinkFor(ctx, to)
		if err != nil {
			continue
		}
		before := a.liveCounts(ctx)[policy.CounterGuard]
		sent := a.sys.probe(up.index, to.Is6())
		switch {
		case a.liveCounts(ctx)[policy.CounterGuard] > before:
			seen = true // the last rule of the guard caught it
		case sent == nil:
			return finding("fail", reasonGuardIneffect)
		}
	}
	if !seen {
		return finding("unknown", reasonNotObserved)
	}
	if a.stillAround(ctx) {
		return finding("unknown", reasonOldWays)
	}
	return finding("pass", "")
}

// waitHandshake asks again and again, because the tunnel tells nobody when it is
// there. An exit that works answers within one trip, so the first questions are
// close together. After that each pause is a quarter of the time so far. With a dead
// exit the checks follow each other for more than a minute, and asking every 5
// milliseconds all that time woke the computer about 600 times a second.
func waitHandshake(ctx context.Context, w wire, t *platform.Tunnel) platform.Finding {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	began := time.Now()
	const fresh = 3 * time.Minute // older keys are no longer accepted
	for {
		s, err := w.stats()
		if err == nil && !local.SameTunnel(t, s.own, s.peers...) {
			return finding("fail", reasonLinkChanged)
		}
		if err == nil && !s.handshake.IsZero() && time.Since(s.handshake) < fresh {
			return finding("pass", "")
		}
		select {
		case <-ctx.Done():
			return finding("fail", reasonNoHandshake)
		case <-time.After(min(max(time.Since(began)/4, 5*time.Millisecond), 200*time.Millisecond)):
		}
	}
}

func (a *Adapter) checkRoute(ctx context.Context, p platform.Plan) platform.Finding {
	table, err := a.sys.run(ctx, "", netstat, "-rn")
	if !a.leadIntoTunnel(ctx, tunnelRoutes(p), table) {
		return finding("fail", reasonRouteMissing)
	}
	// macOS has no second routing table. Traffic to these places does not leave
	// in the open, because the guard blocks it, but it does not work either.
	if err == nil && len(bypassRoutes(table, p.Tunnel.Endpoint.Addr())) > 0 {
		return finding("unknown", reasonBypassRoute)
	}
	return finding("pass", "")
}

// leadIntoTunnel reports whether all these routes are there and are ours. The kernel
// is asked about one of each family, about every single address, and about whatever
// is not in the table. Asking about all of them would start a program for each, and
// that every minute.
func (a *Adapter) leadIntoTunnel(ctx context.Context, routes []netip.Prefix, table string) bool {
	ours, asked := ownRoutes(table), map[bool]bool{}
	for _, r := range routes {
		v6 := r.Addr().Is6()
		if !r.IsSingleIP() {
			if asked[v6] && slices.Contains(ours, r) {
				continue
			}
			asked[v6] = true
		}
		if a.linkFor(ctx, sample(r)) != tunnelLink {
			return false
		}
	}
	return true
}

func (a *Adapter) checkDNS(ctx context.Context, p platform.Plan, answered bool) platform.Finding {
	if !p.DNS.Manage {
		return finding("unsupported", reasonNotApplicable)
	}
	out, err := a.sys.run(ctx, "", scutil, "--dns")
	if err != nil {
		return finding("unknown", reasonDNSNotManaged)
	}
	if !decidesAllNames(parseResolvers(out), p.DNS.Servers) {
		return finding("fail", reasonDNSNotManaged)
	}
	if !answered || a.stillNameless(ctx) {
		return finding("fail", reasonDNSUnavailable)
	}
	return finding("pass", "")
}

func (a *Adapter) checkFamily(ctx context.Context, p platform.Plan, v6 bool, block, tunnel platform.Finding, answered bool) platform.Finding {
	hasAddr := slices.ContainsFunc(p.Tunnel.Addresses, func(x netip.Prefix) bool { return x.Addr().Is6() == v6 })
	if !hasAddr || !policy.CoversFamily(p.Tunnel.AllowedIPs, v6) {
		// An older connection of another program goes around PF in both families
		// alike. For everything new this one is closed.
		if block.Status != "pass" && block.ReasonCode != reasonOldWays {
			return finding(block.Status, block.ReasonCode)
		}
		return finding("unsupported", reasonFamilyBlocked) // the exit does not carry it, and the guard holds it back
	}
	if tunnel.Status != "pass" {
		return finding("fail", tunnel.ReasonCode)
	}
	if answered {
		return finding("pass", "")
	}
	// The packets go into the tunnel. Whether the exit carries them on is not
	// known, and has to be said.
	return finding("pass", reasonNoAnswer)
}

// answers says which DNS servers replied: any of them, and one behind the
// tunnel for each address family.
type answers struct{ any, v4, v6 bool }

// lateAnswer is how long the other servers get after the first reply.
const lateAnswer = time.Second

// askAll asks every server at once. The first reply is not the end, because an
// answer over IPv4 says nothing about IPv6.
func (a *Adapter) askAll(ctx context.Context, servers []netip.Addr) (got answers) {
	replies := make(chan netip.Addr, len(servers))
	var want answers
	for _, s := range servers {
		want.v4 = want.v4 || s.Is4() && !s.IsLoopback()
		want.v6 = want.v6 || s.Is6() && !s.IsLoopback()
		go func() {
			if !a.sys.ask(ctx, s) {
				s = netip.Addr{}
			}
			replies <- s
		}()
	}
	var late <-chan time.Time
	for range servers {
		select {
		case <-late:
			return got
		case s := <-replies:
			if !s.IsValid() {
				continue
			}
			got.any = true
			got.v4 = got.v4 || s.Is4() && !s.IsLoopback()
			got.v6 = got.v6 || s.Is6() && !s.IsLoopback()
		}
		if got.v4 == want.v4 && got.v6 == want.v6 {
			return got
		}
		if late == nil {
			late = time.After(lateAnswer)
		}
	}
	return got
}
