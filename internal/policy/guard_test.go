package policy

import (
	"math/rand/v2"
	"net/netip"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

func key(b byte) []byte {
	k := make([]byte, 32)
	k[0] = b
	return k
}

func fullPlan() platform.Plan {
	return platform.Plan{
		Strict: true,
		Tunnel: &platform.Tunnel{
			PrivateKey: key(1), PublicKey: key(2),
			Addresses:  []netip.Prefix{netip.MustParsePrefix("10.9.0.2/32"), netip.MustParsePrefix("fd09::2/128")},
			Endpoint:   netip.MustParseAddrPort("203.0.113.7:51820"),
			AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")},
		},
		DNS: platform.DNS{Manage: true, Servers: []netip.Addr{netip.MustParseAddr("10.9.0.1")}},
	}
}

func a(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestGuardDecisions(t *testing.T) {
	end := now.Add(time.Minute)
	p := fullPlan()
	p.LAN = []platform.LANAllow{
		{Prefix: netip.MustParsePrefix("192.168.1.20/32"), Protocol: "tcp", Port: 631, ExpiresAt: &end},
	}
	p.Bootstrap = []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:853"), Protocol: "tcp"}}
	g := BuildGuard(p, now)

	cases := []struct {
		name   string
		pk     Packet
		at     time.Time
		accept bool
		rule   string
	}{
		{"web through the tunnel", Packet{Link: LinkTunnel, Protocol: "tcp", Remote: a("198.51.100.1"), RemotePort: 443}, now, true, "tunnel"},
		{"web outside", Packet{Protocol: "tcp", Remote: a("198.51.100.1"), RemotePort: 443}, now, false, "default"},
		{"web outside over IPv6", Packet{Protocol: "tcp", Remote: a("2001:db8::1"), RemotePort: 443}, now, false, "default"},
		{"tunnel socket to the exit", Packet{Protocol: "udp", Remote: a("203.0.113.7"), RemotePort: 51820, Transport: true}, now, true, "tunnel-transport"},
		{"tunnel socket with an inner address", Packet{Protocol: "udp", Local: a("fd09::2"), Remote: a("203.0.113.7"), RemotePort: 51820, Transport: true}, now, false, "tunnel-address"},
		{"another program to the exit", Packet{Protocol: "udp", Remote: a("203.0.113.7"), RemotePort: 51820}, now, false, "default"},
		{"tunnel socket to another port", Packet{Protocol: "udp", Remote: a("203.0.113.7"), RemotePort: 443, Transport: true}, now, false, "default"},
		{"ping outside", Packet{Protocol: "icmp", Remote: a("198.51.100.1")}, now, false, "default"},
		{"IPv6 ping outside", Packet{Protocol: "icmpv6", Remote: a("2001:db8::1"), ICMPType: 128, HopLimit: 64}, now, false, "default"},
		{"IPv6 ping with hop limit 255", Packet{Protocol: "icmpv6", Remote: a("2001:db8::1"), ICMPType: 128, HopLimit: 255}, now, false, "default"},
		{"neighbour solicitation", Packet{Protocol: "icmpv6", Remote: a("ff02::1:ff00:1"), ICMPType: 135, HopLimit: 255}, now, true, "neighbor-discovery"},
		{"forged neighbour solicitation", Packet{Protocol: "icmpv6", Remote: a("2001:db8::1"), ICMPType: 135, HopLimit: 64}, now, false, "default"},
		{"multicast report", Packet{Protocol: "icmpv6", Remote: a("ff02::16"), ICMPType: 143, HopLimit: 1}, now, true, "multicast-membership"},
		{"multicast report to a global address", Packet{Protocol: "icmpv6", Remote: a("2001:db8::1"), ICMPType: 143, HopLimit: 1}, now, false, "default"},
		{"DHCP", Packet{Protocol: "udp", Remote: a("255.255.255.255"), LocalPort: 68, RemotePort: 67}, now, true, "dhcpv4"},
		{"DHCP port from a normal port", Packet{Protocol: "udp", Remote: a("198.51.100.1"), LocalPort: 40000, RemotePort: 67}, now, false, "default"},
		{"DHCPv6 to a global address", Packet{Protocol: "udp", Remote: a("2001:db8::1"), LocalPort: 546, RemotePort: 547}, now, false, "default"},
		{"DNS to the router", Packet{Protocol: "udp", Remote: a("192.168.1.1"), RemotePort: 53}, now, false, "stray-dns"},
		{"chosen resolver in the tunnel", Packet{Link: LinkTunnel, Protocol: "udp", Remote: a("10.9.0.1"), RemotePort: 53}, now, true, "tunnel-dns"},
		{"other resolver in the tunnel", Packet{Link: LinkTunnel, Protocol: "udp", Remote: a("8.8.8.8"), RemotePort: 53}, now, false, "stray-dns"},
		{"bootstrap service for the agent", Packet{Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 853, From: AccountAgent}, now, true, "bootstrap"},
		{"bootstrap service for the resolver", Packet{Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 853, From: AccountDNS}, now, true, "bootstrap"},
		{"bootstrap service for another program", Packet{Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 853}, now, false, "stray-dns"},
		{"resolver to a server nobody chose", Packet{Protocol: "tcp", Remote: a("1.1.1.1"), RemotePort: 853, From: AccountDNS}, now, false, "stray-dns"},
		{"resolver outside the tunnel", Packet{Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 443, From: AccountDNS}, now, false, "default"},
		{"other DNS over TLS", Packet{Protocol: "tcp", Remote: a("1.1.1.1"), RemotePort: 853}, now, false, "stray-dns"},
		{"printer while allowed", Packet{Protocol: "tcp", Remote: a("192.168.1.20"), RemotePort: 631}, now, true, "local-network"},
		{"printer after the exception ended", Packet{Protocol: "tcp", Remote: a("192.168.1.20"), RemotePort: 631}, end, false, "default"},
		{"printer on another port", Packet{Protocol: "tcp", Remote: a("192.168.1.20"), RemotePort: 22}, now, false, "default"},
		{"loopback", Packet{Link: LinkLoopback, Protocol: "udp", Remote: a("127.0.0.1"), RemotePort: 53}, now, true, "loopback"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, rule := g.Decide(c.pk, c.at)
			if ok != c.accept || rule != c.rule {
				t.Fatalf("got accept=%v by %q, want %v by %q", ok, rule, c.accept, c.rule)
			}
		})
	}
}

// Whatever a plan contains, an ordinary program never reaches a public address
// outside the tunnel.
func TestNoOrdinaryPacketLeavesOutside(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	protos := []string{"udp", "tcp", "icmp", "icmpv6"}
	ports := []uint16{0, 53, 67, 80, 443, 547, 853, 51820}
	for i := 0; i < 200_000; i++ {
		p := fullPlan()
		if r.IntN(2) == 0 {
			p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("192.168.0.0/16")}, {Prefix: netip.MustParsePrefix("fe80::/10")}}
		}
		g := BuildGuard(p, now)
		pk := Packet{
			From:     Account(r.IntN(3)),
			Protocol: protos[r.IntN(len(protos))], RemotePort: ports[r.IntN(len(ports))],
			LocalPort: uint16(1024 + r.IntN(60000)), ICMPType: uint8(r.IntN(256)), HopLimit: uint8(1 + r.IntN(254)),
		}
		if r.IntN(2) == 0 {
			pk.Remote = netip.AddrFrom4([4]byte{198, 51, 100, byte(r.IntN(256))})
			if r.IntN(4) == 0 {
				pk.Remote = p.Tunnel.Endpoint.Addr()
			}
		} else {
			pk.Remote = netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 15: byte(r.IntN(256))})
		}
		if ok, rule := g.Decide(pk, now); ok {
			t.Fatalf("%+v left outside by %q", pk, rule)
		}
	}
}

