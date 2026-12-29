package linux

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
)

var errForeignRoutes = errors.New("our routing table holds routes of something else")

const lastMetric = 4278198272

// insideMetric marks the routes to networks within this computer. A route of the
// tunnel to the same network comes first.
const insideMetric = 20

var (
	everything4 = netip.MustParsePrefix("0.0.0.0/0")
	everything6 = netip.MustParsePrefix("::/0")
	linkLocal6  = netip.MustParsePrefix("fe80::/10")
)

// ourRules sends everything into our own routing table, whatever routes the
// network hands out. Routes that arrive over DHCP go to the main table, which
// only the few packets below still use.
//
// The rules stay when the link disappears, and the table then answers
// "unreachable", so a lost tunnel cannot turn into an open connection.
func ourRules(lan []platform.LANAllow, ipv6 bool) []*netlink.Rule {
	var out []*netlink.Rule
	add := func(family, prio int, edit func(*netlink.Rule)) {
		r := netlink.NewRule()
		r.Family, r.Priority, r.Protocol = family, prio, ruleProtocol
		r.Table = unix.RT_TABLE_MAIN
		edit(r)
		out = append(out, r)
	}
	dhcp := func(from, to uint16) func(*netlink.Rule) {
		return func(r *netlink.Rule) {
			r.IPProto = unix.IPPROTO_UDP
			r.Sport, r.Dport = netlink.NewRulePortRange(from, from), netlink.NewRulePortRange(to, to)
		}
	}
	tunnel := func(r *netlink.Rule) { r.Mark, r.Invert, r.Table = transportMark, true, routeTable }

	add(netlink.FAMILY_V4, rulePriority, dhcp(68, 67))
	if ipv6 {
		add(netlink.FAMILY_V6, rulePriority, dhcp(546, 547))
		add(netlink.FAMILY_V6, rulePriority+1, func(r *netlink.Rule) { r.Dst = ipnet(linkLocal6) })
	}
	for i, l := range lan {
		prio := rulePriority + 2 + i
		if prio >= rulePriority+ruleCount-1 {
			break // the guard still allows it, but the packets go into the tunnel
		}
		fam := netlink.FAMILY_V4
		if l.Prefix.Addr().Is6() {
			fam = netlink.FAMILY_V6
		}
		if fam == netlink.FAMILY_V6 && !ipv6 {
			continue
		}
		add(fam, prio, func(r *netlink.Rule) { r.Dst = ipnet(l.Prefix.Masked()) })
	}
	add(netlink.FAMILY_V4, rulePriority+ruleCount-1, tunnel)
	if ipv6 {
		add(netlink.FAMILY_V6, rulePriority+ruleCount-1, tunnel)
	}
	return out
}

func ruleKey(r netlink.Rule) string {
	dst, sport, dport := "", "", ""
	if r.Dst != nil {
		dst = r.Dst.String()
	}
	if r.Sport != nil {
		sport = fmt.Sprint(r.Sport.Start, "-", r.Sport.End)
	}
	if r.Dport != nil {
		dport = fmt.Sprint(r.Dport.Start, "-", r.Dport.End)
	}
	return fmt.Sprint(r.Family, " ", r.Priority, " ", r.Table, " ", r.Mark, " ", r.Invert, " ", r.IPProto, " ", dst, " ", sport, " ", dport)
}

