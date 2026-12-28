package darwin

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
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
		v.DNS = a.checkDNS(ctx, p, a.askAny(ctx, p.DNS.Servers))
		return v, ctx.Err()
	}
	w := a.running()
	if w == nil {
		down := finding("fail", reasonLinkDown)
		v.Tunnel, v.Route, v.DNS, v.EgressV4, v.EgressV6 = down, down, down, down, down
		return v, nil
	}
	var answered bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); answered = a.askAny(ctx, p.DNS.Servers) }()
	v.Tunnel = waitHandshake(ctx, w)
	wg.Wait()
	v.Route = a.checkRoute(ctx, p)
	v.DNS = a.checkDNS(ctx, p, answered)
	v.EgressV4 = a.checkFamily(ctx, p, false, v.Tunnel, answered)
	v.EgressV6 = a.checkFamily(ctx, p, true, v.Tunnel, answered)
	return v, ctx.Err()
}

func finding(status, reason string) platform.Finding {
	return platform.Finding{Status: status, ReasonCode: reason, CheckedAt: time.Now()}
}

func (a *Adapter) keepChecks(v platform.Verification) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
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
	if note := a.read(digestFile); note != "" && rulesDigest(l) != note {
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
	return finding("pass", "")
}

func waitHandshake(ctx context.Context, w wire) platform.Finding {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	const fresh = 3 * time.Minute // older keys are no longer accepted
	for {
		s, err := w.stats()
		if err == nil && !s.handshake.IsZero() && time.Since(s.handshake) < fresh {
			return finding("pass", "")
		}
		select {
		case <-ctx.Done():
			return finding("fail", reasonNoHandshake)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (a *Adapter) checkRoute(ctx context.Context, p platform.Plan) platform.Finding {
	for _, r := range tunnelRoutes(p) {
		if a.linkFor(ctx, sample(r)) != tunnelLink {
			return finding("fail", reasonRouteMissing)
		}
	}
	// macOS has no second routing table. Traffic to these places does not leave
	// in the open, because the guard blocks it, but it does not work either.
	if out, err := a.sys.run(ctx, "", netstat, "-rn"); err == nil && len(bypassRoutes(out, p.Tunnel.Endpoint.Addr())) > 0 {
		return finding("unknown", reasonBypassRoute)
	}
	return finding("pass", "")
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
	if !answered {
		return finding("fail", reasonDNSUnavailable)
	}
	return finding("pass", "")
}

func (a *Adapter) checkFamily(ctx context.Context, p platform.Plan, v6 bool, tunnel platform.Finding, answered bool) platform.Finding {
	hasAddr := slices.ContainsFunc(p.Tunnel.Addresses, func(x netip.Prefix) bool { return x.Addr().Is6() == v6 })
	if !hasAddr || !policy.CoversFamily(p.Tunnel.AllowedIPs, v6) {
		return finding("unsupported", reasonFamilyBlocked) // the exit does not carry it, so it is closed
	}
	if tunnel.Status != "pass" {
		return finding("fail", tunnel.ReasonCode)
	}
	for _, s := range p.DNS.Servers {
		if answered && s.Is6() == v6 && !s.IsLoopback() {
			return finding("pass", "")
		}
	}
	return finding("pass", reasonNotObserved)
}

func (a *Adapter) askAny(ctx context.Context, servers []netip.Addr) bool {
	got := make(chan bool, len(servers))
	for _, s := range servers {
		go func() { got <- a.sys.ask(ctx, s) }()
	}
	for range servers {
		if <-got {
			return true
		}
	}
	return false
}
