package windows

import (
	"context"
	"errors"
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
	if p.Tunnel == nil {
		none := finding("unsupported", reasonNotApplicable)
		v.Tunnel, v.Route, v.EgressV4, v.EgressV6 = none, none, none, none
		v.DNS = a.checkDNS(p, a.askAll(ctx, p.DNS.Servers).any)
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
	v.Route = a.checkRoute(p, w.link())
	v.DNS = a.checkDNS(p, got.any)
	v.EgressV4 = checkFamily(p, false, v.Block, v.Tunnel, got.v4)
	v.EgressV6 = checkFamily(p, true, v.Block, v.Tunnel, got.v6)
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

func (a *Adapter) checkBlock(ctx context.Context, p platform.Plan) platform.Finding {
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
	said := []error{errNoWay, errNoWay}
	var wg sync.WaitGroup
	for i, v6 := range []bool{false, true} {
		if up, err := a.sys.uplink(v6); err == nil {
			wg.Go(func() { said[i] = a.sys.probe(ctx, up.index, v6) })
		}
	}
	wg.Wait()
	var blocked, left, unclear bool
	for _, err := range said {
		switch {
		case err == nil:
			left = true
		case errors.Is(err, errBlocked):
			blocked = true
		case !errors.Is(err, errNoWay):
			unclear = true
		}
	}
	switch {
	case left:
		return finding("fail", reasonGuardIneffect)
	case unclear:
		return finding("unknown", reasonNotConfirmed)
	case !blocked:
		return finding("unknown", reasonNotObserved)
	}
	return finding("pass", "")
}

func waitHandshake(ctx context.Context, w wire, t *platform.Tunnel) platform.Finding {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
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
		case <-time.After(5 * time.Millisecond):
		}
	}
}

var samples = []netip.Addr{netip.MustParseAddr("1.0.0.1"), netip.MustParseAddr("198.51.100.1"),
	netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2600::1")}

func (a *Adapter) checkRoute(p platform.Plan, link uint64) platform.Finding {
	others := a.sys.bypass(link)
	for _, v6 := range []bool{false, true} {
		if !policy.CoversFamily(p.Tunnel.AllowedIPs, v6) {
			continue
		}
		// An address that another route takes says nothing about ours. With none
		// left to ask about, nothing of this family goes into the tunnel.
		asked := false
		for _, s := range samples {
			if s.Is6() != v6 || slices.ContainsFunc(others, func(o netip.Prefix) bool { return o.Contains(s) }) {
				continue
			}
			if !a.sys.routesTo(link, s) {
				return finding("fail", reasonRouteMissing)
			}
			asked = true
		}
		if !asked {
			return finding("fail", reasonRouteMissing)
		}
	}
	// Windows has one routing table. Traffic to these places does not leave in
	// the open, because the guard blocks it, but it does not work either.
	if len(others) > 0 {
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

func checkFamily(p platform.Plan, v6 bool, block, tunnel platform.Finding, answered bool) platform.Finding {
	hasAddr := slices.ContainsFunc(p.Tunnel.Addresses, func(x netip.Prefix) bool { return x.Addr().Is6() == v6 })
	if !hasAddr || !policy.CoversFamily(p.Tunnel.AllowedIPs, v6) {
		if block.Status != "pass" {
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