// liveRules returns only rules that carry our mark.
func liveRules() ([]netlink.Rule, error) {
	var out []netlink.Rule
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rs, err := netlink.RuleList(fam)
		if err != nil {
			if fam == netlink.FAMILY_V6 && errors.Is(err, unix.EAFNOSUPPORT) {
				continue
			}
			return nil, err
		}
		for _, r := range rs {
			if r.Protocol == ruleProtocol && r.Priority >= rulePriority && r.Priority < rulePriority+ruleCount {
				r.Family = fam
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// setRules adds what is missing before it removes what is left over.
func setRules(want []*netlink.Rule) (string, error) {
	have, err := liveRules()
	if err != nil {
		return "", err
	}
	haveKeys := map[string]bool{}
	for _, r := range have {
		haveKeys[ruleKey(r)] = true
	}
	wantKeys := map[string]bool{}
	var keys []string
	for _, r := range want {
		k := ruleKey(*r)
		wantKeys[k] = true
		keys = append(keys, k)
		if haveKeys[k] {
			continue
		}
		if err := netlink.RuleAdd(r); err != nil && !errors.Is(err, unix.EEXIST) {
			return "", fmt.Errorf("rule: %w", err)
		}
	}
	for _, r := range have {
		if !wantKeys[ruleKey(r)] {
			if err := netlink.RuleDel(&r); err != nil && !errors.Is(err, unix.ENOENT) {
				return "", err
			}
		}
	}
	return entryMarks(keys), nil
}

func removeRules() error {
	_, err := setRules(nil)
	return err
}

func rulesNow() (string, int, error) {
	rs, err := liveRules()
	if err != nil {
		return "", 0, err
	}
	var keys []string
	for _, r := range rs {
		keys = append(keys, ruleKey(r))
	}
	return entryMarks(keys), len(keys), nil
}

func tableRoutes() ([]netlink.Route, error) {
	var out []netlink.Route
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rs, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: routeTable}, netlink.RT_FILTER_TABLE)
		if err != nil {
			if fam == netlink.FAMILY_V6 && errors.Is(err, unix.EAFNOSUPPORT) {
				continue
			}
			return nil, err
		}
		for _, r := range rs {
			r.Family = fam
			out = append(out, r)
		}
	}
	return out, nil
}

// checkTableIsFree refuses to touch a table that somebody else uses.
func checkTableIsFree(own int) error {
	rs, err := tableRoutes()
	if err != nil {
		return err
	}
	for _, r := range rs {
		if r.Protocol != ruleProtocol && r.LinkIndex != own {
			return errForeignRoutes
		}
	}
	return nil
}

// setRoutes fills our table. The last route in each family says "unreachable",
// which blocks a family the exit does not carry and everything else once the
// link is gone. With peerRoutes false the link manager adds the tunnel routes.
func setRoutes(link int, allowed []netip.Prefix, ipv6, peerRoutes bool) error {
	want := map[string]bool{}
	put := func(r netlink.Route) error {
		r.Table, r.Protocol = routeTable, ruleProtocol
		want[routeKey(r)] = true
		return netlink.RouteReplace(&r)
	}
	last := []netip.Prefix{everything4}
	if ipv6 {
		last = append(last, everything6)
	}
	for _, p := range last {
		if err := put(netlink.Route{Dst: ipnet(p), Type: unix.RTN_UNREACHABLE, Priority: lastMetric, Family: famOf(p)}); err != nil {
			return fmt.Errorf("closing route: %w", err)
		}
	}
	if peerRoutes {
		for _, p := range allowed {
			if p.Addr().Is6() && !ipv6 {
				continue
			}
			r := netlink.Route{Dst: ipnet(p.Masked()), LinkIndex: link, Family: famOf(p), Priority: 10}
			if p.Addr().Is4() {
				r.Scope = netlink.SCOPE_LINK
			}
			if err := put(r); err != nil {
				return fmt.Errorf("route: %w", err)
			}
		}
	}
	have, err := tableRoutes()
	if err != nil {
		return err
	}
	for _, r := range have {
		if r.Protocol == ruleProtocol && r.Priority != insideMetric && !want[routeKey(r)] {
			if err := netlink.RouteDel(&r); err != nil && !errors.Is(err, unix.ESRCH) {
				return err
			}
		}
	}
	return nil
}

