package windows

import (
	"math/rand/v2"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

const tunnelLUID = 0x35000000000000

var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func testPlan() platform.Plan {
	key := make([]byte, 32)
	key[0] = 1
	end := now.Add(time.Minute)
	return platform.Plan{
		Tunnel: &platform.Tunnel{PrivateKey: key, PublicKey: key, Endpoint: netip.MustParseAddrPort("203.0.113.7:51820"),
			Addresses:  []netip.Prefix{netip.MustParsePrefix("10.9.0.2/32"), netip.MustParsePrefix("fd09::2/128")},
			AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}},
		DNS: platform.DNS{Manage: true, Servers: []netip.Addr{addr("10.9.0.1")}},
		LAN: []platform.LANAllow{{Prefix: netip.MustParsePrefix("192.168.1.20/32"), Protocol: "tcp", Port: 631, ExpiresAt: &end},
			{Prefix: netip.MustParsePrefix("192.168.1.0/24"), Protocol: "udp", Port: 443}},
		Bootstrap: []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:853"), Protocol: "tcp"}},
	}
}

// decide does what the filtering platform does inside one sublayer: the
// matching filter with the highest weight decides, and without one the packet
// passes.
func decide(fs []filter, l layer, pk policy.Packet) bool {
	var best *filter
	link := map[policy.Link]uint64{policy.LinkOutside: 7, policy.LinkTunnel: tunnelLUID, policy.LinkLoopback: 1}[pk.Link]
	for i := range fs {
		f := &fs[i]
		who := map[identity]bool{anyone: true, agent: pk.From == policy.AccountAgent, resolver: pk.From == policy.AccountDNS}[f.who]
		if f.layer != l || f.loopback && pk.Link != policy.LinkLoopback || f.onLink != 0 && f.onLink != link ||
			f.notOnLink != 0 && f.notOnLink == link || f.arrivedOn != 0 && f.arrivedOn != link || !who || f.remote.IsValid() && !f.remote.Contains(pk.Remote) ||
			f.local.IsValid() && f.local != pk.Local || f.protocol != 0 && f.protocol != protocols[pk.Protocol] ||
			f.localPort != 0 && f.localPort != pk.LocalPort || f.remotePort != 0 && f.remotePort != pk.RemotePort ||
			f.icmpType >= 0 && f.icmpType != int(pk.ICMPType) {
			continue
		}
		if best == nil || f.weight > best.weight {
			best = f
		}
	}
	return best == nil || best.permit
}

func TestFiltersDecideLikeThePolicy(t *testing.T) {
	local := []netip.Addr{addr("127.0.0.1")}
	plans := map[string]func(*platform.Plan){
		"tunnel":                   func(*platform.Plan) {},
		"hold":                     func(p *platform.Plan) { p.Hold = true },
		"hold with local resolver": func(p *platform.Plan) { p.Hold, p.DNS.Servers = true, local },
		"filters only":             func(p *platform.Plan) { p.Tunnel, p.DNS.Servers = nil, local },
		"strict without tunnel":    func(p *platform.Plan) { p.Tunnel, p.Strict, p.DNS.Servers = nil, true, local },
	}
	r := rand.New(rand.NewPCG(7, 8))
	remotes := []string{"198.51.100.1", "2001:db8::1", "203.0.113.7", "9.9.9.9", "10.9.0.1", "192.168.1.20", "192.168.1.1",
		"127.0.0.1", "ff02::1:ff00:1", "ff02::16", "ff02::1:2", "fe80::1", "255.255.255.255", "::1"}
	for name, edit := range plans {
		p := testPlan()
		edit(&p)
		g := policy.BuildGuard(p, now)
		fs := renderFilters(g, tunnelLUID, runWeight, now)
		// What stays for the next start must never decide while we run.
		fs = append(fs, renderFilters(policy.BootGuard(), 0, bootWeight, now)...)
		passed := 0
		for range 60_000 {
			pk := policy.Packet{
				Link: policy.Link(r.IntN(3)), From: policy.Account(r.IntN(3)), Protocol: []string{"udp", "tcp", "icmpv6"}[r.IntN(3)],
				Remote: addr(remotes[r.IntN(len(remotes))]), HopLimit: 64,
			}
			if pk.Protocol == "icmpv6" {
				if pk.Remote.Is4() {
					continue
				}
				pk.ICMPType = []uint8{128, 131, 133, 135, 136, 137, 143}[r.IntN(7)]
				if pk.Remote.IsLinkLocalUnicast() || pk.Remote.IsMulticast() {
					pk.HopLimit = 255
					if pk.ICMPType == 131 || pk.ICMPType == 143 {
						pk.HopLimit = 1
					}
				}
			} else {
				pk.RemotePort = []uint16{0, 53, 67, 443, 547, 631, 853, 51820}[r.IntN(8)]
				pk.LocalPort = []uint16{68, 546, 40000}[r.IntN(3)]
			}
			if r.IntN(5) == 0 {
				pk.Local = addr("10.9.0.2")
				if pk.Remote.Is6() {
					pk.Local = addr("fd09::2")
				}
			}
			pk.Transport = pk.From == policy.AccountAgent
			l := connectV4
			if pk.Remote.Is6() {
				l = connectV6
			}
			want, why := g.Decide(pk, now)
			if name == "filters only" && !g.Block && why == "default" {
				want = decide(renderFilters(policy.BootGuard(), 0, bootWeight, now), l, pk) // nothing of ours decides
			}
			if got := decide(fs, l, pk); got != want {
				t.Fatalf("%s: %+v: filters say %v, policy says %v by %q", name, pk, got, want, why)
			}
			if want {
				passed++
			}
		}
		if passed == 0 {
			t.Errorf("%s: no packet passed, so the comparison proves little", name)
		}
	}
}

