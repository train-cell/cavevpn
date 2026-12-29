package darwin

import (
	"math/rand/v2"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

var now = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

const dnsUID, personUID = 444, 501

var accounts = map[policy.Account]uint32{policy.AccountAgent: 0, policy.AccountDNS: dnsUID}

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

// evaluate reads PF rules the way pf.conf(5) describes them: the first quick
// match decides, "user" counts only for TCP and UDP, and a passing rule without
// "no state" opens the way for later packets. That is reported as an error,
// except inside the tunnel and for that link alone. first says that the packet
// starts a TCP connection.
func evaluate(t *testing.T, rules string, in bool, pk policy.Packet, first bool) (pass, state bool) {
	t.Helper()
	uid := map[policy.Account]int{policy.AccountOther: personUID, policy.AccountAgent: 0, policy.AccountDNS: dnsUID}[pk.From]
	link := map[policy.Link]string{policy.LinkOutside: "en0", policy.LinkTunnel: tunnelLink, policy.LinkLoopback: "lo0"}[pk.Link]
	proto := strings.Replace(pk.Protocol, "icmpv6", "icmp6", 1)
rule:
	for i, l := range strings.Split(strings.TrimSpace(rules), "\n") {
		if l == joinFragments && i == 0 {
			continue
		}
		f := strings.Fields(l)
		pass := f[0] == "pass"
		state := strings.Contains(l, " keep state (if-bound")
		if pass && !strings.Contains(l, " no state ") && !(state && strings.Contains(l, " out quick on "+tunnelLink+" ")) {
			t.Fatalf("this rule creates a state: %s", l)
		}
		if state && strings.Contains(l, " proto tcp ") {
			t.Fatalf("a new set of rules would stall open connections: %s", l)
		}
		if !slices.Contains(f, "quick") {
			t.Fatalf("this rule is not final: %s", l)
		}
		if (slices.Contains(f, "port") || slices.Contains(f, "user")) && !slices.Contains(f, "udp") && !slices.Contains(f, "tcp") {
			t.Fatalf("PF refuses or ignores this without a protocol: %s", l)
		}
		target := "from"
		for i := 0; i < len(f); i++ {
			switch f[i] {
			case "in", "out":
				if (f[i] == "in") != in {
					continue rule
				}
			case "flags":
				if i++; f[i] != "S/SA" || proto == "tcp" && !first {
					continue rule
				}
			case "inet", "inet6":
				if (f[i] == "inet") != pk.Remote.Is4() {
					continue rule
				}
			case "on":
				not := f[i+1] == "!"
				if not {
					i++
				}
				if i++; (f[i] == link) == not {
					continue rule
				}
			case "proto":
				if i++; f[i] != proto {
					continue rule
				}
			case "from", "to":
				target = f[i]
				if i++; f[i] == "any" {
					break
				}
				a := pk.Remote
				if (target == "from") != in {
					a = pk.Local
				}
				p, err := netip.ParsePrefix(f[i])
				if err != nil {
					p = netip.PrefixFrom(addr(f[i]), addr(f[i]).BitLen())
				}
				if !a.IsValid() || !p.Contains(a) {
					continue rule
				}
			case "port":
				want := pk.RemotePort
				if target == "from" {
					want = pk.LocalPort
				}
				if i++; f[i] != strconv.Itoa(int(want)) {
					continue rule
				}
			case "user":
				if i++; (proto == "tcp" || proto == "udp") && f[i] != strconv.Itoa(uid) {
					continue rule
				}
			case "icmp-type", "icmp6-type":
				if (f[i] == "icmp-type") != (proto == "icmp") {
					t.Fatalf("PF refuses this protocol with this type: %s", l)
				}
				if i++; f[i] != strconv.Itoa(int(pk.ICMPType)) {
					continue rule
				}
			}
		}
		return pass, pass && state
	}
	return true, false // nothing matched: PF passes by default
}

// The rules must decide every packet like the shared policy does.
func TestRulesDecideLikeThePolicy(t *testing.T) {
	plans := map[string]func(*platform.Plan){
		"tunnel":         func(*platform.Plan) {},
		"hold":           func(p *platform.Plan) { p.Hold = true },
		"local resolver": func(p *platform.Plan) { p.DNS.Servers = []netip.Addr{addr("127.0.0.1")} },
		"hold with local resolver": func(p *platform.Plan) {
			p.Hold, p.DNS.Servers = true, []netip.Addr{addr("127.0.0.1")}
		},
		"filters only": func(p *platform.Plan) { p.Tunnel, p.DNS.Servers = nil, []netip.Addr{addr("127.0.0.1")} },
	}
	r := rand.New(rand.NewPCG(5, 6))
	for name, edit := range plans {
		p := testPlan()
		edit(&p)
		g := policy.BuildGuard(p, now)
		rules, err := renderPF(g, accounts, now)
		if err != nil {
			t.Fatal(err)
		}
		remotes := []string{"198.51.100.1", "2001:db8::1", "203.0.113.7", "9.9.9.9", "10.9.0.1", "192.168.1.20", "192.168.1.1",
			"127.0.0.1", "ff02::1:ff00:1", "ff02::16", "ff02::1:2", "fe80::1", "255.255.255.255", "::1"}
		passed := 0
		for range 60_000 {
			pk := policy.Packet{
				Link: policy.Link(r.IntN(3)), From: policy.Account(r.IntN(3)), Protocol: []string{"udp", "tcp", "icmp", "icmpv6"}[r.IntN(4)],
				Remote: addr(remotes[r.IntN(len(remotes))]), RemotePort: []uint16{0, 53, 67, 443, 547, 631, 853, 51820}[r.IntN(8)],
				LocalPort: []uint16{68, 546, 40000}[r.IntN(3)], ICMPType: []uint8{128, 131, 133, 135, 136, 137, 143}[r.IntN(7)],
			}
			if r.IntN(5) == 0 {
				pk.Local = addr("10.9.0.2")
				if pk.Remote.Is6() {
					pk.Local = addr("fd09::2")
				}
			}
			if strings.HasPrefix(pk.Protocol, "icmp") {
				pk.RemotePort, pk.LocalPort = 0, 0
			}
			// On macOS the tunnel socket belongs to the agent.
			pk.Transport = pk.From == policy.AccountAgent
			// PF has no hop limit, so give the packet the one its destination has.
			pk.HopLimit = 64
			if pk.Protocol == "icmpv6" && (pk.Remote.IsLinkLocalUnicast() || pk.Remote.IsMulticast()) {
				pk.HopLimit = 255
				if pk.ICMPType == 131 || pk.ICMPType == 143 {
					pk.HopLimit = 1
				}
			}
			want, why := g.Decide(pk, now)
			if want && strings.HasPrefix(pk.Protocol, "icmp") {
				// PF cannot see who sent a ping. Where that matters it blocks.
				other := pk
				other.From = policy.AccountOther
				want, _ = g.Decide(other, now)
			}
			if got, _ := evaluate(t, rules, false, pk, true); got != want {
				t.Fatalf("%s: %+v: rules say %v, policy says %v by %q\n%s", name, pk, got, want, why, rules)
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

// The same for what comes in. An answer that matches a state never meets a rule,
// so the test first sends the packet that is answered.
func TestArrivalsDecideLikeThePolicy(t *testing.T) {
	plans := map[string]func(*platform.Plan){
		"tunnel":         func(*platform.Plan) {},
		"strict":         func(p *platform.Plan) { p.Strict = true },
		"without names":  func(p *platform.Plan) { p.DNS = platform.DNS{} },
		"local resolver": func(p *platform.Plan) { p.DNS.Servers = []netip.Addr{addr("127.0.0.1")} },
		"hold":           func(p *platform.Plan) { p.Hold = true },
		"filters only":   func(p *platform.Plan) { p.Tunnel, p.DNS.Servers = nil, []netip.Addr{addr("127.0.0.1")} },
	}
	r := rand.New(rand.NewPCG(9, 10))
	for name, edit := range plans {
		p := testPlan()
		edit(&p)
		g := policy.BuildGuard(p, now)
		rules, err := renderPF(g, accounts, now)
		if err != nil {
			t.Fatal(err)
		}
		count := map[string]int{}
		for range 60_000 {
			a := policy.Arrival{Link: policy.Link(r.IntN(3)), Answer: r.IntN(2) == 0,
				Protocol: []string{"udp", "tcp", "icmp", "icmpv6", "gre"}[r.IntN(5)]}
			pk := policy.Packet{Link: a.Link, From: policy.Account(r.IntN(3)), Protocol: a.Protocol,
				Remote: addr("198.51.100.1"), Local: addr([]string{"10.9.0.2", "192.168.1.5", "172.17.0.2"}[r.IntN(3)])}
			if a.Protocol == "icmpv6" || a.Protocol != "icmp" && r.IntN(2) == 0 {
				pk.Remote, pk.Local = addr("2001:db8::1"), addr([]string{"fd09::2", "2001:db8:5::5"}[r.IntN(2)])
			}
			switch a.Protocol {
			case "udp", "tcp":
				pk.RemotePort, pk.LocalPort = []uint16{443, 40000}[r.IntN(2)], []uint16{8000, 50000}[r.IntN(2)]
			case "icmp":
				a.ICMPType = []uint8{0, 3, 5, 8, 11, 12, 13}[r.IntN(7)]
			case "icmpv6":
				a.ICMPType = []uint8{1, 2, 3, 4, 128, 129, 133, 134, 135, 136, 137}[r.IntN(11)]
			}
			pk.ICMPType, a.Local = a.ICMPType, pk.Local
			if a.Answer && a.Link == policy.LinkTunnel && !slices.Contains(g.Protect, pk.Local) {
				// Only what left with the tunnel's address can be answered. A plan
				// without a tunnel has none, and its rules open nothing there.
				continue
			}
			if a.About = strings.HasPrefix(a.Protocol, "icmp") && !a.Answer; a.About &&
				!slices.Contains(policy.ErrorsV4, a.ICMPType) && !slices.Contains(policy.ErrorsV6, a.ICMPType) {
				a.About = false
			}
			asked, state := evaluate(t, rules, false, pk, true)
			if a.Answer && !asked {
				continue // it could not have asked
			}
			got := a.Answer && state
			if !got {
				got, _ = evaluate(t, rules, true, pk, !a.Answer)
			}
			want, why := g.DecideArrival(a)
			if got != want {
				t.Fatalf("%s: %+v of %+v: rules say %v, policy says %v by %q\n%s", name, a, pk, got, want, why, rules)
			}
			count[why]++
		}
		for _, why := range []string{"answers", "errors", "unasked"} {
			if count[why] == 0 && name != "filters only" {
				t.Errorf("%s: nothing was decided by %q: %v", name, why, count)
			}
		}
	}
}

func TestExceptionsEnd(t *testing.T) {
	p := testPlan()
	end := now.Add(time.Minute)
	if !nextExpiry(p, now).Equal(end) || !nextExpiry(p, end).IsZero() {
		t.Error("the adapter would not know when to close the exception")
	}
	rules, _ := renderPF(policy.BuildGuard(p, end), accounts, end)
	if strings.Contains(rules, "192.168.1.20") {
		t.Error("the exception is still there")
	}
}

func TestMainRulesetMustReachTheAnchor(t *testing.T) {
	stock := "scrub-anchor \"com.apple/*\" all fragment reassemble\nanchor \"com.apple/*\" all\n"
	if err := mainEvaluates(stock); err != nil {
		t.Error("the stock ruleset works")
	}
	for name, rules := range map[string]string{
		"empty":           "",
		"without anchor":  "pass all flags S/SA keep state\n",
		"quick rule":      "pass out quick on en0 all flags S/SA keep state\n" + stock,
		"narrowed anchor": "anchor \"com.apple/*\" on en1 all\n",
	} {
		if mainEvaluates(rules) == nil {
			t.Errorf("%s: a guard here would block nothing", name)
		}
	}
	if !skipsLoopback.MatchString("all\nen0\nlo0 (skip)\n") || skipsLoopback.MatchString("lo0\nen0 (skip)\n") {
		t.Error("skipped loopback")
	}
}

func TestParsePF(t *testing.T) {
	out := "cavevpn:guard_drops 10 3 180 0 0 3 180 0\ncavevpn:guard_drops 8 4 200 0 0 4 200 0\ncavevpn:dns_drops 5 2 99 0 0 2 99 0\nother 1 9 9\n"
	got := parseLabels(out)
	if got[policy.CounterGuard] != 7 || got[policy.CounterDNS] != 2 || len(got) != 2 {
		t.Errorf("%v", got)
	}
	if tk := parseToken("No ALTQ support in kernel\npf enabled\nToken : 13263387436912390051\n"); tk != "13263387436912390051" {
		t.Errorf("token %q", tk)
	}
	if tk := parseToken("4242\n"); tk != "4242" {
		t.Errorf("the file of an earlier version: %q", tk)
	}
	if parseToken("Token : ; rm") != "" {
		t.Error("only a number is a token")
	}
	if rulesDigest("pass  out\n\nblock all\n") != rulesDigest("pass out\nblock all") || rulesDigest("a") == rulesDigest("b") {
		t.Error("digest")
	}
}
