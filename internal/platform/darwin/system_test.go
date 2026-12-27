package darwin

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDNSEntry(t *testing.T) {
	servers := []netip.Addr{addr("10.9.0.1"), addr("fd09::1")}
	s := dnsScript(servers, testPlan().Tunnel.Addresses)
	for _, want := range []string{"d.add ServerAddresses * 10.9.0.1 fd09::1\n", "d.add SupplementalMatchDomains * \"\"\n",
		"set State:/Network/Service/" + serviceID + "/DNS\n", "d.add OverridePrimary # 1\n", "d.add InterfaceName utun4300\n"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	// Without a tunnel the entry must not claim to be the primary network.
	if s := dnsScript([]netip.Addr{addr("127.0.0.1")}, nil); strings.Contains(s, "OverridePrimary") {
		t.Errorf("local filters would take over the network:\n%s", s)
	}
	for l := range strings.SplitSeq(dnsRemoveScript(), "\n") {
		if strings.HasPrefix(l, "remove ") && !strings.Contains(l, serviceID) {
			t.Errorf("this would remove somebody else's entry: %s", l)
		}
	}

	shown := "<dictionary> {\n  ServerAddresses : <array> {\n    0 : 10.9.0.1\n    1 : fd09::1\n  }\n  ServiceName : Cave VPN\n" +
		"  SupplementalMatchDomains : <array> {\n    0 :\n  }\n}\n"
	if got, ok := parseEntry(shown); !ok || !slices.Equal(got, servers) {
		t.Errorf("%v %v", got, ok)
	}
	if _, ok := parseEntry("  No such key\n"); ok {
		t.Error("a missing entry was found")
	}
}

func TestResolvers(t *testing.T) {
	const tail = "\nresolver #2\n  domain   : local\n  options  : mdns\n\nDNS configuration (for scoped queries)\n\n" +
		"resolver #1\n  nameserver[0] : 192.168.1.1\n  if_index : 15 (en0)\n  flags    : Scoped, Request A records\n"
	ours := "DNS configuration\n\nresolver #1\n  nameserver[0] : 10.9.0.1\n  nameserver[1] : fd09::1\n  order    : 100000\n" + tail
	want := []netip.Addr{addr("10.9.0.1"), addr("fd09::1")}
	if !decidesAllNames(parseResolvers(ours), want) {
		t.Error("ours is first, and the scoped one of the card does not matter")
	}
	router := strings.Replace(ours, "nameserver[0] : 10.9.0.1", "nameserver[0] : 192.168.1.1", 1)
	if decidesAllNames(parseResolvers(router), want) {
		t.Error("the router still gets questions")
	}
	if decidesAllNames(parseResolvers("DNS configuration\n"+tail), want) || decidesAllNames(nil, want) {
		t.Error("no resolver at all is no success")
	}
}

func TestRoutesAndLinks(t *testing.T) {
	r := parseRoute("   route to: 203.0.113.7\ndestination: default\n       mask: default\n    gateway: 192.168.1.1\n  interface: en0\n      flags: <UP,GATEWAY>\n")
	if r.link != "en0" || r.gateway != addr("192.168.1.1") {
		t.Errorf("%+v", r)
	}
	plan := testPlan()
	plan.Tunnel.AllowedIPs = append(plan.Tunnel.AllowedIPs, netip.MustParsePrefix("10.1.2.3/16"))
	got := tunnelRoutes(plan)
	if len(got) != 6 || got[0] != netip.MustParsePrefix("10.9.0.1/32") || got[5] != netip.MustParsePrefix("10.1.0.0/16") {
		t.Errorf("%v", got)
	}
	for _, p := range got {
		if p.Bits() == 0 {
			t.Error("the default route of the network would be replaced")
		}
	}
	table := "Internet:\nDestination Gateway Flags Netif Expire\ndefault 192.168.1.1 UGScg en0\n0/1 utun4300 USc utun4300\n127 127.0.0.1 UCS lo0\n" +
		"192.168.1 link#15 UCS en0\n198.51.100/25 192.168.1.1 UGSc en0\n198.51.100.200 192.168.1.1 UGHS en0\n8.8.8.8 192.168.1.1 UGHWIi en0\n203.0.113.7 192.168.1.1 UGHS en0\n\nInternet6:\n2001:db8::/32 fe80::1%en0 UGc en0\nfe80::%lo0/64 fe80::1%lo0 UcI lo0\n"
	want := []netip.Prefix{netip.MustParsePrefix("198.51.100.0/25"), netip.MustParsePrefix("198.51.100.200/32"), netip.MustParsePrefix("2001:db8::/32")}
	if got := bypassRoutes(table, addr("203.0.113.7")); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	if parseNeighbor("? (192.168.1.1) at 4:d4:c4:0:1f:2 on en0 ifscope [ethernet]") != "04d4c4001f02" {
		t.Error("macOS leaves out leading zeros")
	}
	if parseNeighbor("? (192.168.1.1) at (incomplete) on en0") != "" {
		t.Error("an unknown neighbour has no address")
	}
	if linkKind("en0: flags\n\ttype: Wi-Fi\n") != "wifi" || linkKind("\ttype: Ethernet\n") != "wired" || linkKind("") != "other" {
		t.Error("link kind")
	}
	if b := onBattery("Now drawing from 'Battery Power'\n -InternalBattery-0 80%"); b == nil || !*b {
		t.Error("battery")
	}
	if onBattery("Now drawing from 'AC Power'\n") != nil {
		t.Error("a Mac without a battery")
	}
	for text, want := range map[string]string{"  Security : WPA2_PSK\n": "true", "  Security : NONE\n": "false", "  SSID : x\n": "?"} {
		got := "?"
		if s := wifiSecured(text); s != nil {
			got = strconv.FormatBool(*s)
		}
		if got != want {
			t.Errorf("%q: %s", text, got)
		}
	}
	for _, a := range addressArgs(testPlan().Tunnel.Addresses, 1420) {
		if a[0] != tunnelLink {
			t.Errorf("this changes another link: %v", a)
		}
	}
}
