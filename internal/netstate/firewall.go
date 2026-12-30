package netstate

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Private ranges a device may never reach through the tunnel. They hold the
// router, other machines at home and the metadata service of cloud providers.
var private4 = prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "224.0.0.0/3")
var private6 = prefixes("::/127", "64:ff9b:1::/48", "fc00::/7", "fe80::/10", "ff00::/8")

// Addresses that can be a neighbour on a home network.
var local4 = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16")
var local6 = prefixes("fc00::/7", "fe80::/10")

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// LocalTarget says whether one address may be opened for a group: a single
// private address outside the tunnel. A public address never qualifies, even
// when the local network claims it as its own.
func LocalTarget(h Host, a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && a.IsPrivate() && !a.Is4In6() && !h.Tunnel4.Contains(a) && !h.Tunnel6.Contains(a)
}

// View is everything needed to write the rules of one moment.
type View struct {
	Host   Host
	Policy Policy
	Peers  []Peer
	Exits  map[string]Exit
	// Closed lists profile slots that must not pass anything right now. Programs
	// are told so, which also ends the connections they have open.
	Closed []int
	// Paused lists slots that pass nothing for the moment in which the machine is
	// built. Nobody is told, so an open connection waits and then goes on.
	Paused []int
	// Held lists groups that stay without a path until the owner decides.
	Held []string
	// OnLink are the public ranges of the machine's own networks. Neighbours
	// there are as private as the ones on 192.168.
	OnLink []netip.Prefix
	// OnlyOwnForwarding is set when this machine did not forward anything before
	// the gateway came. It must not start carrying other people's packets.
	OnlyOwnForwarding bool
	// DaemonUID and ResolverUID limit what the project's own programs may send.
	DaemonUID, ResolverUID int
}

// Mark is the packet mark of a profile slot.
func Mark(slot int) uint32 { return markBase + uint32(slot) }

// RoutingTable is the table number of an exit slot. It only ever holds the way
// into that exit's namespace.
func RoutingTable(exitSlot int) int { return ruleBase + exitSlot }

// RulePriority orders the policy routing rules. CatchAll comes last and leads
// nowhere, so a device without a profile has no route at all.
func RulePriority(slot int) int { return ruleBase + slot }

// CatchAll is the priority and table of the rule that refuses the rest.
const CatchAll = ruleBase + 99

// Names of the parts of one exit slot.
func Namespace(slot int) string { return fmt.Sprintf("cavevpn-x%d", slot) }
func ExitLink(slot int) string  { return fmt.Sprintf("cavevpnx%d", slot) }
func OuterLink(slot int) string { return fmt.Sprintf("cavevpnr%d", slot) } // machine side
func InnerLink(slot int) string { return fmt.Sprintf("cavevpnn%d", slot) } // namespace side

// Counters that exist in every ruleset. They count refused packets, which are
// mostly ordinary background noise and never "attacks".
var Counters = []string{"drop_spoofed", "drop_neighbour", "drop_private", "drop_dns", "drop_closed", "drop_input", "drop_other"}

type writer struct{ strings.Builder }

func (w *writer) line(depth int, format string, a ...any) {
	for range depth {
		w.WriteString("  ")
	}
	fmt.Fprintf(w, format, a...)
	w.WriteByte('\n')
}

func (w *writer) chain(name, hook string, body func()) {
	w.line(1, "chain %s {", name)
	if hook != "" {
		w.line(2, "%s", hook)
	}
	body()
	w.line(1, "}")
}

func (w *writer) set(name, kind string, interval bool, elements []string) {
	w.line(1, "%s {", name)
	w.line(2, "%s", kind)
	if interval {
		w.line(2, "flags interval; auto-merge")
	}
	if len(elements) > 0 {
		w.line(2, "elements = { %s }", strings.Join(elements, ", "))
	}
	w.line(1, "}")
}

func quoted(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = `"` + n + `"`
	}
	return "{ " + strings.Join(q, ", ") + " }"
}

func family(list []netip.Prefix, v4 bool) []string {
	var out []string
	for _, p := range list {
		if p.Addr().Is4() == v4 {
			out = append(out, p.String())
		}
	}
	return out
}

// open starts a ruleset that replaces the previous one in a single step. There
// is no moment without rules.
func (w *writer) open() {
	w.line(0, "table inet %s", Table)
	w.line(0, "delete table inet %s", Table)
	w.line(0, "table inet %s {", Table)
	for _, c := range Counters {
		w.line(1, "counter %s { }", c)
	}
}

