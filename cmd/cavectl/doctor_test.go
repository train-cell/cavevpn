//go:build linux

package main

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

func TestNetworksThatMeetTheTunnel(t *testing.T) {
	h := netstate.Host{Tunnel4: netip.MustParsePrefix("10.69.193.0/24"), Tunnel6: netip.MustParsePrefix("fd7b:360e:7d5d:33ac::/64")}
	for route, want := range map[string]bool{
		"10.69.193.0/24": false, "10.69.193.32/32": false, "10.69.192.0/24": false, "192.168.1.0/24": false, "fd7b:360e:7d5d:33ac::/64": false, "fe80::/64": false,
		"10.69.0.0/16": true, "10.69.193.0/25": true, "10.69.193.128/25": true, "fd7b:360e:7d5d::/48": true,
	} {
		if x, got := meets(h, []netip.Prefix{netip.MustParsePrefix(route)}); got != want || got && x.String() != route {
			t.Errorf("%s: %v", route, got)
		}
	}
	if x, bad := meets(netstate.Host{}, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); bad {
		t.Errorf("without a tunnel %s is a problem", x)
	}
}

func TestConfined(t *testing.T) {
	for profiles, want := range map[string][2]string{
		"":                                {"", ""},
		"unbound (enforce)\nother (kill)": {"", "enforce"},
		"unbound (enforce)\ncavevpn-resolver (enforce)\n":                {"enforce", "enforce"},
		"cavevpn-resolver (complain)\n/usr/sbin/unbound (complain)\n":    {"complain", "complain"},
		"cavevpn-resolver-old (enforce)\nunbound//null-x (enforce)\nx\n": {"", ""},
	} {
		if ours, theirs := confined(profiles); ours != want[0] || theirs != want[1] {
			t.Errorf("%q: %q and %q, want %q", profiles, ours, theirs, want)
		}
	}
}

func TestDamagedFilesAreNamed(t *testing.T) {
	for _, greek := range []bool{false, true} {
		r := &report{c: &cli{greek: greek}}
		r.c.checkSetAside(r, nethelper.Status{})
		if len(r.list) != 0 {
			t.Fatalf("a whole machine has %+v", r.list)
		}
		r.c.checkSetAside(r, nethelper.Status{SetAside: []string{"wrong-addresses.damaged-20261229-120000"}})
		if len(r.list) != 1 || r.list[0].Status != "warning" || !strings.Contains(r.list[0].Text, "/var/lib/cavevpn-net/wrong-addresses.damaged-20261229-120000") || strings.Contains(r.list[0].Text+r.list[0].Fix, "%") {
			t.Errorf("%+v", r.list)
		}
	}
}
