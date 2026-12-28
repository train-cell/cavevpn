package windows

import (
	"context"
	"errors"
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
	v.Block = a.checkBlock(p)
	if p.Tunnel == nil {
		none := finding("unsupported", reasonNotApplicable)
		v.Tunnel, v.Route, v.EgressV4, v.EgressV6 = none, none, none, none
		v.DNS = a.checkDNS(p, a.askAny(ctx, p.DNS.Servers))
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
	v.Route = a.checkRoute(p, w.link())
	v.DNS = a.checkDNS(p, answered)
	v.EgressV4 = checkFamily(p, false, v.Tunnel, answered)
	v.EgressV6 = checkFamily(p, true, v.Tunnel, answered)
	return v, ctx.Err()
}

func finding(status, reason string) platform.Finding {
	return platform.Finding{Status: status, ReasonCode: reason, CheckedAt: time.Now()}
}

func (a *Adapter) keepChecks(v platform.Verification) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.checks = map[string]platform.Finding{"tunnel": v.Tunnel, "dns": v.DNS, "block": v.Block, "egressV4": v.EgressV4, "egressV6": v.EgressV6}
}

func (a *Adapter) checkBlock(p platform.Plan) platform.Finding {
	g := policy.BuildGuard(p, time.Now())
	if g.Empty() {
		return finding("unsupported", reasonNotApplicable)
	}
	st, err := a.sys.filters()
	switch {
	case err != nil:
		return finding("unknown", reasonGuardMissing)
	case len(st.ids) == 0 || p.Strict && st.boot == 0:
		return finding("fail", reasonGuardMissing)
	case st.foreign > 0 || digest(st.ids) != a.note():
		return finding("fail", reasonGuardChanged)
	case !g.Block:
		return finding("pass", "")
	}
	// The filters can be listed and still not decide, so try it.
	seen := false
	for _, v6 := range []bool{false, true} {
		up, err := a.sys.uplink(v6)
		if err != nil {
			continue
		}
		switch err := a.sys.probe(up.index, v6); {
		case err == nil:
			return finding("fail", reasonGuardIneffect)
		case errors.Is(err, errBlocked):
			seen = true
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

var samples = []netip.Addr{netip.MustParseAddr("1.0.0.1"), netip.MustParseAddr("198.51.100.1"),
	netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2600::1")}

func (a *Adapter) checkRoute(p platform.Plan, link uint64) platform.Finding {
	for _, s := range samples {
		if policy.CoversFamily(p.Tunnel.AllowedIPs, s.Is6()) && !a.sys.routesTo(link, s) {
			return finding("fail", reasonRouteMissing)
		}
	}
	// Windows has one routing table. Traffic to these places does not leave in
	// the open, because the guard blocks it, but it does not work either.
	if len(a.sys.bypass(link)) > 0 {
		return finding("unknown", reasonBypassRoute)
	}
	return finding("pass", "")
}

func (a *Adapter) checkDNS(p platform.Plan, answered bool) platform.Finding {
	if !p.DNS.Manage {
		return finding("unsupported", reasonNotApplicable)
	}
	if s, ok := a.sys.dns(); !ok || !slices.Equal(s, p.DNS.Servers) {
		return finding("fail", reasonDNSNotManaged)
	}
	if !answered {
		return finding("fail", reasonDNSUnavailable)
	}
	return finding("pass", "")
}

func checkFamily(p platform.Plan, v6 bool, tunnel platform.Finding, answered bool) platform.Finding {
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
