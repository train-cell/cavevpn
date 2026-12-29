package combined

import (
	"slices"
	"testing"

	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

func TestEveryPromiseCounts(t *testing.T) {
	p := netstate.Profile{ID: "all", Mode: netstate.ModeExit, ExitID: "x", Combined: true, Filters: netstate.Categories}
	ok, bad := nethelper.Finding{Status: "pass"}, nethelper.Finding{Status: "fail"}
	good := nethelper.Health{Resolver: ok, Filters: ok, Upstream: ok, Tunnel: ok, Route: ok, IPv4: ok, IPv6: nethelper.Finding{Status: "unsupported"}, Address: nethelper.Finding{Status: "unknown", Code: "VERIFIER_UNREACHABLE"}}
	if v := Evaluate(p, good); !v.Complete {
		t.Fatalf("%+v", v)
	}
	for name, change := range map[string]func(*nethelper.Health, *netstate.Profile){
		"tunnel":   func(h *nethelper.Health, _ *netstate.Profile) { h.Tunnel = bad },
		"route":    func(h *nethelper.Health, _ *netstate.Profile) { h.Route = bad },
		"resolver": func(h *nethelper.Health, _ *netstate.Profile) { h.Resolver = nethelper.Finding{} },
		"filters":  func(h *nethelper.Health, p *netstate.Profile) { p.Filters = []string{"ads"} },
		"ipv4":     func(h *nethelper.Health, _ *netstate.Profile) { h.IPv4 = bad },
		"address": func(h *nethelper.Health, _ *netstate.Profile) {
			h.Address = nethelper.Finding{Status: "fail", Code: "EXIT_MISMATCH"}
		},
	} {
		h, q := good, p
		change(&h, &q)
		if v := Evaluate(q, h); v.Complete || !slices.Equal(v.Missing, []string{name}) {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

func TestHomeProfileDoesNotPromiseAnExit(t *testing.T) {
	ok := nethelper.Finding{Status: "pass"}
	v := Evaluate(netstate.Profile{ID: "home", Mode: netstate.ModeHome}, nethelper.Health{Resolver: ok, Route: ok, IPv4: ok, IPv6: nethelper.Finding{Status: "unsupported"}})
	if !v.Complete || slices.ContainsFunc(v.Checks, func(c Check) bool { return c.Name == "tunnel" || c.Name == "address" }) {
		t.Fatalf("%+v", v)
	}
}

func TestSilentProviderBreaksNoPromise(t *testing.T) {
	p := netstate.Profile{ID: "all", Mode: netstate.ModeExit, ExitID: "x", Combined: true, Filters: netstate.Categories}
	ok := nethelper.Finding{Status: "pass"}
	h := nethelper.Health{Resolver: ok, Filters: ok, Upstream: ok, Tunnel: ok, Route: ok, IPv4: ok, IPv6: ok}
	if v := Evaluate(p, h); !v.Complete || v.Silent() {
		t.Fatalf("%+v", v)
	}
	h.Upstream = nethelper.Finding{Status: "fail", Code: "DNS_UNAVAILABLE"}
	if v := Evaluate(p, h); !v.Complete || !v.Silent() {
		t.Fatalf("%+v", v)
	}
}