func (w *writer) refuse() {
	w.chain("refuse", "", func() {
		// An answer instead of silence, so programs fail at once.
		w.line(2, "meta l4proto tcp reject with tcp reset")
		w.line(2, "reject with icmpx type admin-prohibited")
	})
}

const neededICMP6 = "{ destination-unreachable, packet-too-big, time-exceeded, parameter-problem, nd-router-solicit, nd-router-advert, nd-neighbor-solicit, nd-neighbor-advert, mld-listener-query, mld-listener-report, mld2-listener-report }"
const neededICMP4 = "{ destination-unreachable, time-exceeded, parameter-problem }"

// Main writes the ruleset of the machine itself.
func (v View) Main() string {
	h, w := v.Host, &writer{}
	used := v.Policy.InUse()
	exits := v.exitsInUse(used)
	var outer []string
	for _, e := range exits {
		outer = append(outer, OuterLink(e.Slot))
	}
	inside := append([]string{"lo", TunnelLink}, outer...)

	w.open()

	var m4, m6 []string
	for _, p := range v.Peers {
		if mark, ok := v.PeerMark(p); ok {
			m4 = append(m4, fmt.Sprintf("%s : 0x%08x", p.Address4, mark))
			m6 = append(m6, fmt.Sprintf("%s : 0x%08x", p.Address6, mark))
		}
	}
	w.set("map peer4", "type ipv4_addr : mark", false, m4)
	w.set("map peer6", "type ipv6_addr : mark", false, m6)
	marks := func(slots []int) (out []string) {
		for _, s := range slots {
			out = append(out, fmt.Sprintf("0x%08x", Mark(s)))
		}
		return out
	}
	w.set("set closed", "type mark", false, marks(v.Closed))
	w.set("set paused", "type mark", false, marks(v.Paused))
	w.set("set private4", "type ipv4_addr", true, family(private4, true))
	w.set("set private6", "type ipv6_addr", true, family(private6, false))
	w.set("set onlink4", "type ipv4_addr", true, family(v.OnLink, true))
	w.set("set onlink6", "type ipv6_addr", true, family(v.OnLink, false))

	w.refuse()
	w.chain("gate", "", func() {
		w.line(2, "meta mark @paused counter name drop_closed drop")
		w.line(2, "meta mark @closed counter name drop_closed goto refuse")
	})

	w.chain("mark_in", "type filter hook prerouting priority mangle; policy accept;", func() {
		w.line(2, `iifname "%s" goto mark_device`, TunnelLink)
		// Nobody outside may pretend to be a device or address one.
		w.line(2, "iifname != %s ip saddr %s counter name drop_spoofed drop", quoted(inside), h.Tunnel4)
		w.line(2, "iifname != %s ip daddr %s counter name drop_spoofed drop", quoted(inside), h.Tunnel4)
		w.line(2, "iifname != %s ip6 saddr %s counter name drop_spoofed drop", quoted(inside), h.Tunnel6)
		w.line(2, "iifname != %s ip6 daddr %s counter name drop_spoofed drop", quoted(inside), h.Tunnel6)
		// The kernel asks whether an answer may arrive on the link it came in on.
		// It asks from the side of the device, where a packet without the mark of
		// a profile has no route at all.
		w.line(2, `iifname != { "lo", "%s" } ct direction reply meta mark set ct original ip saddr map @peer4`, TunnelLink)
		w.line(2, `iifname != { "lo", "%s" } ct direction reply meta mark set ct original ip6 saddr map @peer6`, TunnelLink)
	})
	w.chain("mark_device", "", func() {
		w.line(2, "ip saddr != %s counter name drop_spoofed drop", h.Tunnel4)
		w.line(2, "ip6 saddr != %s counter name drop_spoofed drop", h.Tunnel6)
		w.line(2, "meta mark set 0x0")
		w.line(2, "meta mark set ip saddr map @peer4")
		w.line(2, "meta mark set ip6 saddr map @peer6")
	})

	// Every device asks the same address. The answer comes from the resolver of
	// its own profile, so moving a device needs no change on the device.
	var r4, r6 []string
	for _, p := range used {
		r4 = append(r4, fmt.Sprintf("0x%08x : %s", Mark(p.Slot), h.Resolver4(p.Slot)))
		r6 = append(r6, fmt.Sprintf("0x%08x : %s", Mark(p.Slot), h.Resolver6(p.Slot)))
	}
	w.chain("to_resolver", "type nat hook prerouting priority dstnat; policy accept;", func() {
		if len(used) == 0 {
			return
		}
		w.line(2, `iifname "%s" ip daddr %s meta l4proto { tcp, udp } th dport 53 dnat ip to meta mark map { %s }`, TunnelLink, h.Gateway4(), strings.Join(r4, ", "))
		w.line(2, `iifname "%s" ip6 daddr %s meta l4proto { tcp, udp } th dport 53 dnat ip6 to meta mark map { %s }`, TunnelLink, h.Gateway6(), strings.Join(r6, ", "))
	})
	var direct []string
	for _, p := range used {
		if p.Mode == ModeHome || p.Mode == ModeServer {
			direct = append(direct, fmt.Sprintf("0x%08x", Mark(p.Slot)))
		}
	}
	w.chain("share_address", "type nat hook postrouting priority srcnat; policy accept;", func() {
		if len(direct) == 0 {
			return
		}
		out := v.directOut()
		w.line(2, "oifname %s meta mark { %s } ip saddr %s masquerade", quoted(out), strings.Join(direct, ", "), h.Tunnel4)
		w.line(2, "oifname %s meta mark { %s } ip6 saddr %s masquerade", quoted(out), strings.Join(direct, ", "), h.Tunnel6)
	})

	v.input(w, used, outer)
	v.forward(w, used, outer)
	v.output(w)
	w.line(0, "}")
	return w.String()
}