// setInside names the networks of containers and virtual machines together with
// their link. The main table has them too, but there a more specific route from
// a DHCP server would win and pull the traffic out.
//
// Only what differs is touched. Every change of a route wakes the observer, and
// one that cannot be made must not keep it busy.
func setInside(nets []insideNet, ipv6 bool) error {
	have, err := tableRoutes()
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, r := range have {
		if r.Protocol == ruleProtocol && r.Priority == insideMetric {
			live[insideKey(r)] = true
		}
	}
	want := map[string]bool{}
	var failed error
	for _, n := range nets {
		for _, i := range n.routes {
			if i.to.Addr().Is6() && !ipv6 {
				continue
			}
			r := netlink.Route{Table: routeTable, Protocol: ruleProtocol, Dst: ipnet(i.to), LinkIndex: n.index, Family: famOf(i.to), Priority: insideMetric}
			if i.to.Addr().Is4() {
				r.Scope = netlink.SCOPE_LINK
			}
			if i.src.IsValid() {
				r.Src = i.src.AsSlice()
			}
			k := insideKey(r)
			want[k] = true
			if live[k] {
				continue
			}
			// A link can go away in the meantime. Its message leads here again, and
			// the others must not wait for that.
			if err := netlink.RouteReplace(&r); err != nil {
				failed = errors.Join(failed, fmt.Errorf("route inside: %w", err))
			}
		}
	}
	for _, r := range have {
		if r.Protocol == ruleProtocol && r.Priority == insideMetric && !want[insideKey(r)] {
			if err := netlink.RouteDel(&r); err != nil && !errors.Is(err, unix.ESRCH) {
				failed = errors.Join(failed, err)
			}
		}
	}
	return failed
}

func insideKey(r netlink.Route) string { return routeKey(r) + " " + r.Src.String() }

func routeKey(r netlink.Route) string {
	dst := ""
	if r.Dst != nil {
		dst = r.Dst.String()
	}
	kind := r.Type
	if kind == 0 {
		kind = unix.RTN_UNICAST
	}
	link := r.LinkIndex
	if kind == unix.RTN_UNREACHABLE {
		link = 0 // IPv6 reports the loopback link here
	}
	return fmt.Sprint(r.Family, dst, kind, link, r.Priority)
}

func famOf(p netip.Prefix) int {
	if p.Addr().Is6() {
		return netlink.FAMILY_V6
	}
	return netlink.FAMILY_V4
}

func removeRoutes() error {
	rs, err := tableRoutes()
	if err != nil {
		return err
	}
	for _, r := range rs {
		if r.Protocol == ruleProtocol {
			if err := netlink.RouteDel(&r); err != nil && !errors.Is(err, unix.ESRCH) {
				return err
			}
		}
	}
	return nil
}

// insideMark stands for all routes to networks within this computer. They come
// and go with containers, long after a connection was recorded.
var insideMark = "," + entryMarks([]string{"inside"})

// routesNow describes our own routes, independent of the link number.
func routesNow() (string, int, error) {
	marks, inside, count, err := routesByKind()
	if inside {
		marks += insideMark
	}
	return marks, count, err
}

// routesByKind keeps the routes that the tunnel needs apart from the others.
func routesByKind() (tunnel string, inside bool, count int, err error) {
	rs, err := tableRoutes()
	if err != nil {
		return "", false, 0, err
	}
	var keys []string
	for _, r := range rs {
		if r.Protocol != ruleProtocol {
			continue
		}
		count++
		if r.Priority == insideMetric {
			inside = true
		} else {
			keys = append(keys, fmt.Sprint(r.Family, r.Dst, r.Type, r.Priority))
		}
	}
	return entryMarks(keys), inside, count, nil
}

// uplink is the link that reaches the rest of the world without the tunnel.
type uplink struct {
	index   int
	name    string
	mtu     int
	gateway netip.Addr
	v4, v6  bool
}

