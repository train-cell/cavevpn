package linux

import (
	"net/netip"
	"slices"
	"testing"
)

// The computer of these tests has a real card eth0 (2) with the router behind it
// and a bridge (10) with two containers. The names are left out on purpose.
func aComputer() ([]card, []way) {
	pre := netip.MustParsePrefix
	return []card{
		{index: 1, kind: "", nets: []netip.Prefix{pre("127.0.0.0/8")}},
		{index: 2, kind: "", nets: []netip.Prefix{pre("192.168.1.0/24"), pre("2001:db8:1::/64")}, leased: true},
		{index: 3, kind: "wireguard", ours: true, nets: []netip.Prefix{pre("10.2.0.2/32")}},
		{index: 10, kind: "bridge", nets: []netip.Prefix{pre("172.17.0.0/16"), pre("fd00:17::/64")}},
		{index: 11, kind: "veth", master: 10, peer: 2, ns: aContainer},
		{index: 12, kind: "veth", master: 10, peer: 2, ns: secondContainer},
	}, []way{
		{link: 2, to: pre("0.0.0.0/0"), via: true, learned: true},
		{link: 2, to: pre("192.168.1.0/24"), src: netip.MustParseAddr("192.168.1.5")},
		{link: 10, to: pre("172.17.0.0/16"), src: netip.MustParseAddr("172.17.0.1")},
		{link: 10, to: pre("fd00:17::/64")},
		{link: 10, to: pre("fe80::/64")},
	}
}

// Other namespaces by what is in them. The other end of a pair is always link 2
// there.
const (
	aContainer      = 0
	secondContainer = 1
	withCard        = 7 // the host of a container, or a container that was given a card
	aHost           = 8 // the host of a container that is one itself: no real card
	forbidden       = 9
)

func otherNamespaces(ns int) []card {
	lo, end := card{index: 1, loopback: true}, card{index: 2, kind: "veth", peer: 11, ns: 0}
	switch ns {
	case aContainer:
		return []card{lo, end}
	case secondContainer: // it runs containers too
		return []card{lo, end, {index: 3, kind: "bridge"}, {index: 4, kind: "veth", master: 3, ns: 5}, {index: 5, kind: "veth", ns: 6}}
	case withCard:
		return []card{lo, end, {index: 3, kind: ""}}
	case aHost:
		end.master = 4
		return []card{lo, end, {index: 3, kind: "veth", ns: 5}, {index: 4, kind: "bridge"}}
	}
	return nil
}

func found(cards []card, ways []way, avoid ...string) map[int][]string {
	var ps []netip.Prefix
	for _, a := range avoid {
		ps = append(ps, netip.MustParsePrefix(a))
	}
	out := map[int][]string{}
	for _, n := range findInside(cards, ways, func(c card) bool { return holdsContainer(c, otherNamespaces(c.ns)) }, ps) {
		out[n.index] = []string{}
		for _, r := range n.routes {
			out[n.index] = append(out[n.index], r.to.String())
		}
	}
	return out
}

func TestWhatALinkIsMadeOf(t *testing.T) {
	pre := netip.MustParsePrefix
	add := func(c ...card) func([]card, []way) ([]card, []way) {
		return func(cs []card, ws []way) ([]card, []way) { return append(cs, c...), ws }
	}
	route := func(w ...way) func([]card, []way) ([]card, []way) {
		return func(cs []card, ws []way) ([]card, []way) { return cs, append(ws, w...) }
	}
	for name, c := range map[string]struct {
		with func([]card, []way) ([]card, []way)
		want bool // the bridge ends within this computer
	}{
		"containers":                  {nil, true},
		"a virtual machine too":       {add(card{index: 20, kind: "tun", tap: true, master: 10}), true},
		"the placeholder of a bridge": {add(card{index: 20, kind: "dummy", master: 10}), true},
		"a real card":                 {add(card{index: 20, kind: "", master: 10}), false},
		"a VLAN of a real card":       {add(card{index: 20, kind: "vlan", master: 10}), false},
		"a second address of a card":  {add(card{index: 20, kind: "macvlan", master: 10}), false},
		"a network between hosts":     {add(card{index: 20, kind: "vxlan", master: 10}), false},
		"a kind from the future":      {add(card{index: 20, kind: "newkind", master: 10}), false},
		"our own tunnel":              {add(card{index: 20, kind: "wireguard", ours: true, master: 10}), false},
		// Where Cave VPN itself runs in a container, its uplink is a pair too.
		"a pair to a real card":          {add(card{index: 20, kind: "veth", master: 10, peer: 2, ns: withCard}), false},
		"a pair into a bridge elsewhere": {add(card{index: 20, kind: "veth", master: 10, peer: 2, ns: aHost}), false},
		"a pair to a bridge with a real card": {add(
			card{index: 20, kind: "veth", master: 10, peer: 21, ns: noNamespace},
			card{index: 21, kind: "veth", master: 30, peer: 20, ns: noNamespace},
			card{index: 30, kind: "bridge"}, card{index: 31, kind: "", master: 30}), false},
		"a pair to another bridge of containers": {add(
			card{index: 20, kind: "veth", master: 10, peer: 21, ns: noNamespace},
			card{index: 21, kind: "veth", master: 30, peer: 20, ns: noNamespace},
			card{index: 30, kind: "bridge"}), true},
		"a pair whose other end is gone":    {add(card{index: 20, kind: "veth", master: 10, peer: 99, ns: noNamespace}), false},
		"a router behind it":                {route(way{link: 10, to: pre("10.9.0.0/16"), via: true}), false},
		"a default route over it":           {route(way{link: 10, to: pre("0.0.0.0/0")}), false},
		"half of the Internet over it":      {route(way{link: 10, to: pre("128.0.0.0/1")}), false},
		"IPv6 over it":                      {route(way{link: 10, to: pre("2000::/3")}), false},
		"a route somebody there handed out": {route(way{link: 10, to: pre("10.9.0.0/16"), learned: true}), false},
		"part of a bond that is part of it": {add(card{index: 20, kind: "bond", master: 10}, card{index: 21, kind: "", master: 20}), false},
	} {
		cards, ways := aComputer()
		if c.with != nil {
			cards, ways = c.with(cards, ways)
		}
		got := found(cards, ways)
		if _, ok := got[10]; ok != c.want {
			t.Errorf("%s: inside is %v, want %v", name, ok, c.want)
		}
		for i := range got {
			if i < 10 {
				t.Errorf("%s: link %d counts as inside", name, i)
			}
		}
	}

	cards, ways := aComputer()
	cards[3].leased = true // an address it got from somebody over there
	if got := found(cards, ways); len(got) != 0 {
		t.Errorf("a bridge that somebody hands addresses out on: %v", got)
	}
	cards, ways = aComputer()
	cards[3].master = 40 // part of something this version does not know
	if got := found(cards, ways); len(got) != 0 {
		t.Errorf("a bridge inside something unknown: %v", got)
	}
}

