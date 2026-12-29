package linux

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

// Addresses reserved for documentation. Nothing answers there, so a test packet
// that got out by mistake would tell nobody anything.
var (
	probe4 = netip.MustParseAddr("192.0.2.1")
	probe6 = netip.MustParseAddr("2001:db8::1")
	// samples are looked up in the routing tables only. No packet is sent.
	samples = []netip.Addr{
		probe4, netip.MustParseAddr("198.51.100.1"), netip.MustParseAddr("203.0.113.1"),
		probe6, netip.MustParseAddr("2001:db8:ffff::1"),
	}
)

type probeResult int

const (
	probeNoWay   probeResult = iota // this network has no route, so nothing was proved
	probeBlocked                    // the firewall refused the packet
	probeOpen                       // the packet left
)

// probe tries to send one packet around the tunnel. It carries the tunnel's own
// mark, so it takes the uplink like a leak would, and only the firewall can stop
// it. dnsOnly guards are tested on the DNS port.
func (a *Adapter) probe(blocksAll bool) (v4, v6 probeResult) {
	up := findUplink()
	port := uint16(9)
	if !blocksAll {
		port = 53
	}
	if up.v4 {
		v4 = sendProbe(netip.AddrPortFrom(probe4, port))
	}
	if up.v6 {
		v6 = sendProbe(netip.AddrPortFrom(probe6, port))
	}
	a.stateMu.Lock()
	for _, r := range []probeResult{v4, v6} {
		if r == probeBlocked {
			a.state.probes++
		}
	}
	a.stateMu.Unlock()
	return v4, v6
}

func sendProbe(to netip.AddrPort) probeResult {
	fam, sa := unix.AF_INET, unix.Sockaddr(&unix.SockaddrInet4{Port: int(to.Port()), Addr: v4bytes(to.Addr())})
	if to.Addr().Is6() {
		fam, sa = unix.AF_INET6, &unix.SockaddrInet6{Port: int(to.Port()), Addr: to.Addr().As16()}
	}
	fd, err := unix.Socket(fam, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return probeNoWay
	}
	defer unix.Close(fd)
	if unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK, transportMark) != nil {
		return probeNoWay
	}
	switch err = unix.Sendto(fd, []byte{0}, 0, sa); {
	case err == nil:
		return probeOpen
	case errors.Is(err, unix.EPERM):
		return probeBlocked
	}
	return probeNoWay
}

// Verify observes the running system. Every finding comes from the kernel, from
// the resolver's own state or from an answer through the tunnel.
func (a *Adapter) Verify(ctx context.Context, p platform.Plan) (platform.Verification, error) {
	var v platform.Verification
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return v, err
	}
	f, _ := a.factsNow(ctx, false)
	v.Block = a.checkBlock(p)

	if p.Tunnel == nil {
		none := finding("unsupported", ReasonNotApplicable)
		v.Tunnel, v.Route, v.EgressV4, v.EgressV6 = none, none, none, none
		managed := a.dnsManaged(ctx, p, dnsLink)
		v.DNS = checkDNS(managed, a.askAll(ctx, p.DNS.Servers))
		a.remember(v)
		return v, ctx.Err()
	}

	l, err := ownLink(tunnelLink)
	if err != nil || l == nil || l.Attrs().Flags&unix.IFF_UP == 0 {
		down := finding("fail", ReasonLinkDown)
		v.Tunnel, v.Route, v.DNS, v.EgressV4, v.EgressV6 = down, down, down, down, down
		a.remember(v)
		return v, nil
	}
	// Ask the resolver and wait for the handshake at the same time: the question
	// itself starts the handshake.
	var answers map[netip.Addr]bool
	var managed platform.Finding
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); answers = a.askAll(ctx, p.DNS.Servers) }()
	go func() { defer wg.Done(); managed = a.dnsManaged(ctx, p, tunnelLink) }()
	v.Tunnel = a.waitHandshake(ctx, l.Attrs().Index, p.Tunnel)
	wg.Wait()

	v.Route = a.checkRoute(p, l.Attrs().Index, f)
	v.DNS = checkDNS(managed, answers)
	v.EgressV4 = a.checkFamily(p, l.Attrs().Index, false, f, v.Tunnel, answers)
	v.EgressV6 = a.checkFamily(p, l.Attrs().Index, true, f, v.Tunnel, answers)
	a.remember(v)
	return v, ctx.Err()
}

func finding(status, reason string) platform.Finding {
	return platform.Finding{Status: status, ReasonCode: reason, CheckedAt: time.Now()}
}

func (a *Adapter) remember(v platform.Verification) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.state.checks = map[string]platform.Finding{
		"tunnel": v.Tunnel, "route": v.Route, "dns": v.DNS, "block": v.Block,
		"egressV4": v.EgressV4, "egressV6": v.EgressV6,
	}
}

