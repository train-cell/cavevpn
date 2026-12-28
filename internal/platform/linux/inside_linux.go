package linux

import (
	"errors"
	"maps"
	"net/netip"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
)

// iflaTargetNamespace is IFLA_TARGET_NETNSID. The library has no name for it.
const iflaTargetNamespace = 46

// insideNow looks for networks that end within this computer. When something
// cannot be read the answer is none, which leaves them as closed as any other.
func (a *Adapter) insideNow(avoid []netip.Prefix) []insideNet {
	nets, _ := steady(func() ([]insideNet, error) { return readInside(avoid, a.holds) })
	return nets
}

// pair names one pair of cards for good, because a link number is not used twice.
type pair struct{ index, ns, peer int }

// heldFor is how long a container is not looked at again. A computer with many
// of them would otherwise read all their links whenever one starts.
const heldFor = 30 * time.Second

// holds keeps in mind where it found a container. The caller has the lock.
func (a *Adapter) holds(c card) bool {
	k, now := pair{c.index, c.ns, c.peer}, time.Now()
	if now.Before(a.held[k]) {
		return true
	}
	there, _ := steady(func() ([]card, error) { return cardsIn(c.ns) })
	if !holdsContainer(c, there) {
		delete(a.held, k)
		return false
	}
	if a.held == nil {
		a.held = map[pair]time.Time{}
	}
	maps.DeleteFunc(a.held, func(_ pair, until time.Time) bool { return !now.Before(until) })
	a.held[k] = now.Add(heldFor)
	return true
}

// steady asks again when something changed while the kernel was listing it. That
// is ordinary where containers start and stop, and half a list says nothing.
func steady[T any](read func() (T, error)) (T, error) {
	var none T
	for range 5 {
		if v, err := read(); err == nil {
			return v, nil
		} else if !errors.Is(err, netlink.ErrDumpInterrupted) {
			return none, err
		}
	}
	return none, netlink.ErrDumpInterrupted
}

func readInside(avoid []netip.Prefix, holds func(card) bool) ([]insideNet, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, err
	}
	addrs, err := netlink.AddrList(nil, netlink.FAMILY_ALL)
	if err != nil {
		return nil, err
	}
	cards := make([]card, 0, len(links))
	for _, l := range links {
		c := readCard(l)
		for _, a := range addrs {
			if p, ok := prefixOf(a.IPNet); ok && a.LinkIndex == c.index {
				c.nets = append(c.nets, p.Masked())
				// One that ends was handed out, so there is somebody who does that.
				c.leased = c.leased || a.Flags&unix.IFA_F_PERMANENT == 0
			}
		}
		cards = append(cards, c)
	}
	ways, err := readWays()
	if err != nil {
		return nil, err
	}
	return findInside(cards, ways, holds, avoid), nil
}

func readCard(l netlink.Link) card {
	a := l.Attrs()
	c := card{index: a.Index, kind: l.Type(), loopback: a.RawFlags&unix.IFF_LOOPBACK != 0, ours: isOurs(l), master: a.MasterIndex, peer: a.ParentIndex, ns: a.NetNsID}
	switch t := l.(type) {
	case *netlink.Device:
		c.kind = ""
	case *netlink.Tuntap:
		c.kind, c.tap = "tun", t.Mode == netlink.TUNTAP_MODE_TAP
	}
	return c
}

func readWays() ([]way, error) {
	var out []way
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rs, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: unix.RT_TABLE_UNSPEC}, netlink.RT_FILTER_TABLE)
		if err != nil {
			if fam == netlink.FAMILY_V6 && errors.Is(err, unix.EAFNOSUPPORT) {
				continue
			}
			return nil, err
		}
		for _, r := range rs {
			if r.Type != unix.RTN_UNICAST || r.Table == routeTable {
				continue
			}
			w := way{to: everything4, learned: r.Protocol == unix.RTPROT_DHCP || r.Protocol == unix.RTPROT_RA || r.Protocol == unix.RTPROT_REDIRECT}
			if fam == netlink.FAMILY_V6 {
				w.to = everything6
			}
			if p, ok := prefixOf(r.Dst); ok {
				w.to = p
			}
			if s, ok := netip.AddrFromSlice(r.Src); ok {
				w.src = s.Unmap()
			}
			if len(r.MultiPath) == 0 {
				w.link, w.via = r.LinkIndex, len(r.Gw) > 0 || r.Via != nil
				out = append(out, w)
			}
			for _, h := range r.MultiPath {
				w.link, w.via = h.LinkIndex, len(h.Gw) > 0 || h.Via != nil
				out = append(out, w)
			}
		}
	}
	return out, nil
}

// cardsIn reads the links of another namespace. That needs rights there, which
// the agent has over everything started on this computer.
func cardsIn(ns int) ([]card, error) {
	req := nl.NewNetlinkRequest(unix.RTM_GETLINK, unix.NLM_F_DUMP)
	req.AddData(nl.NewIfInfomsg(unix.AF_UNSPEC))
	req.AddData(nl.NewRtAttr(iflaTargetNamespace, nl.Uint32Attr(uint32(ns))))
	msgs, err := req.Execute(unix.NETLINK_ROUTE, unix.RTM_NEWLINK)
	if err != nil {
		return nil, err
	}
	out := make([]card, 0, len(msgs))
	for _, m := range msgs {
		l, err := netlink.LinkDeserialize(nil, m)
		if err != nil {
			return nil, err
		}
		out = append(out, readCard(l))
	}
	return out, nil
}

// notInside lists what a network of containers may not cover.
func notInside(p platform.Plan, endpoints []netip.AddrPort) []netip.Prefix {
	var out []netip.Prefix
	add := func(a netip.Addr) {
		if a.IsValid() && !a.IsLoopback() {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		}
	}
	for _, e := range endpoints {
		add(e.Addr())
	}
	for _, s := range p.DNS.Servers {
		add(s)
	}
	for _, b := range p.Bootstrap {
		add(b.Address.Addr())
	}
	if p.Tunnel != nil {
		add(p.Tunnel.Endpoint.Addr())
		for _, a := range p.Tunnel.Addresses {
			add(a.Addr())
		}
	}
	return out
}