// directOut lists where traffic without an exit may leave. The local network
// is there only for the narrow rules the owner added.
func (v View) directOut() []string {
	out := []string{v.Host.WANIface}
	if v.Host.LANIface != "" && v.Host.LANIface != v.Host.WANIface {
		out = append(out, v.Host.LANIface)
	}
	return out
}

func (v View) exitsInUse(used []Profile) []Exit {
	var out []Exit
	for _, p := range used {
		if p.Mode != ModeExit {
			continue
		}
		e, ok := v.Exits[p.ExitID]
		if ok && !slices.ContainsFunc(out, func(x Exit) bool { return x.ID == e.ID }) {
			out = append(out, e)
		}
	}
	return out
}

// PeerMark returns the mark of a device's profile. A waiting device has none,
// and neither has a device of a group that is held.
func (v View) PeerMark(p Peer) (uint32, bool) {
	if p.State != PeerActive || slices.Contains(v.Held, v.Policy.GroupOf(p)) {
		return 0, false
	}
	pr := v.Policy.ProfileOf(p)
	if pr == nil {
		return 0, false
	}
	return Mark(pr.Slot), true
}

func (v View) input(w *writer, used []Profile, outer []string) {
	h := v.Host
	policy := "accept"
	if h.Dedicated {
		policy = "drop"
	}
	w.chain("from_device", "", func() {
		if h.Role == RoleGateway {
			w.line(2, "ip daddr %s meta l4proto { tcp, udp } th dport %d accept", h.Gateway4(), SelfPort)
			w.line(2, "ip6 daddr %s meta l4proto { tcp, udp } th dport %d accept", h.Gateway6(), SelfPort)
		}
		w.line(2, "meta mark 0x0 counter name drop_other drop")
		w.line(2, "jump gate")
		for _, p := range used {
			if p.Mode == ModeExit {
				continue
			}
			w.line(2, "meta mark 0x%08x ip daddr %s meta l4proto { tcp, udp } th dport 53 accept", Mark(p.Slot), h.Resolver4(p.Slot))
			w.line(2, "meta mark 0x%08x ip6 daddr %s meta l4proto { tcp, udp } th dport 53 accept", Mark(p.Slot), h.Resolver6(p.Slot))
		}
		w.line(2, "icmp type { destination-unreachable, time-exceeded, parameter-problem } accept")
		w.line(2, "icmpv6 type { destination-unreachable, packet-too-big, time-exceeded, parameter-problem } accept")
		w.line(2, "ip daddr %s icmp type echo-request limit rate 20/second accept", h.Gateway4())
		w.line(2, "ip6 daddr %s icmpv6 type echo-request limit rate 20/second accept", h.Gateway6())
		w.line(2, "counter name drop_input drop")
	})
	w.chain("wireguard", "", func() {
		// Only the start of a conversation is limited, never a running stream.
		w.line(2, "ct state new limit rate over 200/second burst 400 packets counter name drop_input drop")
		if h.Role == RoleExit {
			w.line(2, "accept")
			return
		}
		w.line(2, `iifname "%s" ip saddr { %s } accept`, h.LANIface, strings.Join(family(local4, true), ", "))
		w.line(2, `iifname "%s" ip6 saddr { %s } accept`, h.LANIface, strings.Join(family(local6, false), ", "))
		w.line(2, "counter name drop_input drop")
	})
	w.chain("reach_machine", "type filter hook input priority filter; policy "+policy+";", func() {
		w.line(2, `iifname "lo" accept`)
		w.line(2, `iifname "%s" goto from_device`, TunnelLink)
		if len(outer) > 0 {
			w.line(2, "iifname %s ct state established,related accept", quoted(outer))
			w.line(2, "iifname %s icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } accept", quoted(outer))
			w.line(2, "iifname %s counter name drop_input drop", quoted(outer))
		}
		w.line(2, "udp dport %d goto wireguard", h.ListenPort)
		if !h.Dedicated {
			return
		}
		w.line(2, "ct state established,related accept")
		w.line(2, "ct state invalid counter name drop_input drop")
		for _, p := range h.Management {
			if h.Role == RoleExit {
				w.line(2, "%s dport %d accept", p.Protocol, p.Port)
				continue
			}
			w.line(2, `iifname "%s" ip saddr { %s } %s dport %d accept`, h.LANIface, strings.Join(family(local4, true), ", "), p.Protocol, p.Port)
			w.line(2, `iifname "%s" ip6 saddr { %s } %s dport %d accept`, h.LANIface, strings.Join(family(local6, false), ", "), p.Protocol, p.Port)
		}
		for _, p := range h.KeepOpen {
			w.line(2, "%s dport %d accept", p.Protocol, p.Port)
		}
		w.line(2, "icmp type %s accept", neededICMP4)
		w.line(2, "icmpv6 type %s accept", neededICMP6)
		w.line(2, "icmp type echo-request limit rate 10/second accept")
		w.line(2, "icmpv6 type echo-request limit rate 10/second accept")
		w.line(2, "udp sport 67 udp dport 68 accept")
		w.line(2, "ip6 saddr fe80::/10 udp sport 547 udp dport 546 accept")
		w.line(2, "counter name drop_input drop")
	})
}