func TestGuardWithoutTunnel(t *testing.T) {
	filters := platform.Plan{DNS: platform.DNS{Manage: true, Servers: []netip.Addr{a("127.0.0.1")}},
		Bootstrap: []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:853"), Protocol: "tcp"}}}
	g := BuildGuard(filters, now)
	if ok, _ := g.Decide(Packet{Protocol: "tcp", Remote: a("198.51.100.1"), RemotePort: 443}, now); !ok {
		t.Error("local filters must not block the web")
	}
	if ok, _ := g.Decide(Packet{Protocol: "udp", Remote: a("192.168.1.1"), RemotePort: 53}, now); ok {
		t.Error("local filters must stop plain DNS to the router")
	}
	if ok, _ := g.Decide(Packet{Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 853, From: AccountDNS}, now); !ok {
		t.Error("the chosen provider must stay reachable for the resolver")
	}
	if ok, _ := g.Decide(Packet{Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 853}, now); ok {
		t.Error("another program must not go around the filters through the same provider")
	}

	blocked := BuildGuard(platform.Plan{Strict: true}, now)
	if ok, _ := blocked.Decide(Packet{Protocol: "tcp", Remote: a("198.51.100.1"), RemotePort: 443}, now); ok {
		t.Error("a strict plan without a tunnel must block")
	}
	if !BuildGuard(platform.Plan{}, now).Empty() {
		t.Error("a plan that changes nothing needs no guard")
	}
}

func TestGuardWithLocalResolverInsideTunnel(t *testing.T) {
	p := fullPlan()
	p.DNS.Servers = []netip.Addr{a("127.0.0.1")}
	g := BuildGuard(p, now)
	for _, port := range []uint16{53, 853} {
		if ok, _ := g.Decide(Packet{Link: LinkTunnel, Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: port, From: AccountDNS}, now); !ok {
			t.Errorf("the local resolver cannot reach its provider on port %d through the tunnel", port)
		}
		if ok, _ := g.Decide(Packet{Link: LinkTunnel, Protocol: "tcp", Remote: a("8.8.8.8"), RemotePort: port}, now); ok {
			t.Errorf("a program goes around the local filters on port %d", port)
		}
	}
}

// While a new tunnel is checked, no application gets a packet out: not into the
// tunnel, not past it, and not by asking the local resolver to do it.
func TestHold(t *testing.T) {
	remote := fullPlan()
	local := fullPlan()
	local.DNS.Servers = []netip.Addr{a("127.0.0.1")}
	local.Bootstrap = []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:853"), Protocol: "tcp"}}
	manual := fullPlan()
	manual.Strict = false

	r := rand.New(rand.NewPCG(3, 4))
	for name, p := range map[string]platform.Plan{"exit resolver": remote, "local resolver": local, "manual": manual} {
		p.Hold = true
		g := BuildGuard(p, now)
		for i := 0; i < 50_000; i++ {
			pk := Packet{
				Link: []Link{LinkTunnel, LinkOutside}[r.IntN(2)], Protocol: []string{"udp", "tcp", "icmp", "icmpv6"}[r.IntN(4)],
				Remote:     []netip.Addr{a("198.51.100.1"), a("2001:db8::1"), p.DNS.Servers[0], a("9.9.9.9"), p.Tunnel.Endpoint.Addr()}[r.IntN(5)],
				RemotePort: []uint16{0, 53, 80, 443, 853, 51820}[r.IntN(6)], LocalPort: uint16(1024 + r.IntN(60000)),
				ICMPType: uint8(r.IntN(256)), HopLimit: uint8(1 + r.IntN(254)),
			}
			if ok, rule := g.Decide(pk, now); ok {
				t.Fatalf("%s: an application sent %+v by %q", name, pk, rule)
			}
		}
		server := p.DNS.Servers[0]
		link := LinkTunnel
		if server.IsLoopback() {
			link = LinkLoopback
		}
		ask := Packet{Link: link, Protocol: "udp", Remote: server, RemotePort: 53}
		if ok, _ := g.Decide(ask, now); ok {
			t.Errorf("%s: an application used the resolver, which would carry its question out", name)
		}
		ask.From = AccountAgent
		if ok, _ := g.Decide(ask, now); !ok {
			t.Errorf("%s: the agent cannot check the resolver", name)
		}
		web := Packet{Link: LinkTunnel, Protocol: "tcp", Remote: a("198.51.100.1"), RemotePort: 443, From: AccountAgent}
		if ok, _ := g.Decide(web, now); !ok {
			t.Errorf("%s: the agent cannot check the tunnel", name)
		}
		if ok, _ := g.Decide(Packet{Protocol: "udp", Remote: p.Tunnel.Endpoint.Addr(), RemotePort: 51820, Transport: true}, now); !ok {
			t.Errorf("%s: the tunnel cannot come up", name)
		}

		p.Hold = false
		open := BuildGuard(p, now)
		web.From = AccountOther
		if ok, _ := open.Decide(web, now); !ok {
			t.Errorf("%s: applications stay blocked after the hold", name)
		}
	}

	upstream := Packet{Link: LinkTunnel, Protocol: "tcp", Remote: a("9.9.9.9"), RemotePort: 853, From: AccountDNS}
	local.Hold = true
	if ok, _ := BuildGuard(local, now).Decide(upstream, now); !ok {
		t.Error("the resolver cannot reach its provider while the tunnel is checked")
	}
}

// Filters without a tunnel can be held as well: programs keep the web, but the
// new resolver answers only the agent until it was checked.
// No setting of a profile may let the exit start a connection.
func TestNothingStartsThroughTheTunnel(t *testing.T) {
	soon := now.Add(time.Minute)
	for name, edit := range map[string]func(*platform.Plan){
		"strict":        func(*platform.Plan) {},
		"manual":        func(p *platform.Plan) { p.Strict = false },
		"hold":          func(p *platform.Plan) { p.Hold = true },
		"without names": func(p *platform.Plan) { p.Strict, p.DNS = false, platform.DNS{} },
		"local resolver": func(p *platform.Plan) {
			p.Strict, p.DNS.Servers = false, []netip.Addr{a("127.0.0.1")}
		},
		"with exceptions": func(p *platform.Plan) {
			p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("192.168.1.0/24"), ExpiresAt: &soon}}
			p.Bootstrap = []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:853"), Protocol: "tcp"}}
		},
		"some networks only": func(p *platform.Plan) {
			p.Strict, p.DNS = false, platform.DNS{}
			p.Tunnel.AllowedIPs = []netip.Prefix{netip.MustParsePrefix("10.9.0.0/24")}
		},
		"no tunnel any more": func(p *platform.Plan) {
			p.Strict, p.Tunnel, p.DNS.Servers = false, nil, []netip.Addr{a("127.0.0.1")}
		},
		"blocked": func(p *platform.Plan) { p.Tunnel, p.DNS = nil, platform.DNS{} },
	} {
		p := fullPlan()
		edit(&p)
		g := BuildGuard(p, now)
		for _, c := range []struct {
			what   string
			in     Arrival
			accept bool
		}{
			{"connection to a program here", Arrival{Protocol: "tcp", Local: a("10.9.0.2")}, false},
			{"the same over IPv6", Arrival{Protocol: "tcp", Local: a("fd09::2")}, false},
			{"datagram to a program here", Arrival{Protocol: "udp", Local: a("10.9.0.2")}, false},
			{"connection to a container", Arrival{Protocol: "tcp", Local: a("172.17.0.2")}, false},
			{"connection to the home network", Arrival{Protocol: "tcp", Local: a("192.168.1.20")}, false},
			{"ping", Arrival{Protocol: "icmp", ICMPType: 8, Local: a("10.9.0.2")}, false},
			{"another protocol", Arrival{Protocol: "gre", Local: a("10.9.0.2")}, false},
			{"answer", Arrival{Protocol: "tcp", Local: a("10.9.0.2"), Answer: true}, true},
			{"answer to a container", Arrival{Protocol: "udp", Local: a("172.17.0.2"), Answer: true}, true},
			{"fragmentation needed", Arrival{Protocol: "icmp", ICMPType: 3, Local: a("10.9.0.2"), About: true}, true},
			{"packet too big", Arrival{Protocol: "icmpv6", ICMPType: 2, Local: a("fd09::2"), About: true}, true},
			{"packet too big about nothing", Arrival{Protocol: "icmpv6", ICMPType: 2, Local: a("fd09::2")}, false},
			{"redirect", Arrival{Protocol: "icmp", ICMPType: 5, Local: a("10.9.0.2"), About: true}, false},
			{"IPv6 redirect", Arrival{Protocol: "icmpv6", ICMPType: 137, Local: a("fd09::2"), About: true}, false},
			{"router announcement", Arrival{Protocol: "icmpv6", ICMPType: 134, Local: a("fd09::2")}, false},
		} {
			c.in.Link = LinkTunnel
			if ok, rule := g.DecideArrival(c.in); ok != c.accept {
				t.Errorf("%s: %s: accepted=%v by %q, want %v", name, c.what, ok, rule, c.accept)
			}
		}
		// The local network is the business of the computer's own firewall.
		if ok, _ := g.DecideArrival(Arrival{Protocol: "tcp", Local: a("192.168.1.5")}); !ok {
			t.Errorf("%s: refuses a neighbour", name)
		}
	}
	g := BuildGuard(fullPlan(), now)
	if ok, _ := g.DecideArrival(Arrival{Protocol: "tcp", Local: a("10.9.0.2"), Answer: true}); ok {
		t.Error("a neighbour can reach the tunnel's address")
	}
	if ok, _ := BootGuard().DecideArrival(Arrival{Link: LinkTunnel, Protocol: "tcp"}); ok {
		t.Error("open while the computer starts")
	}
}

