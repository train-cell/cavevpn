//go:build linux

package nethelper

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// handshakeLimit is when WireGuard itself gives up on a session.
const handshakeLimit = 180 * time.Second

func pass(at time.Time) Finding                { return Finding{Status: "pass", At: at} }
func failed(code string, at time.Time) Finding { return Finding{Status: "fail", Code: code, At: at} }

// where runs f in the place the profile's resolver lives in.
func (l *Linux) where(v netstate.View, p netstate.Profile, f func() error) error {
	if p.Mode == netstate.ModeExit {
		return inNamespace(v.Exits[p.ExitID].Slot, f)
	}
	return f()
}

type answer struct {
	code      dnsmessage.RCode
	addrs     []netip.Addr
	validated bool
	records   int
	refused   bool // there was an answer, and its signatures were false
}

// ask sends one question to the profile's own resolver.
func (l *Linux) ask(ctx context.Context, v netstate.View, p netstate.Profile, name string, kind dnsmessage.Type) (answer, error) {
	var c net.Conn
	if err := l.where(v, p, func() error {
		var err error
		// Opened on this thread, so the socket belongs to the right namespace.
		c, err = net.DialUDP("udp4", nil, &net.UDPAddr{IP: l.host.Resolver4(p.Slot).AsSlice(), Port: 53})
		return err
	}); err != nil {
		return answer{}, err
	}
	defer c.Close()
	until := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(until) {
		until = d
	}
	_ = c.SetDeadline(until)

	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return answer{}, err
	}
	n, err := dnsmessage.NewName(strings.TrimSuffix(name, ".") + ".")
	if err != nil {
		return answer{}, err
	}
	q := dnsmessage.Question{Name: n, Type: kind, Class: dnsmessage.ClassINET}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true, AuthenticData: true})
	var more dnsmessage.ResourceHeader // asks for the reason of a failure as well
	if err := errors.Join(b.StartQuestions(), b.Question(q), b.StartAdditionals(), more.SetEDNS0(1232, 0, false), b.OPTResource(more, dnsmessage.OPTResource{})); err != nil {
		return answer{}, err
	}
	msg, err := b.Finish()
	if err != nil {
		return answer{}, err
	}
	buf := make([]byte, 4096)
	for {
		if _, err := c.Write(msg); err != nil {
			return answer{}, err
		}
		size, err := c.Read(buf)
		if err != nil {
			return answer{}, err
		}
		var ps dnsmessage.Parser
		h, err := ps.Start(buf[:size])
		if err != nil || h.ID != binary.BigEndian.Uint16(id[:]) {
			continue
		}
		if err := ps.SkipAllQuestions(); err != nil {
			return answer{}, err
		}
		list, err := ps.AllAnswers()
		if err != nil {
			return answer{}, err
		}
		out := answer{code: h.RCode, validated: h.AuthenticData, records: len(list)}
		for _, r := range list {
			if a, ok := r.Body.(*dnsmessage.AResource); ok {
				out.addrs = append(out.addrs, netip.AddrFrom4(a.A))
			}
		}
		if ps.SkipAllAuthorities() == nil {
			if rest, err := ps.AllAdditionals(); err == nil {
				out.refused = h.RCode == dnsmessage.RCodeServerFailure && slices.ContainsFunc(rest, falseSignatures)
			}
		}
		return out, nil
	}
}

// checkName asks for a name that only an own zone answers. A machine with much
// to do may be late once, which is no reason to cut anybody off.
func (l *Linux) checkName(ctx context.Context, v netstate.View, p netstate.Profile, name string) bool {
	a, err := l.ask(ctx, v, p, name, dnsmessage.TypeA)
	if err != nil {
		a, err = l.ask(ctx, v, p, name, dnsmessage.TypeA)
	}
	return err == nil && len(a.addrs) == 1 && a.addrs[0] == netstate.CheckAddress
}