func findUplink() uplink {
	var u uplink
	best := map[int]int{}
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rs, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: unix.RT_TABLE_MAIN}, netlink.RT_FILTER_TABLE)
		if err != nil {
			continue
		}
		for _, r := range rs {
			if !isDefault(r) || r.Type != unix.RTN_UNICAST {
				continue
			}
			link, gw := r.LinkIndex, r.Gw
			if len(r.MultiPath) > 0 {
				link, gw = r.MultiPath[0].LinkIndex, r.MultiPath[0].Gw
			}
			l, err := netlink.LinkByIndex(link)
			if err != nil || isOurs(l) {
				continue
			}
			if old, ok := best[fam]; ok && old <= r.Priority {
				continue
			}
			best[fam] = r.Priority
			if fam == netlink.FAMILY_V6 {
				u.v6 = true
				if u.v4 {
					continue // IPv4 decides which link counts as the uplink
				}
			} else {
				u.v4 = true
			}
			u.index, u.name, u.mtu = link, l.Attrs().Name, l.Attrs().MTU
			if g, ok := netip.AddrFromSlice(gw); ok {
				u.gateway = g.Unmap()
			}
		}
	}
	return u
}

func isDefault(r netlink.Route) bool {
	if r.Dst == nil {
		return true
	}
	ones, _ := r.Dst.Mask.Size()
	return ones == 0
}

// routeTo asks the kernel which link a packet would use right now.
func routeTo(dst netip.Addr, mark uint32, link int) (int, int, error) {
	o := &netlink.RouteGetOptions{Mark: mark}
	if link != 0 {
		o.OifIndex = link
	}
	rs, err := netlink.RouteGetWithOptions(net.IP(dst.AsSlice()), o)
	if err != nil {
		return 0, 0, err
	}
	if len(rs) == 0 {
		return 0, 0, unix.ENETUNREACH
	}
	return rs[0].LinkIndex, rs[0].MTU, nil
}

// waitSource waits until this computer has a finished address for the exit. A
// new IPv6 address is unusable for about a second, while the kernel checks that
// nobody else has it. A tunnel that starts in that time sends its first packet
// with the only other address there is, its own inner one, gets no answer and
// tries again five seconds later.
func waitSource(ctx context.Context, exit netip.Addr) {
	if exit.Is4() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		if index, _, err := routeTo(exit, transportMark, 0); err == nil && hasAddress(index) {
			return
		}
		select {
		case <-ctx.Done():
			return // Verify reports what does not work
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func hasAddress(index int) bool {
	l, err := netlink.LinkByIndex(index)
	if err != nil {
		return false
	}
	addrs, err := netlink.AddrList(l, netlink.FAMILY_V6)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(addrs, func(a netlink.Addr) bool {
		return a.Scope == unix.RT_SCOPE_UNIVERSE && a.Flags&(unix.IFA_F_TENTATIVE|unix.IFA_F_DADFAILED|unix.IFA_F_DEPRECATED) == 0
	})
}

// bypassRoutes finds public destinations that the main table would send
// somewhere more specific than the default route. A network can hand these out
// over DHCP or router advertisements to pull traffic out of a tunnel.
func bypassRoutes(own int) []netip.Prefix {
	var out []netip.Prefix
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rs, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: unix.RT_TABLE_MAIN}, netlink.RT_FILTER_TABLE)
		if err != nil {
			continue
		}
		for _, r := range rs {
			// Routes the kernel adds for its own addresses are not an attack.
			if isDefault(r) || r.LinkIndex == own || r.Protocol == unix.RTPROT_KERNEL || r.Type != unix.RTN_UNICAST {
				continue
			}
			ones, _ := r.Dst.Mask.Size()
			addr, ok := netip.AddrFromSlice(r.Dst.IP)
			if !ok {
				continue
			}
			p := netip.PrefixFrom(addr.Unmap(), ones)
			if isPublic(p) {
				out = append(out, p)
			}
		}
	}
	slices.SortFunc(out, func(x, y netip.Prefix) int { return x.Addr().Compare(y.Addr()) })
	return out
}