// For single packets the sender is unknown. They pass exactly when the policy lets
// at least one sender do this, and what it lets nobody do is stopped whatever
// connection it belongs to.
func TestSinglePacketsFollowThePolicy(t *testing.T) {
	local := []netip.Addr{addr("127.0.0.1")}
	r := rand.New(rand.NewPCG(11, 12))
	remotes := []string{"198.51.100.1", "2001:db8::1", "203.0.113.7", "9.9.9.9", "10.9.0.1", "192.168.1.20", "192.168.1.1",
		"127.0.0.1", "ff02::1:ff00:1", "ff02::16", "ff02::1:2", "fe80::1", "255.255.255.255", "::1"}
	for name, edit := range map[string]func(*platform.Plan){
		"tunnel":                   func(*platform.Plan) {},
		"hold":                     func(p *platform.Plan) { p.Hold = true },
		"hold with local resolver": func(p *platform.Plan) { p.Hold, p.DNS.Servers = true, local },
		"filters only":             func(p *platform.Plan) { p.Tunnel, p.DNS.Servers = nil, local },
		"strict without tunnel":    func(p *platform.Plan) { p.Tunnel, p.Strict, p.DNS.Servers = nil, true, local },
	} {
		p := testPlan()
		edit(&p)
		g := policy.BuildGuard(p, now)
		fs := renderPackets(g, tunnelLUID, runWeight, now)
		passed, stopped := 0, 0
		for range 40_000 {
			pk := policy.Packet{Link: policy.Link(r.IntN(3)), Protocol: []string{"udp", "tcp", "icmpv6"}[r.IntN(3)], Remote: addr(remotes[r.IntN(len(remotes))])}
			if pk.Protocol == "icmpv6" {
				if pk.Remote.Is4() {
					continue
				}
				pk.ICMPType = []uint8{128, 131, 133, 135, 136, 137, 143}[r.IntN(7)]
			} else {
				pk.RemotePort = []uint16{0, 53, 67, 443, 547, 631, 853, 51820}[r.IntN(8)]
				pk.LocalPort = []uint16{68, 546, 40000}[r.IntN(3)]
			}
			l := packetV4
			if pk.Remote.Is6() {
				l = packetV6
			}
			if r.IntN(5) == 0 {
				pk.Local = map[layer]netip.Addr{packetV4: addr("10.9.0.2"), packetV6: addr("fd09::2")}[l]
			}
			want := false
			for _, pk.From = range []policy.Account{policy.AccountOther, policy.AccountAgent, policy.AccountDNS} {
				for _, pk.HopLimit = range []uint8{1, 64, 255} {
					pk.Transport = pk.From == policy.AccountAgent
					ok, _ := g.Decide(pk, now)
					want = want || ok
				}
			}
			if got := decide(fs, l, pk); got != want {
				t.Fatalf("%s: %+v: the filters say %v, the policy says %v", name, pk, got, want)
			}
			if want {
				passed++
			} else {
				stopped++
			}
		}
		if passed < 1000 || stopped < 1000 {
			t.Errorf("%s: %d packets passed and %d were stopped, so the comparison proves little", name, passed, stopped)
		}
	}
}

