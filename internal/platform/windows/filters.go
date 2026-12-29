// Package windows creates and guards tunnels on Windows.
//
// WireGuard runs in the kernel through wireguard-nt. The guard is a set of
// filters in the Windows Filtering Platform with a provider and a sublayer of
// our own. Names go to our resolver through a name resolution policy and
// through the settings of the tunnel link.
//
// The guard and the rule for names have run on a real Windows, see
// tools/real-systems/windows.py. The tunnel has not, because the signed driver is
// not part of the package yet.
package windows

import (
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/policy"
)

// filter is one entry for the filtering platform, as plain data. Conditions on
// different fields must all hold.
type filter struct {
	name   string
	permit bool
	layer  layer
	weight uint64 // the highest weight decides

	loopback   bool
	onLink     uint64 // only this link
	notOnLink  uint64 // every link but this one
	arrivedOn  uint64 // came in over this link, whatever address it asks for
	who        identity
	remote     netip.Prefix
	local      netip.Addr
	protocol   uint8
	localPort  uint16
	remotePort uint16
	icmpType   int // -1 for any
}

type layer int

const (
	// Connections that start here. Windows asks again for open ones whenever
	// the filters change.
	connectV4 layer = iota
	connectV6
	// Connections from outside. Their answers are never checked on the way out,
	// so the guard has to decide when they arrive.
	acceptV4
	acceptV6
	// Packets of virtual machines and containers, which pass through.
	forwardV4
	forwardV6
	// Every single packet that leaves, also one of a connection from before the
	// guard. Windows does not know the sender here.
	packetV4
	packetV6
)

func (l layer) v6() bool {
	return l == connectV6 || l == acceptV6 || l == forwardV6 || l == packetV6
}
func (l layer) accept() bool  { return l == acceptV4 || l == acceptV6 }
func (l layer) forward() bool { return l == forwardV4 || l == forwardV6 }
func (l layer) packet() bool  { return l == packetV4 || l == packetV6 }

// identity is who sends. Windows knows the program and the account.
type identity int

const (
	anyone   identity = iota
	agent             // our program, as the system account
	resolver          // our program or Unbound, as Local Service
)

const (
	protoICMPv6 = 58
	protoTCP    = 6
	protoUDP    = 17

	// The running rules are above the ones that stay for the next start, so a
	// strict guard never gets in the way of the tunnel.
	runWeight  = 1 << 32
	bootWeight = 1 << 16
)

var icmpIn = []uint8{130, 134, 135, 136} // membership query, router, neighbours

var protocols = map[string]uint8{"tcp": protoTCP, "udp": protoUDP, "icmpv6": protoICMPv6}

// renderFilters turns the guard into filters. link is the tunnel, or 0 while
// there is none.
func renderFilters(g policy.Guard, link uint64, base uint64, now time.Time) []filter {
	var out []filter
	add := func(f filter) { out = append(out, f) }
	connections := []layer{connectV4, connectV6, acceptV4, acceptV6}

	// Loopback first: "every link except the tunnel" would include it.
	for _, r := range g.Rules {
		if r.Link == policy.LinkLoopback {
			for _, l := range connections {
				renderRule(add, r, l, link)
			}
		}
	}
	if g.AnswersOnly && link != 0 {
		// Windows asks these layers only about a connection that starts outside.
		// Answers belong to one that the connect layers have already let out, and
		// the errors that path MTU discovery needs are never shown to them.
		for _, l := range []layer{acceptV4, acceptV6} {
			add(filter{name: policy.CounterArrival, layer: l, arrivedOn: link, icmpType: -1})
		}
	}
	for _, a := range g.Protect {
		for _, l := range connections {
			if l.v6() == a.Is6() {
				add(filter{name: policy.CounterGuard, layer: l, notOnLink: link, local: a, icmpType: -1})
			}
		}
	}
	for _, r := range g.Rules {
		if r.Link == policy.LinkInside {
			continue // no link is recognised as one here
		}
		if r.Link == policy.LinkLoopback || !r.Until.IsZero() && !now.Before(r.Until) || r.Link == policy.LinkTunnel && link == 0 {
			continue
		}
		for _, l := range connections {
			if r.Link == policy.LinkTunnel && l.accept() {
				continue // the guard is about what goes in there, not what comes out
			}
			renderRule(add, r, l, link)
		}
	}
	if g.Block {
		for _, t := range icmpIn {
			add(filter{name: "neighbor-discovery", permit: true, layer: acceptV6, notOnLink: link, protocol: protoICMPv6, icmpType: int(t)})
		}
		for _, l := range connections {
			add(filter{name: policy.CounterGuard, layer: l, icmpType: -1})
		}
		// The rules about senders do not exist for packets that only pass
		// through. While something is held back, they are held back too. Nothing
		// is let through in the other direction: these layers see single packets
		// and cannot tell an answer from the start of a connection.
		if link != 0 && !held(g) {
			add(filter{name: "tunnel", permit: true, layer: forwardV4, onLink: link, icmpType: -1})
			add(filter{name: "tunnel", permit: true, layer: forwardV6, onLink: link, icmpType: -1})
		}
		add(filter{name: policy.CounterGuard, layer: forwardV4, icmpType: -1})
		add(filter{name: policy.CounterGuard, layer: forwardV6, icmpType: -1})
	}
	for i := range out {
		out[i].weight = base + uint64(len(out)-i)
	}
	return out
}