func TestCardsWithoutABridge(t *testing.T) {
	pre := netip.MustParsePrefix
	for name, c := range map[string]struct {
		card card
		want bool
	}{
		"a pair to a container":                               {card{index: 20, kind: "veth", peer: 2, ns: aContainer}, true},
		"the uplink of a container in a container":            {card{index: 20, kind: "veth", peer: 2, ns: aHost}, false},
		"a pair that nobody may look into":                    {card{index: 20, kind: "veth", peer: 2, ns: forbidden}, false},
		"a pair whose end is not there":                       {card{index: 20, kind: "veth", peer: 33, ns: aContainer}, false},
		"the uplink of a computer that is a container itself": {card{index: 20, kind: "veth", peer: 2, ns: withCard}, false},
		"another VPN":                         {card{index: 20, kind: "tun"}, false},
		"a tap that nobody holds in a bridge": {card{index: 20, kind: "tun", tap: true}, false},
		"a real card":                         {card{index: 20, kind: ""}, false},
		"a second address of a card":          {card{index: 20, kind: "macvlan"}, false},
	} {
		cards, ways := aComputer()
		got := found(append(cards, c.card), append(ways, way{link: 20, to: pre("10.244.0.5/32")}))
		if r, ok := got[20]; ok != c.want || ok && !slices.Equal(r, []string{"10.244.0.5/32"}) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRoutesOfContainers(t *testing.T) {
	pre := netip.MustParsePrefix
	both := []string{"172.17.0.0/16", "fd00:17::/64"}
	for name, c := range map[string]struct {
		change func([]card, []way) ([]card, []way)
		avoid  []string
		want   []string
	}{
		"nothing in the way":  {nil, []string{"203.0.113.9/32", "10.2.0.1/32", "2001:db8:9::1/128"}, both},
		"the exit is covered": {nil, []string{"172.17.9.9/32"}, both[1:]},
		"its DNS is covered":  {nil, []string{"fd00:17::53/128"}, both[:1]},
		"the local network has the same addresses": {func(cs []card, ws []way) ([]card, []way) {
			cs[1].nets = append(cs[1].nets, pre("172.17.4.0/22"))
			return cs, ws
		}, nil, both[1:]},
		"the local network is wider": {func(cs []card, ws []way) ([]card, []way) {
			cs[1].nets = append(cs[1].nets, pre("172.16.0.0/12"))
			return cs, ws
		}, nil, both[1:]},
		// These change nothing: our route names the bridge.
		"a DHCP server sends routes for them": {func(cs []card, ws []way) ([]card, []way) {
			return cs, append(ws, way{link: 2, to: pre("172.17.0.0/17"), via: true, learned: true}, way{link: 2, to: pre("172.17.0.2/32"), learned: true})
		}, nil, both},
	} {
		cards, ways := aComputer()
		if c.change != nil {
			cards, ways = c.change(cards, ways)
		}
		if got := found(cards, ways, c.avoid...); !slices.Equal(got[10], c.want) || len(got) != 1 {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
