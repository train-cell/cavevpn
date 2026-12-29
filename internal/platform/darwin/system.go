package darwin

import (
	"cmp"
	"crypto/ecdh"
	"encoding/hex"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// wire is the running tunnel.
type wire interface {
	index() int
	configure(t *platform.Tunnel, card int) error
	moveTo(card int) error
	dropStaged() error
	stats() (wireStats, error)
	close() error
}

type wireStats struct {
	own       []byte   // public key of this computer
	peers     [][]byte // public keys of the exits, of which there is one
	endpoint  netip.AddrPort
	rx, tx    uint64
	handshake time.Time
}

// parseStats takes only what is needed. The text also holds the private key, so
// it is never kept or logged. Only the public half of it is.
func parseStats(out string) wireStats {
	var s wireStats
	var sec, nsec int64
	for l := range strings.SplitSeq(out, "\n") {
		k, v, _ := strings.Cut(l, "=")
		switch k {
		case "private_key":
			if b, err := hex.DecodeString(v); err == nil {
				if k, err := ecdh.X25519().NewPrivateKey(b); err == nil {
					s.own = k.PublicKey().Bytes()
				}
			}
		case "public_key":
			b, _ := hex.DecodeString(v)
			s.peers = append(s.peers, b)
		case "endpoint":
			s.endpoint, _ = netip.ParseAddrPort(v)
		case "rx_bytes":
			s.rx, _ = strconv.ParseUint(v, 10, 64)
		case "tx_bytes":
			s.tx, _ = strconv.ParseUint(v, 10, 64)
		case "last_handshake_time_sec":
			sec, _ = strconv.ParseInt(v, 10, 64)
		case "last_handshake_time_nsec":
			nsec, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if sec != 0 {
		s.handshake = time.Unix(sec, nsec)
	}
	return s
}

// serviceID names our entry in the SystemConfiguration store. It is the mark by
// which a later process finds it.
const serviceID = "0F7E2C1A-6B1D-4C52-9A38-CAFE00000001"

const storeBase = "State:/Network/Service/" + serviceID

// dnsScript is read by scutil from standard input. The empty match domain means
// every name, and that alone puts our servers in place. With a tunnel the entry
// also has addresses, so that macOS knows which card it belongs to. It names no
// router, and macOS then never takes it as the primary network, whatever
// OverridePrimary says. That is wanted: the default route stays at the card that
// leads to the exit.
func dnsScript(servers []netip.Addr, addresses []netip.Prefix) string {
	var b strings.Builder
	b.WriteString("open\n")
	var v4 []string
	for _, a := range addresses {
		if a.Addr().Is4() {
			v4 = append(v4, a.Addr().String())
		}
	}
	if len(v4) > 0 {
		b.WriteString("d.init\n")
		fmt.Fprintf(&b, "d.add Addresses * %s\n", strings.Join(v4, " "))
		fmt.Fprintf(&b, "d.add SubnetMasks *%s\n", strings.Repeat(" 255.255.255.255", len(v4)))
		fmt.Fprintf(&b, "d.add InterfaceName %s\n", tunnelLink)
		b.WriteString("d.add OverridePrimary # 1\n")
		fmt.Fprintf(&b, "set %s/IPv4\n", storeBase)
	} else {
		fmt.Fprintf(&b, "remove %s/IPv4\n", storeBase)
	}
	b.WriteString("d.init\n")
	list := make([]string, len(servers))
	for i, s := range servers {
		list[i] = s.String()
	}
	fmt.Fprintf(&b, "d.add ServerAddresses * %s\n", strings.Join(list, " "))
	b.WriteString("d.add SupplementalMatchDomains * \"\"\n")
	b.WriteString("d.add ServiceName \"Cave VPN\"\n")
	fmt.Fprintf(&b, "set %s/DNS\nclose\nquit\n", storeBase)
	return b.String()
}

func dnsRemoveScript() string {
	return fmt.Sprintf("open\nremove %s/DNS\nremove %s/IPv4\nclose\nquit\n", storeBase, storeBase)
}

const dnsShowScript = "open\nshow " + storeBase + "/DNS\nclose\nquit\n"

// parseEntry reads the servers of one entry as scutil shows it. found is false
// when there is no such entry.
func parseEntry(out string) (servers []netip.Addr, found bool) {
	if !strings.Contains(out, "<dictionary>") {
		return nil, false
	}
	in := false
	for l := range strings.SplitSeq(out, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "ServerAddresses :"):
			in = true
		case l == "}":
			in = false
		case in:
			if _, v, ok := strings.Cut(l, " : "); ok {
				if a, err := netip.ParseAddr(v); err == nil {
					servers = append(servers, a)
				}
			}
		}
	}
	return servers, true
}

type resolver struct {
	servers []netip.Addr
	domain  string // empty for every name
	scoped  bool
	order   int // the lowest is asked first
}

// lastOrder is what macOS gives the servers of the network itself.
const lastOrder = 200000

// parseResolvers reads "scutil --dns".
func parseResolvers(out string) []resolver {
	var list []resolver
	scoped := false
	for l := range strings.SplitSeq(out, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "DNS configuration") {
			scoped = strings.Contains(l, "scoped")
			continue
		}
		if strings.HasPrefix(l, "resolver #") {
			list = append(list, resolver{scoped: scoped, order: lastOrder})
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok || len(list) == 0 {
			continue
		}
		r, k, v := &list[len(list)-1], strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case strings.HasPrefix(k, "nameserver["):
			if a, err := netip.ParseAddr(v); err == nil {
				r.servers = append(r.servers, a)
			}
		case k == "domain":
			r.domain = v
		case k == "order":
			if n, err := strconv.Atoi(v); err == nil {
				r.order = n
			}
		}
	}
	return list
}

