package linux

import (
	"net/netip"
	"slices"
)

// Containers and virtual machines have networks of their own on this computer.
// What goes there never leaves it, so it needs neither the tunnel nor an
// exception. Whether a link is such a network is decided by what it is made of.
// Its name and its addresses can be chosen by anyone, also to look like one.

// card is what the kernel says about one link.
type card struct {
	index int
	kind  string // empty for hardware and for the loopback link

	loopback bool
	tap      bool // of kind "tun", and carries whole frames as for a virtual machine
	ours     bool
	master   int // the bridge or bond it is part of
	peer     int // the other end of a pair
	ns       int // where the other end is: noNamespace means here
	nets     []netip.Prefix
	leased   bool // somebody on the network gave it an address
}

const noNamespace = -1

// way is one route outside our own table.
type way struct {
	link    int
	to      netip.Prefix
	src     netip.Addr
	via     bool // over a router
	learned bool // told by somebody on the network, over DHCP or advertisements
}

// insideNet is one network that ends within this computer.
type insideNet struct {
	index  int
	routes []insideRoute
}

type insideRoute struct {
	to  netip.Prefix
	src netip.Addr
}

func sameInside(a, b []insideNet) bool {
	return slices.EqualFunc(a, b, func(x, y insideNet) bool {
		return x.index == y.index && slices.Equal(x.routes, y.routes)
	})
}

// widest is where a route starts to mean "everything". Two halves of the
// Internet are as good as a default route.
const widest = 8

type insight struct {
	cards map[int]card
	ports map[int][]card
	leads map[int]bool
	// holds reports whether a container is at the other end of a pair.
	holds func(pair card) bool
}

// findInside returns the networks that end within this computer. A network that
// overlaps one of avoid, or a network that a real card is in, gets no route:
// what is meant for the exit, its resolver or a neighbour must not end up in a
// container that happens to use the same addresses. The addresses of the card
// count here and not the routes over it, because a DHCP server may send any.
func findInside(cards []card, ways []way, holds func(pair card) bool, avoid []netip.Prefix) []insideNet {
	v := insight{cards: map[int]card{}, ports: map[int][]card{}, leads: map[int]bool{}, holds: holds}
	for _, c := range cards {
		v.cards[c.index] = c
		v.leads[c.index] = c.leased
		if c.master != 0 {
			v.ports[c.master] = append(v.ports[c.master], c)
		}
	}
	for _, w := range ways {
		if w.via || w.learned || w.to.Bits() < widest {
			v.leads[w.link] = true
		}
	}
	var out []insideNet
	inside := map[int]bool{}
	for _, c := range cards {
		if c.master == 0 && v.ends(c, map[int]bool{}) {
			inside[c.index] = true
			out = append(out, insideNet{index: c.index})
		}
	}
	avoid = slices.Clone(avoid)
	for _, c := range cards {
		if !inside[c.index] && !c.ours {
			avoid = append(avoid, c.nets...)
		}
	}
	taken := map[netip.Prefix]bool{}
	for i := range out {
		for _, w := range ways {
			if w.link != out[i].index || taken[w.to] || w.to.Addr().IsMulticast() || w.to.Addr().IsLinkLocalUnicast() ||
				slices.ContainsFunc(avoid, w.to.Overlaps) {
				continue
			}
			taken[w.to] = true
			out[i].routes = append(out[i].routes, insideRoute{to: w.to, src: w.src})
		}
		slices.SortFunc(out[i].routes, func(a, b insideRoute) int { return a.to.Compare(b.to) })
	}
	slices.SortFunc(out, func(a, b insideNet) int { return a.index - b.index })
	return out
}

// ends reports whether nothing beyond this computer can be reached over a link.
// A kind that is not named here counts as a way out.
func (v insight) ends(c card, seen map[int]bool) bool {
	if seen[c.index] {
		return true
	}
	seen[c.index] = true
	if c.ours || v.leads[c.index] {
		return false
	}
	if c.master != 0 {
		if m, ok := v.cards[c.master]; !ok || !v.ends(m, seen) {
			return false
		}
	}
	switch c.kind {
	case "bridge":
		return !slices.ContainsFunc(v.ports[c.index], func(p card) bool { return !v.ends(p, seen) })
	case "veth":
		if c.ns != noNamespace {
			return v.holds(c)
		}
		p, ok := v.cards[c.peer]
		return ok && v.ends(p, seen)
	case "tun":
		return c.tap && c.master != 0
	case "dummy":
		return c.master != 0 // alone it is nothing that needs a way in
	}
	return false
}

// holdsContainer looks at the other end of a pair, among the links of another
// namespace. There are none when it may not be looked into. Seen
// from inside a container its uplink is a pair as well, so the pair alone says
// nothing. The end of a container stands alone there. One that is plugged into
// a bridge is a cable to another network, and where a real card is, the way out
// is near.
func holdsContainer(c card, there []card) bool {
	found := false
	for _, l := range there {
		if l.kind == "" && !l.loopback {
			return false
		}
		if l.index == c.peer {
			if l.master != 0 || l.kind != "veth" {
				return false
			}
			found = true
		}
	}
	return found
}