func TestAnswersAndVirtualMachines(t *testing.T) {
	g := policy.BuildGuard(testPlan(), now)
	fs := renderFilters(g, tunnelLUID, runWeight, now)
	neighbour := policy.Packet{Link: policy.LinkOutside, Protocol: "tcp", Remote: addr("192.168.1.50"), RemotePort: 50000, LocalPort: 445}
	if decide(fs, acceptV4, neighbour) {
		t.Error("the answer to this connection would leave outside the tunnel")
	}
	router := policy.Packet{Link: policy.LinkOutside, Protocol: "icmpv6", ICMPType: 134, Remote: addr("fe80::1")}
	if !decide(fs, acceptV6, router) {
		t.Error("without the router's announcement IPv6 stops working")
	}
	vm := policy.Packet{Link: policy.LinkOutside, Protocol: "tcp", Remote: addr("198.51.100.1"), RemotePort: 443}
	if decide(fs, forwardV4, vm) {
		t.Error("a virtual machine can go around the tunnel")
	}
	vm.Link = policy.LinkTunnel
	if !decide(fs, forwardV4, vm) {
		t.Error("a virtual machine cannot use the tunnel")
	}
	p := testPlan()
	p.Hold = true
	if decide(renderFilters(policy.BuildGuard(p, now), tunnelLUID, runWeight, now), forwardV4, vm) {
		t.Error("a virtual machine can use a tunnel that is still being checked")
	}
}

// Whatever arrives through the tunnel and starts a connection is refused, in
// every kind of plan and whoever listens.
func TestNothingStartsThroughTheTunnel(t *testing.T) {
	local := []netip.Addr{addr("127.0.0.1")}
	r := rand.New(rand.NewPCG(9, 10))
	for name, edit := range map[string]func(*platform.Plan){
		"manual":                 func(*platform.Plan) {},
		"strict":                 func(p *platform.Plan) { p.Strict = true },
		"without names":          func(p *platform.Plan) { p.DNS = platform.DNS{} },
		"local resolver":         func(p *platform.Plan) { p.DNS.Servers = local },
		"hold":                   func(p *platform.Plan) { p.Hold = true },
		"filters, old link left": func(p *platform.Plan) { p.Tunnel, p.DNS.Servers = nil, local },
	} {
		p := testPlan()
		edit(&p)
		g := policy.BuildGuard(p, now)
		fs := renderFilters(g, tunnelLUID, runWeight, now)
		for range 20_000 {
			pk := policy.Packet{Link: policy.LinkTunnel, From: policy.Account(r.IntN(3)), Protocol: []string{"udp", "tcp", "icmpv6"}[r.IntN(3)],
				Remote:     addr([]string{"10.9.0.1", "198.51.100.1", "192.168.1.20", "127.0.0.1", "2001:db8::1", "fe80::1"}[r.IntN(6)]),
				RemotePort: []uint16{53, 443, 631, 40000}[r.IntN(4)], LocalPort: []uint16{68, 445, 8000}[r.IntN(3)], ICMPType: uint8(r.IntN(256))}
			l := acceptV4
			if pk.Remote.Is6() {
				l = acceptV6
			}
			if want, _ := g.DecideArrival(policy.Arrival{Link: pk.Link, Protocol: pk.Protocol}); want || decide(fs, l, pk) {
				t.Fatalf("%s: the exit can start this: %+v", name, pk)
			}
		}
		home := policy.Packet{Link: policy.LinkLoopback, Protocol: "tcp", Remote: addr("127.0.0.1"), RemotePort: 40000, LocalPort: 8000}
		if !decide(fs, acceptV4, home) {
			t.Errorf("%s: the computer cannot reach itself", name)
		}
	}
}

func TestBeforeTheTunnelExists(t *testing.T) {
	for _, f := range renderFilters(policy.BuildGuard(testPlan(), now), 0, runWeight, now) {
		if f.permit && !f.loopback && f.who == anyone && !f.remote.IsValid() && f.localPort == 0 && f.icmpType < 0 {
			t.Errorf("this opens everything while there is no tunnel: %+v", f)
		}
		if strings.HasPrefix(f.name, "tunnel") && f.name != "tunnel-transport" && f.permit {
			t.Errorf("a rule about a link that does not exist: %+v", f)
		}
	}
}
