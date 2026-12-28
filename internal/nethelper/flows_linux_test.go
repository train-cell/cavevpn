package nethelper

import (
	"net"
	"net/netip"
	"testing"

	"github.com/vishvananda/netlink"
)

func TestWhichConnectionsEnd(t *testing.T) {
	phone, gate := netip.MustParseAddr("10.80.1.32"), netip.MustParseAddr("10.80.1.1")
	flow := func(from, to string, proto uint8, port uint16) *netlink.ConntrackFlow {
		a, b := net.ParseIP(from), net.ParseIP(to)
		return &netlink.ConntrackFlow{Forward: netlink.IPTuple{SrcIP: a, DstIP: b, Protocol: proto, DstPort: port}, Reverse: netlink.IPTuple{SrcIP: b, DstIP: a, Protocol: proto, SrcPort: port}}
	}
	change := flows{of: map[netip.Addr]bool{phone: true}, keep: []netip.Addr{gate}}
	revoke := flows{of: change.of}
	for _, c := range []struct {
		name             string
		flow             *netlink.ConntrackFlow
		onChange, onLast bool
	}{
		{"a website", flow("10.80.1.32", "198.51.100.10", 6, 443), true, true},
		{"a website on the port of self service", flow("10.80.1.32", "198.51.100.10", 6, 7880), true, true},
		{"names", flow("10.80.1.32", "10.80.1.1", 17, 53), true, true},
		{"self service", flow("10.80.1.32", "10.80.1.1", 6, 7880), false, true},
		{"self service for the desktop app", flow("10.80.1.32", "10.80.1.1", 17, 7880), false, true},
		{"another device", flow("10.80.1.33", "198.51.100.10", 6, 443), false, false},
	} {
		if got := change.MatchConntrackFlow(c.flow); got != c.onChange {
			t.Errorf("%s: a change of path ends it: %v", c.name, got)
		}
		if got := revoke.MatchConntrackFlow(c.flow); got != c.onLast {
			t.Errorf("%s: a revocation ends it: %v", c.name, got)
		}
	}
}