func TestHoldWithoutTunnel(t *testing.T) {
	p := platform.Plan{Hold: true, DNS: platform.DNS{Manage: true, Servers: []netip.Addr{a("127.0.0.1")}}}
	g := BuildGuard(p, now)
	ask := Packet{Link: LinkLoopback, Protocol: "udp", Remote: a("127.0.0.1"), RemotePort: 53}
	if ok, _ := g.Decide(ask, now); ok {
		t.Error("an application used an unchecked resolver")
	}
	ask.From = AccountAgent
	if ok, _ := g.Decide(ask, now); !ok {
		t.Error("the agent cannot check the resolver")
	}
}

// Everything can be closed without a promise for the next start of the computer.
// Until then it is the same guard.
func TestHoldEverything(t *testing.T) {
	lan := []platform.LANAllow{{Prefix: netip.MustParsePrefix("192.168.1.0/24")}}
	hold, strict := BuildGuard(platform.Plan{Hold: true, LAN: lan}, now), BuildGuard(platform.Plan{Strict: true, LAN: lan}, now)
	if !hold.Block || !reflect.DeepEqual(hold, strict) {
		t.Errorf("held: %+v\nstrict: %+v", hold, strict)
	}
}

func TestSwitchKeepsBothTransports(t *testing.T) {
	old := netip.MustParseAddrPort("203.0.113.99:443")
	g := BuildGuard(fullPlan(), now, old)
	for _, ep := range []netip.AddrPort{old, fullPlan().Tunnel.Endpoint} {
		if ok, _ := g.Decide(Packet{Protocol: "udp", Remote: ep.Addr(), RemotePort: ep.Port(), Transport: true}, now); !ok {
			t.Errorf("transport to %d blocked during a switch", ep.Port())
		}
	}
}

