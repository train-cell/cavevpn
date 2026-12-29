package linux

import (
	"net/netip"
	"testing"

	"github.com/train-cell/cavevpn/internal/platform"
)

// While the exit changes, the guard keeps the way to the old one. What is on the
// link does not say whose it is, so only an exit that the guard was open for counts.
func TestGuardOpensForNoForeignExit(t *testing.T) {
	first, second := netip.MustParseAddrPort("203.0.113.7:51820"), netip.MustParseAddrPort("203.0.113.8:51820")
	foreign := netip.MustParseAddrPort("203.0.113.99:51820")
	a := New(Options{})
	expect := func(when string, open ...netip.AddrPort) {
		t.Helper()
		for _, e := range []netip.AddrPort{first, second, foreign, {}} {
			want := false
			for _, o := range open {
				want = want || o == e
			}
			if a.lets(e) != want {
				t.Errorf("%s: %v %v", when, e, !want)
			}
		}
	}
	guard := func(to netip.AddrPort, old ...netip.AddrPort) {
		a.rememberGuard(&platform.Plan{Tunnel: &platform.Tunnel{Endpoint: to}}, guardOptions{Endpoints: append([]netip.AddrPort{to}, old...)}, liveGuard{})
	}
	expect("after a start")
	guard(first)
	expect("connected", first)
	guard(second, first)
	expect("while it changes", first, second)
	guard(second)
	expect("changed", second)
	a.rememberGuard(nil, guardOptions{}, liveGuard{})
	expect("off")
}