func (a *Adapter) checkBlock(p platform.Plan) platform.Finding {
	want := policy.BuildGuard(p, time.Now())
	if want.Empty() {
		return finding("unsupported", ReasonNotApplicable)
	}
	live, err := readGuard()
	if err != nil {
		return finding("unknown", ReasonGuardMissing)
	}
	a.stateMu.Lock()
	expect := a.state.guard.Digest
	a.stateMu.Unlock()
	if expect == "" {
		expect = readNoted(a.o.RunDir).Digest
	}
	switch {
	case !live.Exists:
		return finding("fail", ReasonGuardMissing)
	case !live.Ours, live.Digest != expect, live.Blocks != want.Block:
		return finding("fail", ReasonGuardChanged)
	}
	v4, v6 := a.probe(want.Block)
	switch {
	case v4 == probeOpen || v6 == probeOpen:
		return finding("fail", ReasonGuardIneffect)
	case v4 == probeNoWay && v6 == probeNoWay:
		// Without any network a silent line proves nothing about the guard.
		return finding("unknown", ReasonFlowNotObserved)
	}
	return finding("pass", "")
}

// rejectAfter is when WireGuard itself stops using a session.
const rejectAfter = 180 * time.Second

func (a *Adapter) waitHandshake(ctx context.Context, link int, t *platform.Tunnel) platform.Finding {
	began := time.Now()
	wait := time.Millisecond
	for {
		d, err := a.device()
		if err != nil {
			return finding("fail", ReasonLinkDown)
		}
		if !sameTunnel(d, t) {
			return finding("fail", ReasonLinkChanged)
		}
		s, err := onlyPeer(d)
		if err != nil {
			return finding("fail", ReasonLinkDown)
		}
		if !s.handshake.IsZero() && time.Since(s.handshake) < rejectAfter {
			return finding("pass", "")
		}
		if time.Since(began) > handshakeTime {
			return finding("fail", ReasonNoHandshake)
		}
		if wait == time.Millisecond {
			kick(link, t.Addresses)
		}
		select {
		case <-ctx.Done():
			return finding(unanswered(ctx.Err(), time.Since(began)), ReasonNoHandshake)
		case <-time.After(wait):
			wait = min(wait*2, 50*time.Millisecond)
		}
	}
}

// kick sends one packet into the tunnel, which makes the kernel start the
// handshake now instead of when the first program needs it.
func kick(link int, addrs []netip.Prefix) {
	to := probe4
	if !slices.ContainsFunc(addrs, func(p netip.Prefix) bool { return p.Addr().Is4() }) {
		to = probe6
	}
	conn, err := dialOn(link, netip.AddrPortFrom(to, 9))
	if err == nil {
		_, _ = conn.Write([]byte{0})
		_ = conn.Close()
	}
}

func dialOn(link int, to netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var e error
		if err := c.Control(func(fd uintptr) {
			e = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BINDTOIFINDEX, link)
		}); err != nil {
			return err
		}
		return e
	}}
	return d.Dial("udp", to.String())
}

func (a *Adapter) checkRoute(p platform.Plan, link int, f Facts) platform.Finding {
	if _, n, err := rulesNow(); err != nil || n == 0 {
		return finding("fail", ReasonRouteOutside)
	}
	hostile := bypassRoutes(link)
	ask := slices.Clone(samples)
	for _, h := range hostile {
		ask = append(ask, h.Addr().Next())
	}
	for _, s := range ask {
		if s.Is6() && !f.IPv6 {
			continue
		}
		out, _, err := routeTo(s, 0, 0)
		if err == nil && out != link {
			return finding("fail", ReasonRouteOutside)
		}
		if err != nil && carries(p.Tunnel.AllowedIPs, s) {
			return finding("fail", ReasonRouteOutside)
		}
	}
	if len(hostile) > 0 {
		// The kernel still sends everything into the tunnel. In strict mode the
		// firewall proves the rest. Otherwise say that this network is trying.
		if p.Strict {
			return finding("pass", ReasonBypassRoute)
		}
		return finding("unknown", ReasonBypassRoute)
	}
	return finding("pass", "")
}

func carries(allowed []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(allowed, func(p netip.Prefix) bool { return p.Contains(a) })
}

func (a *Adapter) checkFamily(p platform.Plan, link int, v6 bool, f Facts, tunnel platform.Finding, answers map[netip.Addr]bool) platform.Finding {
	hasAddr := slices.ContainsFunc(p.Tunnel.Addresses, func(x netip.Prefix) bool { return x.Addr().Is6() == v6 })
	if !hasAddr || !policy.CoversFamily(p.Tunnel.AllowedIPs, v6) || v6 && !f.IPv6 {
		// The exit does not carry this family. It must be closed, not open.
		for _, s := range samples {
			if s.Is6() != v6 || v6 && !f.IPv6 {
				continue
			}
			if out, _, err := routeTo(s, 0, 0); err == nil && out != link {
				return finding("fail", ReasonRouteOutside)
			}
		}
		return finding("unsupported", ReasonFamilyBlocked)
	}
	if tunnel.Status != "pass" {
		return finding(tunnel.Status, tunnel.ReasonCode)
	}
	for _, s := range samples {
		if s.Is6() != v6 {
			continue
		}
		if out, _, err := routeTo(s, 0, 0); err != nil || out != link {
			return finding("fail", ReasonRouteOutside)
		}
	}
	for s, ok := range answers {
		if ok && s.Is6() == v6 && !s.IsLoopback() {
			return finding("pass", "")
		}
	}
	// The packets go into the tunnel. Whether the exit carries them on is not
	// known, and has to be said.
	return finding("pass", ReasonNoAnswer)
}