func (v View) forward(w *writer, used []Profile, outer []string) {
	h := v.Host
	for _, p := range used {
		w.chain(fmt.Sprintf("leave_%d", p.Slot), "", func() { v.leave(w, p) })
		w.chain(fmt.Sprintf("return_%d", p.Slot), "", func() {
			switch p.Mode {
			case ModeHome, ModeServer:
				w.line(2, "iifname %s accept", quoted(v.directOut()))
			case ModeExit:
				w.line(2, `iifname "%s" accept`, OuterLink(v.Exits[p.ExitID].Slot))
			}
			w.line(2, "counter name drop_other drop")
		})
	}
	verdicts := func(chain string) string {
		var out []string
		for _, p := range used {
			out = append(out, fmt.Sprintf("0x%08x : goto %s_%d", Mark(p.Slot), chain, p.Slot))
		}
		return strings.Join(out, ", ")
	}
	w.chain("device_out", "", func() {
		w.line(2, "ct state invalid counter name drop_other drop")
		w.line(2, `oifname "%s" counter name drop_neighbour goto refuse`, TunnelLink)
		w.line(2, "jump gate")
		w.line(2, "tcp flags syn tcp option maxseg size set rt mtu")
		if len(used) > 0 {
			w.line(2, "meta mark vmap { %s }", verdicts("leave"))
		}
		w.line(2, "counter name drop_other drop")
	})
	w.chain("device_in", "", func() {
		// Only answers. The way they came back is checked per profile.
		w.line(2, "ct state != { established, related } counter name drop_other drop")
		w.line(2, "tcp flags syn tcp option maxseg size set rt mtu")
		w.line(2, "meta mark set 0x0")
		w.line(2, "meta mark set ip daddr map @peer4")
		w.line(2, "meta mark set ip6 daddr map @peer6")
		// Not the gate of device_out. A reset goes to whoever sent the packet, so
		// here it would go to the website, and over the line of the house.
		w.line(2, "meta mark @paused counter name drop_closed drop")
		w.line(2, "meta mark @closed counter name drop_closed drop")
		if len(used) > 0 {
			w.line(2, "meta mark vmap { %s }", verdicts("return"))
		}
		w.line(2, "counter name drop_other drop")
	})
	policy := "accept"
	if h.Dedicated || v.OnlyOwnForwarding {
		policy = "drop"
	}
	w.chain("pass_through", "type filter hook forward priority filter; policy "+policy+";", func() {
		w.line(2, `iifname "%s" goto device_out`, TunnelLink)
		w.line(2, `oifname "%s" goto device_in`, TunnelLink)
		if len(outer) > 0 {
			w.line(2, "iifname %s counter name drop_other drop", quoted(outer))
			w.line(2, "oifname %s counter name drop_other drop", quoted(outer))
		}
	})
}