// Probe tests a profile the way a device uses it: the resolver answers, each
// filter is in force, names are validated and the kernel would send packets
// out of the intended door only.
func (l *Linux) Probe(ctx context.Context, v netstate.View, p netstate.Profile) Health {
	now := time.Now().UTC()
	h := Health{Tunnel: Finding{Status: "unsupported"}}

	h.Resolver, h.Filters = failed("DNS_UNAVAILABLE", now), Finding{Status: "unknown"}
	if l.checkName(ctx, v, p, netstate.AllowedCheck) {
		h.Resolver, h.Filters = pass(now), pass(now)
		for _, z := range p.Zones() {
			if !l.checkName(ctx, v, p, netstate.FilterCheck(z)) {
				h.Filters = failed("DNS_UNAVAILABLE", now)
			}
		}
	}

	var said proof
	h.Upstream = Finding{Status: "unknown", At: now}
	if h.Resolver.Status == "pass" {
		// The root's own record is signed and says nothing about anybody. It is
		// removed from the cache first, so the answer proves a working path now.
		_, _ = l.command(p.Slot, "flush_type . SOA")
		begin := time.Now()
		said = askProvider(func() (bool, bool, error) {
			a, err := l.ask(ctx, v, p, ".", dnsmessage.TypeSOA)
			return a.records > 0 || a.refused, a.validated, err
		}, func() func() bool {
			if p.Mode != netstate.ModeExit {
				return nil
			}
			return l.knock(ctx, v, v.Exits[p.ExitID])
		})
		switch {
		case !said.answered:
			h.Upstream = failed("DNS_UNAVAILABLE", now)
		case !said.validated:
			h.Upstream = failed("DNS_UNAVAILABLE", now)
			if p.Mode == netstate.ModeExit {
				// Names are answered without proof. That is wrong, not only silent.
				h.Resolver = failed("DNS_UNAVAILABLE", now)
			}
		default:
			h.Upstream = pass(now)
			h.UpstreamMs = float64(time.Since(begin).Microseconds()) / 1000
		}
	}

	if p.Mode == netstate.ModeExit {
		// The resolver's only way out is the second tunnel, so its answer is
		// also proof of the tunnel. When the provider is silent, any packet that
		// comes back through the tunnel proves it too. Without either, a recent
		// handshake only says that it worked a while ago.
		e := v.Exits[p.ExitID]
		h.Tunnel = failed("NO_SAFE_EXIT", now)
		if said.answered {
			l.signs.forget(e.ID)
		}
		if said.answered || said.alive {
			h.Tunnel = pass(now)
		} else if peer, err := l.exitPeer(e); err == nil && now.Sub(peer.LastHandshakeTime) < handshakeLimit {
			h.Tunnel = Finding{Status: "unknown", Code: "TIMEOUT", At: now}
		}
	}
	h.IPv4, h.IPv6, h.Route = l.doors(v, p, now)
	return h
}

