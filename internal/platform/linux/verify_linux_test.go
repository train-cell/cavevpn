package linux

import (
	"net/netip"
	"testing"
)

// Where names go and whether somebody answers are two questions. A silent
// server must not turn the first into "nobody knows" or into a wrong answer,
// and an answer must not hide that this computer asks somebody else.
func TestCheckDNS(t *testing.T) {
	one, two := netip.MustParseAddr("10.7.0.1"), netip.MustParseAddr("fd00:7::1")
	for name, c := range map[string]struct {
		managed string
		answers map[netip.Addr]bool
		want    string
	}{
		"right place, both answer":     {"pass", map[netip.Addr]bool{one: true, two: true}, "pass "},
		"right place, one answers":     {"pass", map[netip.Addr]bool{one: false, two: true}, "pass "},
		"right place, nobody answers":  {"pass", map[netip.Addr]bool{one: false, two: false}, "fail DNS_UNAVAILABLE"},
		"wrong place, somebody does":   {"fail", map[netip.Addr]bool{one: true}, "fail DNS_NOT_MANAGED"},
		"wrong place, nobody answers":  {"fail", map[netip.Addr]bool{one: false}, "fail DNS_NOT_MANAGED"},
		"nobody knows, somebody does":  {"unknown", map[netip.Addr]bool{one: true}, "unknown DNS_NOT_MANAGED"},
		"nobody knows, nobody answers": {"unknown", nil, "unknown DNS_NOT_MANAGED"},
	} {
		managed := finding(c.managed, "")
		if c.managed != "pass" {
			managed.ReasonCode = ReasonDNSNotManaged
		}
		if f := checkDNS(managed, c.answers); f.Status+" "+f.ReasonCode != c.want {
			t.Errorf("%s: %s %s", name, f.Status, f.ReasonCode)
		}
	}
}