// renderPackets repeats the guard for single packets. The filters above decide
// about connections, and about one from before the guard only when Windows asks
// again. On a real Windows such a connection still sent data after the guard was
// complete.
//
// Nobody knows the sender here, so what one sender may do is open to all of them.
// That gives nothing away: a new connection has to pass both. The filters for the
// next start do not need this, because nothing is open before Windows starts.
func renderPackets(g policy.Guard, link uint64, base uint64, now time.Time) []filter {
	var out []filter
	add := func(f filter) { f.who = anyone; out = append(out, f) }
	both := []layer{packetV4, packetV6}
	for _, r := range g.Rules {
		if r.Link == policy.LinkLoopback {
			for _, l := range both {
				renderRule(add, r, l, link)
			}
		}
	}
	for _, a := range g.Protect {
		l := packetV4
		if a.Is6() {
			l = packetV6
		}
		add(filter{name: policy.CounterGuard, layer: l, notOnLink: link, local: a, icmpType: -1})
	}
	for _, r := range g.Rules {
		if r.Link == policy.LinkInside || r.Link == policy.LinkLoopback || !r.Until.IsZero() && !now.Before(r.Until) || r.Link == policy.LinkTunnel && link == 0 {
			continue
		}
		for _, l := range both {
			renderRule(add, r, l, link)
		}
	}
	if g.Block {
		for _, l := range both {
			add(filter{name: policy.CounterGuard, layer: l, icmpType: -1})
		}
	}
	for i := range out {
		out[i].weight = base + uint64(len(out)-i)
	}
	return out
}

// held is true while the tunnel is not open to everyone.
func held(g policy.Guard) bool {
	for _, r := range g.Rules {
		if r.Link == policy.LinkTunnel && r.Accept && len(r.From) == 0 && len(r.Remote) == 0 && r.Protocol == "" {
			return false
		}
	}
	return true
}

func renderRule(add func(filter), r policy.Rule, l layer, link uint64) {
	if r.Family == policy.FamilyV4 && l.v6() || r.Family == policy.FamilyV6 && !l.v6() {
		return
	}
	base := filter{name: r.Name, permit: r.Accept, layer: l, localPort: r.LocalPort, remotePort: r.RemotePort,
		protocol: protocols[r.Protocol], icmpType: -1}
	if !r.Accept {
		base.name = r.Counter
	}
	switch r.Link {
	case policy.LinkLoopback:
		base.loopback = true
	case policy.LinkTunnel:
		base.onLink = link
	case policy.LinkOutside:
		base.notOnLink = link
	}
	if l.packet() && !r.Accept && (r.Transport || len(r.From) > 0) {
		return // it would stop the others too
	}
	who := []identity{anyone}
	if l.packet() {
		// Whoever it is, see renderPackets.
	} else if r.Transport {
		// The driver opens its socket in the name of the process that set the
		// tunnel up.
		who = []identity{agent}
	} else if len(r.From) > 0 {
		who = nil
		for _, a := range r.From {
			switch a {
			case policy.AccountAgent:
				who = append(who, agent)
			case policy.AccountDNS:
				who = append(who, resolver)
			}
		}
	}
	remotes := r.Remote
	if len(remotes) == 0 {
		remotes = []netip.Prefix{{}}
		if len(r.ICMPTypes) > 0 && !l.packet() {
			// The platform cannot compare the hop limit. These destinations never
			// leave the local link, which gives the same result. For single packets
			// that is too narrow: a neighbour is also asked at its global address.
			remotes = []netip.Prefix{netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff02::/16")}
		}
	}
	types := []int{-1}
	if len(r.ICMPTypes) > 0 {
		types = nil
		for _, t := range r.ICMPTypes {
			types = append(types, int(t))
		}
	}
	for _, w := range who {
		for _, p := range remotes {
			if p.IsValid() && p.Addr().Is6() != l.v6() {
				continue
			}
			for _, t := range types {
				f := base
				f.who, f.remote, f.icmpType = w, p, t
				add(f)
			}
		}
	}
}