// dnsManaged looks where this computer sends its names. It does not wait for an
// answer to one: a silent server takes all the time there is, and then nobody
// could say any more whether the system asks the right one.
func (a *Adapter) dnsManaged(ctx context.Context, p platform.Plan, link string) platform.Finding {
	if !p.DNS.Manage {
		return finding("unsupported", ReasonNotApplicable)
	}
	l, err := ownLink(link)
	if err != nil || l == nil {
		return finding("fail", ReasonDNSNotManaged)
	}
	have, only, err := a.dnsServers(ctx, l)
	if err != nil {
		return finding("unknown", ReasonDNSNotManaged)
	}
	for _, s := range p.DNS.Servers {
		if !slices.Contains(have, s) {
			return finding("fail", ReasonDNSNotManaged)
		}
	}
	if !only {
		return finding("fail", ReasonDNSNotManaged)
	}
	return finding("pass", "")
}

func checkDNS(managed platform.Finding, answers map[netip.Addr]bool) platform.Finding {
	if managed.Status != "pass" {
		return managed
	}
	for _, ok := range answers {
		if ok {
			return finding("pass", "")
		}
	}
	return finding("fail", ReasonDNSUnavailable)
}

// dnsServers returns what the system resolver uses for our link, and whether
// every name goes there.
func (a *Adapter) dnsServers(ctx context.Context, l netlink.Link) ([]netip.Addr, bool, error) {
	// When NetworkManager hands DNS to resolved, resolved knows what is in use.
	if f, _ := a.factsNow(ctx, false); a.nmOwns(ctx, l.Attrs().Name) && f.NMDNSMode != "systemd-resolved" {
		ours, others, err := a.nmDNSServers(ctx, l.Attrs().Name)
		return ours, len(ours) > 0 && !others, err
	}
	s, all, _, err := a.resolvedState(ctx, l.Attrs().Index)
	return s, all, err
}

// lateAnswer is how long the other servers get after the first reply. Waiting
// for a silent one would leave no time for the checks that follow.
const lateAnswer = time.Second

// askAll sends one question to every resolver. The name is reserved, so a
// working one answers and nobody learns anything. The first reply is not the
// end, because an answer over IPv4 says nothing about IPv6.
func (a *Adapter) askAll(ctx context.Context, servers []netip.Addr) map[netip.Addr]bool {
	type reply struct {
		from netip.Addr
		ok   bool
	}
	replies := make(chan reply, len(servers))
	for _, s := range servers {
		go func() { replies <- reply{s, ask(ctx, s)} }()
	}
	out := make(map[netip.Addr]bool, len(servers))
	var late <-chan time.Time
	for range servers {
		select {
		case <-late:
			return out
		case r := <-replies:
			out[r.from] = r.ok
			if r.ok && late == nil {
				late = time.After(lateAnswer)
			}
		}
	}
	return out
}

func ask(ctx context.Context, server netip.Addr) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := net.Dial("udp", netip.AddrPortFrom(server, 53).String())
	if err != nil {
		return false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	q := dnsQuestion("cavevpn-check.invalid")
	buf := make([]byte, 1500)
	for try := 0; ctx.Err() == nil; try++ {
		if _, err := conn.Write(q); err != nil {
			// A refused connection means the resolver is not running yet.
			if !errors.Is(err, unix.ECONNREFUSED) {
				return false
			}
		}
		until := time.Now().Add(min(time.Duration(try+1)*500*time.Millisecond, 2*time.Second))
		for {
			_ = conn.SetReadDeadline(until)
			if ctx.Err() != nil {
				return false
			}
			n, err := conn.Read(buf)
			if errors.Is(err, unix.ECONNREFUSED) {
				time.Sleep(20 * time.Millisecond)
				break
			}
			if err != nil {
				break
			}
			if n >= 12 && buf[0] == q[0] && buf[1] == q[1] && buf[2]&0x80 != 0 {
				code := buf[3] & 0x0f
				return code == 0 || code == 3 // an answer, or "no such name"
			}
		}
	}
	return false
}

func dnsQuestion(name string) []byte {
	q := make([]byte, 12, 64)
	_, _ = rand.Read(q[:2])
	q[2] = 1 // recursion desired
	binary.BigEndian.PutUint16(q[4:], 1)
	for start, i := 0, 0; i <= len(name); i++ {
		if i == len(name) || name[i] == '.' {
			q = append(q, byte(i-start))
			q = append(q, name[start:i]...)
			start = i + 1
		}
	}
	return append(q, 0, 0, 1, 0, 1)
}

func v4bytes(a netip.Addr) (b [4]byte) {
	if a.Is4() {
		b = a.As4()
	}
	return b
}
