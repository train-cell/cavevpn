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
// "no state" would open the way for later packets, which is reported as an error.
func evaluate(t *testing.T, rules string, pk policy.Packet) bool {
	t.Helper()
	uid := map[policy.Account]int{policy.AccountOther: personUID, policy.AccountAgent: 0, policy.AccountDNS: dnsUID}[pk.From]
	link := map[policy.Link]string{policy.LinkOutside: "en0", policy.LinkTunnel: tunnelLink, policy.LinkLoopback: "lo0"}[pk.Link]
	proto := strings.Replace(pk.Protocol, "icmpv6", "icmp6", 1)
rule:
	for _, l := range strings.Split(strings.TrimSpace(rules), "\n") {
		f := strings.Fields(l)
		pass := f[0] == "pass"
		if pass && !strings.Contains(l, " no state ") {
			t.Fatalf("this rule creates a state: %s", l)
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
			case "in":
				continue rule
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
				if target == "from" {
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
			case "icmp6-type":
				if i++; f[i] != strconv.Itoa(int(pk.ICMPType)) {
					continue rule
				}
			}
		}
		return pass
	}
	return true // nothing matched: PF passes by default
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
			if got := evaluate(t, rules, pk); got != want {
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
	if parseToken("Token : ; rm") != "" {
		t.Error("only a number is a token")
	}
	if rulesDigest("pass  out\n\nblock all\n") != rulesDigest("pass out\nblock all") || rulesDigest("a") == rulesDigest("b") {
		t.Error("digest")
	}
}