// knock puts one question into the second tunnel. It goes to the exit's own
// resolver, asks for a name every resolver knows by itself, and so says nothing
// about anybody. The function it returns waits a moment and says whether
// anything came back. See signs for what counts. It is nil when nothing was sent.
func (l *Linux) knock(ctx context.Context, v netstate.View, e netstate.Exit) func() bool {
	before, err := l.exitPeer(e)
	if err != nil {
		return nil
	}
	var to netip.Addr
	for _, a := range e.DNS {
		if !to.IsValid() && (a.Is4() && e.HasV4() || a.Is6() && e.HasV6()) {
			to = a
		}
	}
	for _, s := range v.Upstream().Servers {
		// Nobody has to answer there. WireGuard confirms the packet anyway.
		if a := s.Addr(); !to.IsValid() && (a.Is4() && e.HasV4() || a.Is6() && e.HasV6()) {
			to = a
		}
	}
	question := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("localhost."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	raw, err := question.Pack()
	if err != nil || !to.IsValid() {
		return nil
	}
	var c net.Conn
	if err := inNamespace(e.Slot, func() (err error) {
		c, err = net.DialUDP("udp", nil, &net.UDPAddr{IP: to.AsSlice(), Port: 53})
		return err
	}); err != nil {
		return nil
	}
	if _, err := c.Write(raw); err != nil {
		c.Close()
		return nil
	}
	return func() bool {
		defer c.Close() // open until here, so that the answer finds somebody
		for until := time.Now().Add(time.Second); ; {
			after, err := l.exitPeer(e)
			if err != nil {
				return false
			}
			if after.ReceiveBytes > before.ReceiveBytes || time.Now().After(until) || ctx.Err() != nil {
				return l.signs.heard(e.ID, uint64(before.ReceiveBytes), uint64(after.ReceiveBytes), time.Now())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func (l *Linux) exitPeer(e netstate.Exit) (wgtypes.Peer, error) {
	var peer wgtypes.Peer
	err := inNamespace(e.Slot, func() error {
		c, err := wgctrl.New()
		if err != nil {
			return err
		}
		defer c.Close()
		dev, err := c.Device(netstate.ExitLink(e.Slot))
		if err != nil {
			return err
		}
		if len(dev.Peers) != 1 {
			return errors.New("second tunnel has no peer")
		}
		peer = dev.Peers[0]
		return nil
	})
	return peer, err
}

// Addresses nobody owns, only used to ask the kernel for its decision.
var (
	somewhere4 = net.IPv4(198, 18, 0, 1)
	somewhere6 = net.ParseIP("2001:2::1")
)

// doors asks the kernel where a packet of a device with this profile would go.
func (l *Linux) doors(v netstate.View, p netstate.Profile, now time.Time) (v4, v6, route Finding) {
	out := l.host.WANIface
	carries4, carries6 := true, true
	var e netstate.Exit
	if p.Mode == netstate.ModeExit {
		e = v.Exits[p.ExitID]
		out, carries4, carries6 = netstate.OuterLink(e.Slot), e.HasV4(), e.HasV6()
	}
	if p.Mode == netstate.ModeDNSOnly {
		out = ""
	}
	src4, src6, _ := l.host.Device(l.host.DeviceSlots() - 1)
	route = pass(now)
	one := func(dst net.IP, src netip.Addr, carries bool) Finding {
		door, err := leavesBy(dst, src, netstate.Mark(p.Slot), netstate.TunnelLink)
		switch {
		case p.Mode == netstate.ModeExit && !carries, p.Mode == netstate.ModeDNSOnly:
			if door != "" {
				route = failed("INTERNAL", now)
				return failed("INTERNAL", now)
			}
			return Finding{Status: "unsupported", At: now}
		case door == "" && p.Mode != netstate.ModeExit:
			return Finding{Status: "unsupported", At: now} // this connection has no such family
		case err != nil || door != out:
			route = failed("INTERNAL", now)
			return failed("INTERNAL", now)
		}
		return pass(now)
	}
	v4, v6 = one(somewhere4, src4.Addr(), carries4), one(somewhere6, src6.Addr(), carries6)
	// A device without a profile must have no way at all.
	if door, _ := leavesBy(somewhere4, src4.Addr(), 0, netstate.TunnelLink); door != "" {
		route = failed("INTERNAL", now)
	}
	if p.Mode == netstate.ModeExit && route.Status == "pass" {
		// And inside the namespace the tunnel is the only door.
		if err := inNamespace(e.Slot, func() error {
			for _, f := range []struct {
				dst net.IP
				src netip.Addr
				on  bool
			}{{somewhere4, src4.Addr(), carries4}, {somewhere6, src6.Addr(), carries6}} {
				want := ""
				if f.on {
					want = netstate.ExitLink(e.Slot)
				}
				if door, _ := leavesBy(f.dst, f.src, 0, netstate.InnerLink(e.Slot)); door != want {
					return errors.New("another door is open")
				}
			}
			return nil
		}); err != nil {
			route = failed("INTERNAL", now)
		}
	}
	if v4.Status != "pass" && v6.Status != "pass" && p.Mode != netstate.ModeDNSOnly {
		route = failed("INTERNAL", now)
	}
	return v4, v6, route
}

// leavesBy returns the link the kernel would use, or nothing when it refuses.
func leavesBy(dst net.IP, src netip.Addr, mark uint32, in string) (string, error) {
	list, err := netlink.RouteGetWithOptions(dst, &netlink.RouteGetOptions{Iif: in, SrcAddr: src.AsSlice(), Mark: mark})
	if err != nil {
		if errors.Is(err, unix.EHOSTUNREACH) || errors.Is(err, unix.ENETUNREACH) || errors.Is(err, unix.EACCES) {
			return "", nil
		}
		return "", err
	}
	if len(list) == 0 || list[0].LinkIndex == 0 || list[0].Type == unix.RTN_UNREACHABLE {
		return "", nil
	}
	link, err := netlink.LinkByIndex(list[0].LinkIndex)
	if err != nil {
		return "", err
	}
	if link.Attrs().Name == "lo" {
		return "", nil // how the kernel spells "unreachable" for IPv6
	}
	return link.Attrs().Name, nil
}

// ExitAddress asks the owner's service through the exit, per family.
func (l *Linux) ExitAddress(ctx context.Context, v netstate.View, e netstate.Exit, target string) (ExitIP, error) {
	u, err := url.Parse(target)
	if err != nil {
		return ExitIP{}, err
	}
	var p *netstate.Profile
	for _, used := range v.Policy.InUse() {
		if used.ExitID == e.ID {
			p = &used
			break
		}
	}
	if p == nil {
		return ExitIP{}, errors.New("no profile uses the exit")
	}
	out := ExitIP{ObservedAt: time.Now().UTC()}
	one := func(v6, carried bool) (netip.Addr, string) {
		if !carried {
			return netip.Addr{}, "PROFILE_UNSUPPORTED"
		}
		a, err := l.fetchAddress(ctx, v, *p, e, u, v6)
		if err != nil {
			return netip.Addr{}, "VERIFIER_UNREACHABLE"
		}
		return a, ""
	}
	out.V4, out.Code4 = one(false, e.HasV4())
	out.V6, out.Code6 = one(true, e.HasV6())
	return out, nil
}

func (l *Linux) fetchAddress(ctx context.Context, v netstate.View, p netstate.Profile, e netstate.Exit, u *url.URL, v6 bool) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	network := "4"
	server := l.host.Resolver4(p.Slot)
	if v6 {
		network = "6"
	}
	inside := func(ctx context.Context, proto, addr string) (net.Conn, error) {
		var c net.Conn
		err := inNamespace(e.Slot, func() error {
			var err error
			c, err = (&net.Dialer{}).DialContext(ctx, proto, addr)
			return err
		})
		return c, err
	}
	names := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return inside(ctx, "udp4", netip.AddrPortFrom(server, 53).String())
	}}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true, Proxy: nil, ForceAttemptHTTP2: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				list, err := names.LookupNetIP(ctx, "ip"+network, host)
				if err != nil {
					return nil, err
				}
				if len(list) == 0 {
					return nil, errors.New("no address")
				}
				return inside(ctx, "tcp"+network, net.JoinHostPort(list[0].Unmap().String(), port))
			},
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("Accept", "application/json, text/plain")
	res, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil {
		return netip.Addr{}, err
	}
	if res.StatusCode != http.StatusOK {
		return netip.Addr{}, errors.New("unexpected status")
	}
	return readAddress(body, v6)
}

// readAddress accepts {"ip": "..."} or the bare address, and nothing private.
func readAddress(body []byte, v6 bool) (netip.Addr, error) {
	text := strings.TrimSpace(string(body))
	var j struct {
		IP string `json:"ip"`
	}
	if strings.HasPrefix(text, "{") && json.Unmarshal(body, &j) == nil {
		text = j.IP
	}
	a, err := netip.ParseAddr(text)
	if err != nil {
		return a, errors.New("the service did not answer with an address")
	}
	a = a.Unmap()
	if a.Is6() != v6 || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
		return netip.Addr{}, errors.New("the service did not answer with a public address of the family")
	}
	return a, nil
}