func TestBootGuardNamesNoServer(t *testing.T) {
	for _, r := range BootGuard().Rules {
		for _, p := range r.Remote {
			if !p.Addr().IsMulticast() && !p.Addr().IsLinkLocalUnicast() {
				t.Errorf("rule %s names %s", r.Name, p)
			}
		}
	}
}

func TestCheckPlan(t *testing.T) {
	cases := []struct {
		name string
		edit func(*platform.Plan)
		code string
	}{
		{"valid", func(*platform.Plan) {}, ""},
		{"empty key", func(p *platform.Plan) { p.Tunnel.PrivateKey = make([]byte, 32) }, "PROFILE_UNSUPPORTED"},
		{"loopback endpoint", func(p *platform.Plan) { p.Tunnel.Endpoint = netip.MustParseAddrPort("127.0.0.1:1") }, "PROFILE_UNSUPPORTED"},
		{"mapped endpoint", func(p *platform.Plan) { p.Tunnel.Endpoint = netip.MustParseAddrPort("[::ffff:1.2.3.4]:1") }, "PROFILE_UNSUPPORTED"},
		{"MTU too small for IPv6", func(p *platform.Plan) { p.Tunnel.MTU = 1000 }, "PROFILE_UNSUPPORTED"},
		{"resolver outside the tunnel", func(p *platform.Plan) {
			p.Tunnel.AllowedIPs = []netip.Prefix{netip.MustParsePrefix("10.8.0.0/24")}
		}, "PROFILE_UNSUPPORTED"},
		{"mixed resolvers", func(p *platform.Plan) { p.DNS.Servers = append(p.DNS.Servers, a("127.0.0.1")) }, "INVALID_REQUEST"},
		{"public LAN", func(p *platform.Plan) {
			p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("198.51.100.0/24")}}
		}, "INVALID_REQUEST"},
		{"LAN wider than private", func(p *platform.Plan) {
			p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("172.0.0.0/8")}}
		}, "INVALID_REQUEST"},
		{"LAN DNS", func(p *platform.Plan) {
			p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("192.168.1.1/32"), Protocol: "udp", Port: 53}}
		}, "INVALID_REQUEST"},
		{"LAN over the tunnel", func(p *platform.Plan) {
			p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("10.9.0.0/24")}}
		}, "CONFLICT"},
		{"plain DNS bootstrap", func(p *platform.Plan) {
			p.Bootstrap = []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:53"), Protocol: "udp"}}
		}, "INVALID_REQUEST"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := fullPlan()
			c.edit(&p)
			err := CheckPlan(p, now)
			got := ""
			if err != nil {
				got = err.Code
			}
			if got != c.code {
				t.Fatalf("got %q, want %q", got, c.code)
			}
		})
	}
}

