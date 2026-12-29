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
	// The one of the network is listed first, and ours is asked first.
	below := "DNS configuration\n\nresolver #1\n  nameserver[0] : 192.168.1.1\n  order    : 200000\n\nresolver #2\n  nameserver[0] : 10.9.0.1\n  order    : 1\n" + tail
	if !decidesAllNames(parseResolvers(below), want) {
		t.Error("the place in the list decided, not the order")
	}
	if decidesAllNames(parseResolvers(strings.Replace(below, "order    : 1\n", "order    : 200000\n", 1)), want) {
		t.Error("two with the same order, and the first one is not ours")
	}
	if decidesAllNames(parseResolvers("DNS configuration\n"+tail), want) || decidesAllNames(nil, want) {
		t.Error("no resolver at all is no success")
	}
}

// What macOS 26.7.3 showed while the tunnel was in use, without the resolvers for
// one domain after "local".
const realResolvers = `DNS configuration

resolver #1
  nameserver[0] : 10.77.201.1
  nameserver[1] : fd77:0:201::1
  flags    : Supplemental, Request A records
  reach    : 0x00000002 (Reachable)
  order    : 101600

resolver #2
  nameserver[0] : 192.168.64.1
  if_index : 7 (en0)
  flags    : Request A records
  reach    : 0x00020002 (Reachable,Directly Reachable Address)
  order    : 200000

resolver #3
  domain   : local
  options  : mdns
  timeout  : 5
  flags    : Request A records
  reach    : 0x00000000 (Not Reachable)
  order    : 300000

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 192.168.64.1
  if_index : 7 (en0)
  flags    : Scoped, Request A records
  reach    : 0x00020002 (Reachable,Directly Reachable Address)
`

func TestResolversOfARealMac(t *testing.T) {
	ours, router := []netip.Addr{addr("10.77.201.1"), addr("fd77:0:201::1")}, []netip.Addr{addr("192.168.64.1")}
	list := parseResolvers(realResolvers)
	if len(list) != 4 || list[0].order != 101600 || list[1].order != lastOrder || !list[3].scoped {
		t.Fatalf("%+v", list)
	}
	if !decidesAllNames(list, ours) || decidesAllNames(list, router) {
		t.Error("ours has the lower order and is asked first")
	}
	// Somebody else's entry that is asked before ours.
	if decidesAllNames(parseResolvers(strings.Replace(realResolvers, "order    : 200000", "order    : 1", 1)), ours) {
		t.Error("another one is asked first")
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
	if got[0] != netip.MustParsePrefix("10.9.0.1/32") || got[len(got)-1] != netip.MustParsePrefix("10.1.0.0/16") {
		t.Errorf("%v", got)
	}
	in := func(a string) (n int) {
		for _, p := range got[1 : len(got)-1] {
			if p.Contains(addr(a)) {
				n++
			}
		}
		return n
	}
	for _, a := range []string{"0.0.0.0", "::", "::1"} {
		if in(a) != 0 {
			t.Errorf("a socket that is tied to a card would lose its default route: %s is in %v", a, got)
		}
	}
	for _, a := range []string{"1.0.0.0", "1.1.1.1", "2.0.0.1", "9.9.9.9", "100.64.0.1", "127.255.255.255", "128.0.0.0", "203.0.113.9", "255.255.255.254",
		"64:ff9b::808:808", "64:ff9b:1::1", "100::1", "2001:db8::1", "3fff::1", "fd00::1", "ffff::1"} {
		if in(a) != 1 {
			t.Errorf("%d routes of %v hold %s", in(a), got, a)
		}
	}
	for p, want := range map[string]int{"0.0.0.0/0": 8, "0.0.0.0/1": 7, "128.0.0.0/1": 1, "::/0": 9, "::/1": 8, "8000::/1": 1, "2000::/3": 1, "10.0.0.0/8": 1} {
		if n := len(pieces(netip.MustParsePrefix(p))); n != want {
			t.Errorf("%s in %d pieces, not %d", p, n, want)
		}
	}
	table := "Internet:\nDestination Gateway Flags Netif Expire\ndefault 192.168.1.1 UGScg en0\n0/1 utun4300 USc utun4300\n127 127.0.0.1 UCS lo0\n" +
		"192.168.1 link#15 UCS en0\n198.51.100/25 192.168.1.1 UGSc en0\n198.51.100.200 192.168.1.1 UGHS en0\n8.8.8.8 192.168.1.1 UGHWIi en0\n203.0.113.7 192.168.1.1 UGHS en0\n\nInternet6:\n2001:db8::/32 fe80::1%en0 UGc en0\nfe80::%lo0/64 fe80::1%lo0 UcI lo0\n"
	want := []netip.Prefix{netip.MustParsePrefix("198.51.100.0/25"), netip.MustParsePrefix("198.51.100.200/32"), netip.MustParsePrefix("2001:db8::/32")}
	if got := bypassRoutes(table, addr("203.0.113.7")); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	// As macOS 26 writes them.
	const written = "1 utun4300 USc utun4300\n2/7 utun4300 USc utun4300\n16/4 utun4300 USc utun4300\n128.0/1 utun4300 USc utun4300\n10.77.201.1/32 utun4300 USc utun4300\n" +
		"100::/8 utun4300 USc utun4300\n64:ff9b::/32 utun4300 USc utun4300\n8000::/1 utun4300 USc utun4300\n192.168.1 link#15 UCS en0\n"
	want = nil
	for _, p := range []string{"1.0.0.0/8", "2.0.0.0/7", "16.0.0.0/4", "128.0.0.0/1", "10.77.201.1/32", "100::/8", "64:ff9b::/32", "8000::/1"} {
		want = append(want, netip.MustParsePrefix(p))
	}
	if got := ownRoutes(written); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	for line, want := range map[string]bool{"0/1 utun3 UScg utun3": true, "128.0/1 10.8.0.1 UGSc utun3": true, "0/1 utun4300 USc utun4300": false,
		"default 192.168.1.1 UGScg en0": false, "10.8/16 utun3 USc utun3": false, "8000::/1 utun3 USc utun3": false} {
		if halfTaken(line+"\n", tunnelRoutes(testPlan())[:9]) != want {
			t.Errorf("%s: another VPN %v", line, !want)
		}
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