// Observe reads devices, counters and use of the machine from the kernel.
func (l *Linux) Observe(_ context.Context, v netstate.View, st *Status) error {
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	known := map[string]string{}
	for _, p := range v.Peers {
		known[p.PublicKey] = p.ID
	}
	seen := map[string]PeerStatus{}
	if dev, err := c.Device(netstate.TunnelLink); err == nil {
		if link, err := netlink.LinkByName(netstate.TunnelLink); err == nil {
			st.TunnelUp = link.Attrs().RawFlags&unix.IFF_UP != 0
		}
		for _, p := range dev.Peers {
			id, ok := known[p.PublicKey.String()]
			if !ok {
				st.Unknown++
				continue
			}
			seen[id] = PeerStatus{ID: id, InKernel: true, LastHandshake: p.LastHandshakeTime, Rx: uint64(p.ReceiveBytes), Tx: uint64(p.TransmitBytes)}
		}
	}
	st.Peers = make([]PeerStatus, 0, len(v.Peers))
	for _, p := range v.Peers {
		s, ok := seen[p.ID]
		if !ok {
			s = PeerStatus{ID: p.ID}
		}
		st.Peers = append(st.Peers, s)
	}
	if st.Drops == nil {
		return nil // the caller only wants to know who is there
	}
	now := l.counters()
	l.mu.Lock()
	for _, k := range netstate.Counters {
		st.Drops[k] = l.dropped[k] + now[k]
	}
	l.mu.Unlock()
	for _, p := range v.Policy.InUse() {
		st.Resolvers = append(st.Resolvers, l.resolverStats(p))
	}
	st.CPUSeconds, st.MemoryBytes = usage()
	return nil
}

// usage reads what all parts of the gateway used together. They share one
// slice, so the numbers include the resolvers.
func usage() (cpu float64, memory uint64) {
	const slice = "/sys/fs/cgroup/cavevpn.slice"
	if b, err := os.ReadFile(filepath.Join(slice, "cpu.stat")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
				n, _ := strconv.ParseFloat(v, 64)
				cpu = n / 1e6
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(slice, "memory.current")); err == nil {
		memory, _ = strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	}
	return cpu, memory
}