func (v View) leave(w *writer, p Profile) {
	h := v.Host
	switch p.Mode {
	case ModeDNSOnly:
		w.line(2, "counter name drop_other goto refuse")
		return
	case ModeHome, ModeServer:
		for _, r := range v.Policy.Rules {
			g := v.Policy.GroupByID(r.GroupID)
			if g == nil || g.ProfileID != p.ID {
				continue
			}
			from4, from6 := v.groupMembers(r.GroupID)
			src, fam := from4, "ip"
			if r.Destination.Is6() {
				src, fam = from6, "ip6"
			}
			if len(src) == 0 {
				continue
			}
			w.line(2, `%s saddr { %s } %s daddr %s %s dport %d accept comment "rule %s"`, fam, strings.Join(src, ", "), fam, r.Destination, r.Service.Protocol, r.Service.Port, r.ID)
		}
		v.refusePrivate(w, p.Mode)
		w.line(2, `oifname "%s" accept`, h.WANIface)
	case ModeExit:
		e := v.Exits[p.ExitID]
		w.line(2, `oifname != "%s" counter name drop_other goto refuse`, OuterLink(e.Slot))
		w.line(2, "ip daddr %s meta l4proto { tcp, udp } th dport 53 accept", h.Resolver4(p.Slot))
		w.line(2, "ip6 daddr %s meta l4proto { tcp, udp } th dport 53 accept", h.Resolver6(p.Slot))
		if !e.HasV4() {
			w.line(2, "meta nfproto ipv4 counter name drop_other goto refuse")
		}
		if !e.HasV6() {
			w.line(2, "meta nfproto ipv6 counter name drop_other goto refuse")
		}
		v.refusePrivate(w, p.Mode)
		w.line(2, "accept")
	}
	w.line(2, "counter name drop_other goto refuse")
}

func (v View) refusePrivate(w *writer, mode Mode) {
	w.line(2, "ip daddr @private4 counter name drop_private goto refuse")
	w.line(2, "ip6 daddr @private6 counter name drop_private goto refuse")
	w.line(2, "ip daddr @onlink4 counter name drop_private goto refuse")
	w.line(2, "ip6 daddr @onlink6 counter name drop_private goto refuse")
	// Names go through the filter or not at all. Lookups hidden inside HTTPS
	// cannot be told apart from browsing and still pass. An exit server only
	// serves the owner's own computers and gateways. They filter names before
	// they ask, and their encrypted lookups come this way.
	ports := "{ 53, 853 }"
	if mode == ModeServer {
		ports = "53"
	}
	w.line(2, "meta l4proto { tcp, udp } th dport %s counter name drop_dns goto refuse", ports)
}

func (v View) groupMembers(group string) (v4, v6 []string) {
	for _, p := range v.Peers {
		if p.State == PeerActive && v.Policy.GroupOf(p) == group {
			v4 = append(v4, p.Address4.String())
			v6 = append(v6, p.Address6.String())
		}
	}
	return v4, v6
}

func (v View) output(w *writer) {
	up := v.Upstream()
	w.chain("resolver_out", "", func() {
		w.line(2, `oifname { "lo", "%s" } accept`, TunnelLink)
		v.allowUpstream(w, up.Servers, "")
		w.line(2, "counter name drop_other drop")
	})
	w.chain("own_programs", "type filter hook output priority filter; policy accept;", func() {
		// An encrypted packet still belongs to the program that wrote the one
		// inside it. The kernel holds this port, so no program can send from it.
		w.line(2, `oifname != "%s" udp sport %d accept`, TunnelLink, v.Host.ListenPort)
		// The project's own programs get no more network than they need.
		if v.DaemonUID > 0 {
			w.line(2, `meta skuid %d oifname != { "lo", "%s" } counter name drop_other drop`, v.DaemonUID, TunnelLink)
		}
		w.line(2, "meta skuid %d jump resolver_out", v.ResolverUID)
		w.line(2, `oifname "%s" ct state != { established, related } counter name drop_other drop`, TunnelLink)
	})
}

