package policy

import (
	"net/netip"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// Link is the kind of network link a packet uses.
type Link int

const (
	LinkOutside  Link = iota // every link that is not one of the two below
	LinkTunnel               // the link this project created
	LinkLoopback             // the computer talking to itself
	// LinkInside leads to containers or virtual machines on this computer and
	// nowhere else. An adapter that cannot be sure about a link calls it
	// LinkOutside.
	LinkInside
)

// Family limits a rule to IPv4 or IPv6.
type Family int

const (
	FamilyAny Family = 0
	FamilyV4  Family = 4
	FamilyV6  Family = 6
)

// Account says who sent a packet.
type Account int

const (
	AccountOther Account = iota // every application
	AccountAgent                // the privileged agent
	AccountDNS                  // its local resolver, which runs under an account of its own
)

var ownAccounts = []Account{AccountAgent, AccountDNS}

// Names of the drop counters. The adapters keep them under the same names.
const (
	CounterGuard = "guard_drops"
	CounterDNS   = "dns_drops"
	// CounterArrival counts what was refused on its way in. It is kept apart,
	// because others decide how much of it there is: an adapter that looks for
	// its own test packet in CounterGuard must not find somebody else's.
	CounterArrival = "arrival_drops"
)

// Rule is one named decision about outgoing packets. A zero field matches
// everything. There is no way to express a raw firewall statement here.
type Rule struct {
	Name   string
	Reason string
	Accept bool
	// Counter names the drop counter of a rule that blocks.
	Counter string

	Link   Link
	Family Family
	// Protocol is "udp", "tcp", "icmpv6" or empty for any.
	Protocol   string
	Remote     []netip.Prefix // any of them
	RemotePort uint16
	LocalPort  uint16
	ICMPTypes  []uint8
	HopLimit   uint8
	// Transport limits the rule to the tunnel's own socket, so that no other
	// program can reach the same address and port.
	Transport bool
	// From limits the rule to some senders. Empty means anyone.
	From []Account
	// Until ends the rule without anyone's help, also after a crash.
	Until time.Time
}

// Guard is what the computer may send while a plan is active. The first
// matching rule decides.
type Guard struct {
	Rules []Rule
	// Block is true when everything without a rule is dropped. It is false only
	// for local filters without a tunnel, where just stray DNS is stopped.
	Block bool
	// Protect lists tunnel addresses that must not appear on any other link. From
	// outside, a neighbour could probe or inject into open connections. From
	// inside, a packet that left with such an address would show the provider
	// what the tunnel looks like. This comes before every rule.
	Protect []netip.Addr
	// AnswersOnly is true when nothing may start a connection through the tunnel
	// towards this side. An exit is somebody else's computer, or one that can be
	// broken into, and a program that listens on every address would answer it.
	// It covers what lies behind this computer too: containers, virtual machines
	// and the local network. It depends on no setting of the profile.
	AnswersOnly bool
	// Names is where containers and virtual machines get their answers, whatever
	// resolver they were given when they started. That is mostly the router, and
	// a question to it is stopped like that of any program. They have no way to
	// learn about the change, so an adapter that knows such networks redirects
	// them.
	Names []netip.Addr
}

// Empty is true when there is nothing to install.
func (g Guard) Empty() bool { return !g.Block && len(g.Rules) == 0 }

const (
	icmp6RouterSolicit   = 133
	icmp6NeighborSolicit = 135
	icmp6NeighborAdvert  = 136
	icmp6MLDReport       = 131
	icmp6MLDDone         = 132
	icmp6MLDv2Report     = 143
)

var (
	dhcp6Servers = []netip.Prefix{
		netip.MustParsePrefix("ff02::1:2/128"),
		netip.MustParsePrefix("fe80::/10"),
	}
	linkMulticast = []netip.Prefix{netip.MustParsePrefix("ff02::/16")}
)

// Essentials are the few packets a computer needs to stay on its network. They
// are the whole exception list of the guard that runs before the agent starts.
//
// Path MTU discovery needs no rule here: those messages arrive, and DecideArrival
// lets them in. Echo and every other ICMP type stay blocked.
func Essentials() []Rule {
	return []Rule{
		{Name: "loopback", Reason: "The computer talks to itself.", Accept: true, Link: LinkLoopback},
		{Name: "dhcpv4", Reason: "Get and keep an IPv4 address.", Accept: true, Family: FamilyV4,
			Protocol: "udp", LocalPort: 68, RemotePort: 67},
		{Name: "dhcpv6", Reason: "Get and keep an IPv6 address.", Accept: true, Family: FamilyV6,
			Protocol: "udp", LocalPort: 546, RemotePort: 547, Remote: dhcp6Servers},
		// Hop limit 255 proves that the packet was not sent by an ordinary
		// program through a router.
		{Name: "neighbor-discovery", Reason: "Find the router and neighbours on this link.", Accept: true,
			Family: FamilyV6, Protocol: "icmpv6", HopLimit: 255,
			ICMPTypes: []uint8{icmp6RouterSolicit, icmp6NeighborSolicit, icmp6NeighborAdvert}},
		{Name: "multicast-membership", Reason: "Switches need it to deliver neighbour discovery.", Accept: true,
			Family: FamilyV6, Protocol: "icmpv6", HopLimit: 1, Remote: linkMulticast,
			ICMPTypes: []uint8{icmp6MLDReport, icmp6MLDDone, icmp6MLDv2Report}},
	}
}

// BootGuard blocks everything except what the computer needs to join its
// network. It names no server, because it is stored on disk.
func BootGuard() Guard { return Guard{Rules: Essentials(), Block: true, AnswersOnly: true} }

// BuildGuard turns a checked plan into rules. alsoTransport lists tunnel
// endpoints that stay reachable for the tunnel socket during a switch, so the
// old tunnel works until the new one takes over.
func BuildGuard(p platform.Plan, now time.Time, alsoTransport ...netip.AddrPort) Guard {
	full := p.Tunnel != nil || p.Strict || p.Hold
	if !full && !p.DNS.Manage {
		return Guard{}
	}
	// Also without a tunnel in the plan: the last one is still there until the
	// adapter has removed it.
	g := Guard{Block: full, AnswersOnly: true}
	if p.Hold {
		g.Rules = append(g.Rules, heldResolver(p)...)
	}
	g.Rules = append(g.Rules, Essentials()[0], Rule{Name: "inside",
		Reason: "Containers and virtual machines of this computer. This traffic never leaves it.", Accept: true, Link: LinkInside})
	bootstrap := bootstrapRules(p)

	if !full {
		g.Rules = append(g.Rules, bootstrap...)
		g.Rules = append(g.Rules, dnsBlocks(LinkOutside)...)
		return g
	}

	if t := p.Tunnel; t != nil {
		g.Rules = append(g.Rules, tunnelRules(p)...)
		seen := map[netip.AddrPort]bool{}
		for _, ep := range append([]netip.AddrPort{t.Endpoint}, alsoTransport...) {
			if !ep.IsValid() || seen[ep] {
				continue
			}
			seen[ep] = true
			g.Rules = append(g.Rules, Rule{
				Name: "tunnel-transport", Reason: "Encrypted packets to the chosen exit.", Accept: true,
				Family: familyOf(ep.Addr()), Protocol: "udp",
				Remote: single(ep.Addr()), RemotePort: ep.Port(), Transport: true,
			})
		}
		for _, a := range t.Addresses {
			g.Protect = append(g.Protect, a.Addr())
		}
		// A resolver on this computer answers this computer only.
		if p.DNS.Manage && !p.DNS.Servers[0].IsLoopback() {
			g.Names = slices.Clone(p.DNS.Servers)
		}
	}
	g.Rules = append(g.Rules, Essentials()[1:]...)
	g.Rules = append(g.Rules, bootstrap...)
	// Before the LAN exceptions: a router is a neighbour too, and asking it for
	// names tells it every site the person visits.
	g.Rules = append(g.Rules, dnsBlocks(LinkOutside)...)
	for _, l := range ActiveLAN(p.LAN, now) {
		r := Rule{
			Name: "local-network", Reason: "An exception the person allowed.", Accept: true,
			Family: familyOf(l.Prefix.Addr()), Protocol: l.Protocol,
			Remote: []netip.Prefix{l.Prefix.Masked()}, RemotePort: l.Port,
		}
		if l.ExpiresAt != nil {
			r.Until = *l.ExpiresAt
		}
		g.Rules = append(g.Rules, r)
	}
	return g
}

// ActiveLAN drops exceptions that have ended or that are not really local.
func ActiveLAN(in []platform.LANAllow, now time.Time) []platform.LANAllow {
	var out []platform.LANAllow
	for _, l := range in {
		if l.ExpiresAt != nil && !l.ExpiresAt.After(now) {
			continue
		}
		if IsLocalPrefix(l.Prefix) {
			out = append(out, l)
		}
	}
	return out
}

func bootstrapRules(p platform.Plan) []Rule {
	var out []Rule
	for _, b := range p.Bootstrap {
		out = append(out, Rule{
			Name: "bootstrap", Reason: "A service the person chose that works without the tunnel.", Accept: true,
			// Any other program would have a way around the tunnel here.
			From:   ownAccounts,
			Family: familyOf(b.Address.Addr()), Protocol: b.Protocol,
			Remote: single(b.Address.Addr()), RemotePort: b.Address.Port(),
		})
	}
	return out
}

// heldResolver keeps applications away from a resolver on this computer. It
// runs under an account that may use the tunnel, so a question it accepted
// would leave in its name. The usual path is even longer: the system's own
// resolver asks it on behalf of every program.
func heldResolver(p platform.Plan) []Rule {
	var out []Rule
	for _, s := range p.DNS.Servers {
		if !p.DNS.Manage || !s.IsLoopback() {
			continue
		}
		for _, proto := range []string{"udp", "tcp"} {
			r := Rule{Link: LinkLoopback, Family: familyOf(s), Protocol: proto, Remote: single(s), RemotePort: 53}
			ask, wait := r, r
			ask.Name, ask.Reason, ask.Accept, ask.From = "held-resolver", "The agent checks the resolver.", true, ownAccounts
			wait.Name, wait.Reason, wait.Counter = "held-resolver", "Names wait until the check is done.", CounterDNS
			out = append(out, ask, wait)
		}
	}
	return out
}

// tunnelRules lets everything into the tunnel except name lookups that go
// around the chosen resolver. During a hold only the agent and its resolver may
// use it.
func tunnelRules(p platform.Plan) []Rule {
	var out []Rule
	var from []Account
	if p.Hold {
		from = ownAccounts
	}
	if p.DNS.Manage {
		if p.DNS.Servers[0].IsLoopback() {
			out = append(out, Rule{Name: "resolver-upstream", Reason: "The local resolver asks its provider.", Accept: true,
				Link: LinkTunnel, From: []Account{AccountDNS}})
		} else {
			for _, s := range p.DNS.Servers {
				for _, proto := range []string{"udp", "tcp"} {
					out = append(out, Rule{
						Name: "tunnel-dns", Reason: "The chosen resolver.", Accept: true, Link: LinkTunnel,
						Family: familyOf(s), Protocol: proto, Remote: single(s), From: from,
					})
				}
			}
		}
		out = append(out, dnsBlocks(LinkTunnel)...)
	}
	return append(out, Rule{Name: "tunnel", Reason: "Protected traffic.", Accept: true, Link: LinkTunnel, From: from})
}

// dnsBlocks stops plain DNS and DNS over TLS.
func dnsBlocks(link Link) []Rule {
	ports := []uint16{53, 853}
	var out []Rule
	for _, port := range ports {
		for _, proto := range []string{"udp", "tcp"} {
			out = append(out, Rule{
				Name: "stray-dns", Reason: "A name lookup around the chosen resolver.", Counter: CounterDNS,
				Link: link, Protocol: proto, RemotePort: port,
			})
		}
	}
	return out
}

func familyOf(a netip.Addr) Family {
	if a.Is4() {
		return FamilyV4
	}
	return FamilyV6
}

func single(a netip.Addr) []netip.Prefix {
	return []netip.Prefix{netip.PrefixFrom(a, a.BitLen())}
}

// Packet describes one outgoing packet for Decide.
type Packet struct {
	Link       Link
	From       Account
	Protocol   string
	Remote     netip.Addr
	RemotePort uint16
	Local      netip.Addr // zero when it does not matter
	LocalPort  uint16
	ICMPType   uint8
	HopLimit   uint8
	Transport  bool
}

// Decide evaluates the guard the way every adapter must. Tests use it to state
// what a rule set means and to compare the three systems against one answer.
func (g Guard) Decide(pk Packet, now time.Time) (accept bool, rule string) {
	if pk.Link == LinkOutside && slices.Contains(g.Protect, pk.Local) {
		return false, "tunnel-address"
	}
	for _, r := range g.Rules {
		if r.matches(pk, now) {
			return r.Accept, r.Name
		}
	}
	return !g.Block, "default"
}

// Messages about a packet that did not get through. Path MTU discovery needs
// "fragmentation needed" (part of type 3) and "packet too big" (2). The others
// tell a program at once what it would only learn by waiting. Redirects are left
// out: an exit has no say in where packets go.
var (
	ErrorsV4 = []uint8{3, 11, 12}
	ErrorsV6 = []uint8{1, 2, 3, 4}
)

// Arrival describes one packet that comes in, for DecideArrival.
type Arrival struct {
	Link     Link
	Local    netip.Addr // where it wants to go
	Protocol string     // "udp", "tcp", "icmp", "icmpv6" or another name
	ICMPType uint8
	// Answer means that the packet belongs to a connection that was started on
	// this side, by this computer or by something behind it.
	Answer bool
	// About means that the packet quotes one of such a connection.
	About bool
}

// DecideArrival is the other half of Decide: what may come in.
func (g Guard) DecideArrival(a Arrival) (accept bool, rule string) {
	switch {
	case a.Link == LinkOutside && slices.Contains(g.Protect, a.Local):
		return false, "tunnel-address"
	case a.Link != LinkTunnel || !g.AnswersOnly:
		return true, "default"
	case a.Answer:
		return true, "answers"
	case a.About && (a.Protocol == "icmp" && slices.Contains(ErrorsV4, a.ICMPType) ||
		a.Protocol == "icmpv6" && slices.Contains(ErrorsV6, a.ICMPType)):
		return true, "errors"
	}
	return false, "unasked"
}

func (r Rule) matches(pk Packet, now time.Time) bool {
	switch {
	case r.Link != pk.Link,
		r.Family != FamilyAny && r.Family != familyOf(pk.Remote),
		r.Protocol != "" && r.Protocol != pk.Protocol,
		r.RemotePort != 0 && r.RemotePort != pk.RemotePort,
		r.LocalPort != 0 && r.LocalPort != pk.LocalPort,
		r.HopLimit != 0 && r.HopLimit != pk.HopLimit,
		r.Transport && !pk.Transport,
		len(r.From) != 0 && !slices.Contains(r.From, pk.From),
		!r.Until.IsZero() && !now.Before(r.Until),
		len(r.Remote) != 0 && !anyContains(r.Remote, pk.Remote):
		return false
	}
	if len(r.ICMPTypes) == 0 {
		return true
	}
	for _, t := range r.ICMPTypes {
		if t == pk.ICMPType {
			return true
		}
	}
	return false
}