// decidesAllNames checks that the resolver macOS asks first is ours. Its place in
// the list says little: what counts is the order it carries. When two have the
// same one, the first in the list counts. Resolvers for one domain, such as
// "local", do not matter here.
func decidesAllNames(list []resolver, want []netip.Addr) bool {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b resolver) int { return cmp.Compare(a.order, b.order) })
	for _, r := range list {
		if r.scoped || r.domain != "" || len(r.servers) == 0 {
			continue
		}
		for _, s := range r.servers {
			ours := false
			for _, w := range want {
				ours = ours || s == w
			}
			if !ours {
				return false
			}
		}
		return true
	}
	return false
}

// route is the answer of "route -n get".
type route struct {
	link    string
	gateway netip.Addr
}

func parseRoute(out string) route {
	var r route
	for l := range strings.SplitSeq(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ": ")
		if !ok {
			continue
		}
		switch k {
		case "interface":
			r.link = strings.TrimSpace(v)
		case "gateway":
			r.gateway, _ = netip.ParseAddr(strings.TrimSpace(v))
		}
	}
	return r
}

var macPattern = regexp.MustCompile(`\bat ([0-9a-f]{1,2}(?::[0-9a-f]{1,2}){5})\b`)

// tellsChange keeps out the messages that report no change. Every listener also
// gets a copy of the answers to questions, those of our own route command
// included, so an observer that took them for news would ask without end.
func tellsChange(msg []byte) bool {
	const kind = 3 // after the length and the version
	if len(msg) <= kind {
		return false
	}
	switch msg[kind] {
	case 0x4, 0x14, 0x5, 0x7, 0xb: // get, get2, losing, miss, resolve
		return false
	}
	return true
}

// parseNeighbor reads a hardware address from "arp -n" or "ndp -n" and gives it
// one spelling, because macOS leaves out leading zeros.
func parseNeighbor(out string) string {
	m := macPattern.FindStringSubmatch(strings.ToLower(out))
	if m == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range strings.Split(m[1], ":") {
		if len(p) == 1 {
			b.WriteByte('0')
		}
		b.WriteString(p)
	}
	if _, err := hex.DecodeString(b.String()); err != nil {
		return ""
	}
	return b.String()
}

// linkKind reads the type that "ifconfig -v" prints.
func linkKind(out string) string {
	for l := range strings.SplitSeq(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "type: "); ok {
			switch v {
			case "Wi-Fi":
				return "wifi"
			case "Ethernet":
				return "wired"
			}
		}
	}
	return "other"
}

// onBattery reads "pmset -g batt". A Mac without a battery has no answer.
func onBattery(out string) *bool {
	if !strings.Contains(out, "InternalBattery") {
		return nil
	}
	b := strings.Contains(out, "'Battery Power'")
	return &b
}

// addressArgs are the ifconfig calls that give the tunnel its addresses.
func addressArgs(addrs []netip.Prefix, mtu int) [][]string {
	out := [][]string{{tunnelLink, "mtu", strconv.Itoa(mtu)}}
	for _, p := range addrs {
		a := p.Addr().String()
		if p.Addr().Is4() {
			out = append(out, []string{tunnelLink, "inet", a, a, "netmask", "255.255.255.255", "alias"})
		} else {
			out = append(out, []string{tunnelLink, "inet6", a, "prefixlen", "128", "alias"})
		}
	}
	return append(out, []string{tunnelLink, "up"})
}

// tunnelRoutes are the ways into the tunnel. The default route of the network
// stays untouched and comes back by itself when the tunnel link disappears.
//
// macOS routes by prefix only, so a resolver whose address also fits the network
// around the computer needs a route of its own.
func tunnelRoutes(plan platform.Plan) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range plan.DNS.Servers {
		if plan.DNS.Manage && !s.IsLoopback() {
			out = append(out, netip.PrefixFrom(s, s.BitLen()))
		}
	}
	for _, p := range plan.Tunnel.AllowedIPs {
		out = append(out, pieces(p.Masked())...)
	}
	return out
}

// translated holds the IPv4 addresses that a network writes as IPv6 ones.
var translated = netip.MustParsePrefix("64:ff9b::/32")