func (v View) allowUpstream(w *writer, servers []netip.AddrPort, link string) {
	where := ""
	if link != "" {
		where = fmt.Sprintf(`oifname "%s" `, link)
	}
	for _, s := range servers {
		fam := "ip"
		if s.Addr().Is6() {
			fam = "ip6"
		}
		w.line(2, "%s%s daddr %s tcp dport %d accept", where, fam, s.Addr(), s.Port())
	}
}

// Upstream is the resolver in force: the one from the policy, or the one from
// the console. A custom one keeps its files, which only the console can set.
func (v View) Upstream() Upstream {
	if v.Policy.Upstream != nil && v.Policy.Upstream.ProviderID != v.Host.Upstream.ProviderID {
		return *v.Policy.Upstream
	}
	return v.Host.Upstream
}

// Namespace writes the ruleset inside one exit's namespace. The only way out
// of it is the exit tunnel itself.
func (v View) Namespace(e Exit) string {
	h, w := v.Host, &writer{}
	in, out := InnerLink(e.Slot), ExitLink(e.Slot)
	w.open()
	w.set("set private4", "type ipv4_addr", true, family(private4, true))
	w.set("set private6", "type ipv6_addr", true, family(private6, false))
	w.refuse()
	w.chain("reach_namespace", "type filter hook input priority filter; policy drop;", func() {
		w.line(2, `iifname "lo" accept`)
		w.line(2, "ct state established,related accept")
		for _, p := range v.Policy.InUse() {
			if p.Mode != ModeExit || p.ExitID != e.ID {
				continue
			}
			w.line(2, `iifname "%s" ip saddr %s ip daddr %s meta l4proto { tcp, udp } th dport 53 accept`, in, h.Tunnel4, h.Resolver4(p.Slot))
			w.line(2, `iifname "%s" ip6 saddr %s ip6 daddr %s meta l4proto { tcp, udp } th dport 53 accept`, in, h.Tunnel6, h.Resolver6(p.Slot))
		}
		w.line(2, `iifname "%s" icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } accept`, in)
		w.line(2, "counter name drop_input drop")
	})
	w.chain("pass_through", "type filter hook forward priority filter; policy drop;", func() {
		w.line(2, "ct state invalid counter name drop_other drop")
		w.line(2, "tcp flags syn tcp option maxseg size set rt mtu")
		w.line(2, "ip daddr @private4 iifname \"%s\" counter name drop_private goto refuse", in)
		w.line(2, "ip6 daddr @private6 iifname \"%s\" counter name drop_private goto refuse", in)
		if e.HasV4() {
			w.line(2, `iifname "%s" oifname "%s" ip saddr %s accept`, in, out, h.Tunnel4)
		}
		if e.HasV6() {
			w.line(2, `iifname "%s" oifname "%s" ip6 saddr %s accept`, in, out, h.Tunnel6)
		}
		w.line(2, `iifname "%s" oifname "%s" ct state established,related accept`, out, in)
		w.line(2, "counter name drop_other drop")
	})
	w.chain("leave_namespace", "type filter hook output priority filter; policy drop;", func() {
		w.line(2, `oifname "lo" accept`)
		w.line(2, `oifname "%s" ct state established,related accept`, in)
		w.line(2, `oifname "%s" icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } accept`, in)
		w.line(2, "meta skuid %d jump resolver_out", v.ResolverUID)
		w.line(2, `oifname "%s" accept`, out)
		w.line(2, "counter name drop_other drop")
	})
	w.chain("resolver_out", "", func() {
		v.allowUpstream(w, v.Upstream().Servers, out)
		w.line(2, "counter name drop_other drop")
	})
	w.chain("share_address", "type nat hook postrouting priority srcnat; policy accept;", func() {
		w.line(2, `oifname "%s" masquerade`, out)
	})
	w.line(0, "}")
	return w.String()
}

// Pause returns v as it is while the machine is built: no device passes
// anything until the end.
func (v View) Pause() View {
	v.Closed, v.Paused = nil, nil
	for _, p := range v.Policy.InUse() {
		v.Paused = append(v.Paused, p.Slot)
	}
	return v
}