func TestCheckOverlap(t *testing.T) {
	net1 := func(p, gw string) []LocalNet {
		return []LocalNet{{Prefix: netip.MustParsePrefix(p), Gateway: a(gw)}}
	}
	single := fullPlan()
	subnet := fullPlan()
	subnet.Tunnel.Addresses = []netip.Prefix{netip.MustParsePrefix("10.9.0.2/24")}
	cases := []struct {
		name string
		p    platform.Plan
		nets []LocalNet
		want string
	}{
		{"wide hotel network around a single tunnel address", single, net1("10.0.0.5/8", "10.0.0.1"), ""},
		{"same subnet on both sides", subnet, net1("10.9.0.40/24", "10.9.0.254"), "CONFLICT"},
		{"virtual machine network inside the tunnel subnet", subnet, net1("10.9.0.129/25", "10.9.0.130"), "CONFLICT"},
		{"router with the address of the tunnel resolver", single, net1("10.9.0.40/24", "10.9.0.1"), "CONFLICT"},
		{"this computer already has the tunnel address", single, net1("10.9.0.2/24", "10.9.0.254"), "CONFLICT"},
		{"unrelated network", subnet, net1("192.168.1.5/24", "192.168.1.1"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ""
			if err := CheckOverlap(c.p, c.nets); err != nil {
				got = err.Code
			}
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCoversFamily(t *testing.T) {
	split := []netip.Prefix{netip.MustParsePrefix("0.0.0.0/1"), netip.MustParsePrefix("128.0.0.0/1"), netip.MustParsePrefix("2000::/3")}
	if !CoversFamily(split, false) {
		t.Error("two halves are the whole IPv4 range")
	}
	if CoversFamily(split, true) {
		t.Error("2000::/3 is not all of IPv6")
	}
}

// Containers are neither outside nor inside the tunnel. What goes to them never
// leaves the computer, so no setting closes it, and none of it opens anything
// else.
func TestContainersOfThisComputer(t *testing.T) {
	strict := fullPlan()
	manual, held, blocked, filters, own := strict, strict, strict, strict, strict
	manual.Strict, held.Hold, blocked.Tunnel = false, true, nil
	filters.Tunnel, filters.Strict, filters.DNS.Servers = nil, false, []netip.Addr{a("127.0.0.1")}
	own.DNS.Servers = []netip.Addr{a("127.0.0.1")}
	for name, p := range map[string]platform.Plan{"manual": manual, "strict": strict, "held": held, "no tunnel": blocked, "filters": filters} {
		g := BuildGuard(p, now)
		for _, pk := range []Packet{
			{Protocol: "tcp", Remote: a("172.17.0.2"), RemotePort: 5432},
			{Protocol: "udp", Remote: a("172.17.0.2"), RemotePort: 53},                     // a resolver in a container
			{Protocol: "udp", Remote: a("255.255.255.255"), LocalPort: 67, RemotePort: 68}, // addresses for virtual machines
			{Protocol: "icmpv6", ICMPType: 134, Remote: a("ff02::1")},
		} {
			pk.Link = LinkInside
			if ok, rule := g.Decide(pk, now); !ok {
				t.Errorf("%s: %+v is stopped by %s", name, pk, rule)
			}
			// The same packet on a link that is not known to end here.
			pk.Link = LinkOutside
			if ok, rule := g.Decide(pk, now); ok && name != "filters" {
				t.Errorf("%s: %+v leaves the computer because of %s", name, pk, rule)
			}
		}
	}
	if g := BuildGuard(strict, now); !slices.Equal(g.Names, strict.DNS.Servers) {
		t.Errorf("containers are sent to %v for names", g.Names)
	}
	for name, p := range map[string]platform.Plan{"a resolver that answers this computer only": own, "no tunnel": blocked, "filters": filters} {
		if g := BuildGuard(p, now); len(g.Names) != 0 {
			t.Errorf("%s: containers are sent to %v for names", name, g.Names)
		}
	}
	if boot := BootGuard(); len(boot.Names) != 0 {
		t.Error("the stored guard names a server")
	}
}

// A private range stays closed beside the tunnel when an address or a name server
// of the tunnel is in it. How large the network of that address is does not count.
func TestWhichLocalNetworksTheTunnelUses(t *testing.T) {
	private := []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	for _, c := range []struct{ addresses, servers, hit []string }{
		{[]string{"10.5.0.2/32"}, []string{"1.1.1.1"}, []string{"10.0.0.0/8"}},
		{[]string{"10.5.0.2/0", "fd00:1::2/0"}, nil, []string{"10.0.0.0/8", "fc00::/7"}},
		{[]string{"100.64.0.2/32"}, []string{"192.168.100.1"}, []string{"192.168.0.0/16"}},
		{[]string{"100.64.0.2/32"}, []string{"fd00::53"}, []string{"fc00::/7"}},
		{[]string{"100.64.0.2/32"}, []string{"1.1.1.1"}, nil},
	} {
		p := platform.Plan{Tunnel: &platform.Tunnel{}}
		for _, a := range c.addresses {
			p.Tunnel.Addresses = append(p.Tunnel.Addresses, netip.MustParsePrefix(a))
		}
		for _, s := range c.servers {
			p.DNS.Servers = append(p.DNS.Servers, netip.MustParseAddr(s))
		}
		var hit []string
		for _, r := range private {
			if HitsTunnel(netip.MustParsePrefix(r), p) {
				hit = append(hit, r)
			}
		}
		if !slices.Equal(hit, c.hit) {
			t.Errorf("a tunnel with %v and the name servers %v uses %v, not %v", c.addresses, c.servers, hit, c.hit)
		}
	}
}