// pieces splits a route that holds 0.0.0.0 or ::, so that none of the parts does.
//
// For a socket that is tied to a card macOS wants the default route of that card, and
// it looks for it by asking where 0.0.0.0 goes. With 0.0.0.0/1 in the table the answer
// is the tunnel. That is not the card, so the socket reaches nothing. The tunnel's own
// socket is tied to a card, and the check of the guard sends from another one.
//
// What is left out, 0.0.0.0/8 and most of ::/8, is no address of the Internet. The
// guard stops it like everything else outside the tunnel.
func pieces(p netip.Prefix) []netip.Prefix {
	none := netip.IPv4Unspecified()
	if p.Addr().Is6() {
		none = netip.IPv6Unspecified()
	}
	if !p.Contains(none) {
		return []netip.Prefix{p}
	}
	var out []netip.Prefix
	for bits := 8; bits > p.Bits(); bits-- { // 1.0.0.0/8, 2.0.0.0/7 and so on to 128.0.0.0/1
		b := none.AsSlice()
		b[0] = 1 << (8 - bits)
		a, _ := netip.AddrFromSlice(b)
		out = append(out, netip.PrefixFrom(a, bits))
	}
	if p.Contains(translated.Addr()) && p.Bits() < translated.Bits() {
		out = append(out, translated)
	}
	return out
}

// sample is an ordinary address inside a route.
func sample(p netip.Prefix) netip.Addr {
	if p.IsSingleIP() {
		return p.Addr()
	}
	return p.Addr().Next()
}

func routeArgs(verb string, p netip.Prefix) []string {
	fam := "-inet"
	if p.Addr().Is6() {
		fam = "-inet6"
	}
	return []string{"-n", verb, fam, p.String(), "-interface", tunnelLink}
}

// ownRoutes reads "netstat -rn" and finds the ways into the tunnel.
func ownRoutes(out string) (list []netip.Prefix) {
	for l := range strings.SplitSeq(out, "\n") {
		if f := strings.Fields(l); len(f) >= 4 && f[3] == tunnelLink {
			if p, ok := parseDestination(f[0]); ok {
				list = append(list, p)
			}
		}
	}
	return list
}

// otherRoute is one that leads neither into the tunnel nor to this computer.
type otherRoute struct {
	to    netip.Prefix
	flags string
}

// otherRoutes reads "netstat -rn", without the default routes.
func otherRoutes(out string) (list []otherRoute) {
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || f[0] == "default" || f[3] == tunnelLink || strings.HasPrefix(f[3], "lo") {
			continue
		}
		if p, ok := parseDestination(f[0]); ok {
			list = append(list, otherRoute{p, f[2]})
		}
	}
	return list
}

// bypassRoutes finds public destinations that go somewhere more specific than the
// tunnel. The guard blocks them.
func bypassRoutes(out string, exit netip.Addr) []netip.Prefix {
	var found []netip.Prefix
	for _, r := range otherRoutes(out) {
		if r.to.Bits() <= 1 || !isPublic(r.to.Addr()) || r.to.Addr() == exit {
			continue
		}
		if r.to.IsSingleIP() && strings.Contains(r.flags, "W") {
			continue // the kernel's own note about one host, not a route somebody set
		}
		found = append(found, r.to)
	}
	return found
}

// halfTaken reports whether somebody else already carries half of the addresses
// that the tunnel wants, as another VPN does. Our routes are more specific and would
// take the traffic away from it.
func halfTaken(out string, want []netip.Prefix) bool {
	return slices.ContainsFunc(otherRoutes(out), func(r otherRoute) bool {
		return r.to.Bits() == 1 && slices.ContainsFunc(want, func(p netip.Prefix) bool { return !p.IsSingleIP() && r.to.Overlaps(p) })
	})
}

// parseDestination understands the short forms of netstat, such as 10.8/16.
func parseDestination(s string) (netip.Prefix, bool) {
	addr, bits, cut := strings.Cut(strings.SplitN(s, "%", 2)[0], "/")
	if strings.Contains(addr, ":") {
		a, err := netip.ParseAddr(addr)
		if err != nil {
			return netip.Prefix{}, false
		}
		n := 128
		if cut {
			if n, err = strconv.Atoi(bits); err != nil {
				return netip.Prefix{}, false
			}
		}
		p := netip.PrefixFrom(a, n)
		return p, p.IsValid()
	}
	parts := strings.Split(addr, ".")
	n := 8 * len(parts)
	for len(parts) < 4 {
		parts = append(parts, "0")
	}
	a, err := netip.ParseAddr(strings.Join(parts, "."))
	if err != nil {
		return netip.Prefix{}, false
	}
	if cut {
		if n, err = strconv.Atoi(bits); err != nil {
			return netip.Prefix{}, false
		}
	}
	p := netip.PrefixFrom(a, n)
	return p, p.IsValid()
}

func isPublic(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLinkLocalUnicast()
}

// wifiSecured reads the "Security" line of "ipconfig getsummary".
func wifiSecured(out string) *bool {
	for l := range strings.SplitSeq(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), " : ")
		if !ok || k != "Security" {
			continue
		}
		v = strings.ToUpper(strings.TrimSpace(v))
		if v == "" {
			return nil
		}
		s := v != "NONE" && v != "OPEN"
		return &s
	}
	return nil
}
