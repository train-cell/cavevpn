package linux

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

const (
	// settle groups the burst of kernel messages that one change produces.
	settle = 150 * time.Millisecond
	// quietCheck is how often a tunnel is checked for one-way traffic. Nothing
	// announces a dead exit, so this is the only timer, and it only runs while
	// there is a tunnel.
	quietCheck = 20 * time.Second

	nfnlgrpNFTables = 7
)

type observer struct {
	a    *Adapter
	out  chan platform.Event
	done <-chan struct{}
	key  []byte

	network  string // signature of the last network reported
	power    *bool
	tunnelUp bool
	lastRx   uint64
	lastTx   uint64
	silent   int
	router   netip.Addr // the gateway whose hardware address was asked for
	repaired time.Time
	leadsOut atomic.Int64 // number of the card with the router
}

// Observe streams system changes until ctx ends. It sleeps in the kernel and
// wakes only when something changed.
func (a *Adapter) Observe(ctx context.Context) (<-chan platform.Event, error) {
	key, err := local.NetworkKey(filepath.Join(a.o.StateDir, keyFile))
	if err != nil {
		return nil, fail(err)
	}
	sock, err := subscribeRouting()
	if err != nil {
		return nil, fail(err)
	}
	near, err := subscribeNeighbours()
	if err != nil {
		_ = sock.Close()
		return nil, fail(err)
	}
	rules, err := subscribeFirewall()
	if err != nil {
		_, _ = sock.Close(), near.Close()
		return nil, fail(err)
	}
	power, perr := subscribeUevents() // absent in containers

	o := &observer{a: a, out: make(chan platform.Event, 16), done: ctx.Done(), key: key}
	routing, firewall, uevents, neighbours := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
	go pump(sock, routing, nil)
	go pump(near, neighbours, o.besideRouter)
	go pump(rules, firewall, notOurs)
	if perr == nil {
		go pump(power, uevents, func(b []byte) bool { return bytes.Contains(b, []byte("SUBSYSTEM=power_supply")) })
	}
	// The bus may be silent or away, now or later. The rest does not wait for it.
	type subscription struct {
		signals <-chan *dbus.Signal
		stop    func()
	}
	var signals <-chan *dbus.Signal
	stopSignals, subscribed := func() {}, make(chan subscription, 1) // never more than one is on its way
	subscribe := func() {
		s, stop := a.watchBus(ctx)
		subscribed <- subscription{s, stop}
	}
	go subscribe()

	if l, err := ownLink(tunnelLink); err == nil && l != nil {
		o.tunnelUp = l.Attrs().Flags&unix.IFF_UP != 0
		if o.tunnelUp { // made by an earlier process
			a.wantTunnel(true)
		}
	}
	o.power = readPower()
	o.reportNetwork(true)

	go func() {
		defer close(o.out)
		defer func() {
			_, _, _ = sock.Close(), near.Close(), rules.Close()
			if perr == nil {
				_ = power.Close()
			}
			stopSignals()
		}()
		later := time.NewTimer(time.Hour)
		later.Stop()
		moved := false
		bus := time.NewTimer(busAgain)
		bus.Stop()
		quiet := time.NewTimer(quietCheck)
		if !o.tunnelUp {
			quiet.Stop()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-routing:
				// A lost tunnel is reported at once, the rest once it settled.
				o.a.followInside() // a network that is no longer inside is closed first
				o.checkTunnelLink(quiet)
				o.checkRouting()
				moved = true
				later.Reset(settle)
			case <-neighbours:
				later.Reset(settle)
			case <-later.C:
				if moved { // the last message may have been one too early
					moved = false
					o.a.followInside()
				}
				o.checkRouting()
				o.reportNetwork(false)
			case <-firewall:
				o.checkGuard()
			case <-uevents:
				o.checkPower()
			case <-quiet.C:
				if o.tunnelUp {
					o.checkSilence()
					quiet.Reset(quietCheck)
				}
			case s, ok := <-signals:
				if !ok { // the bus went away; the kernel sources go on
					stopSignals()
					signals, stopSignals = nil, func() {}
					bus.Reset(busAgain)
					continue
				}
				o.busSignal(s, later)
			case <-bus.C:
				go subscribe()
			case s := <-subscribed:
				if signals, stopSignals = s.signals, s.stop; signals == nil {
					bus.Reset(busAgain)
				}
			}
		}
	}()
	return o.out, nil
}

func (o *observer) send(k platform.EventKind, n platform.NetworkInfo) {
	select {
	case o.out <- platform.Event{Kind: k, Network: n, At: time.Now()}:
	case <-o.done:
	}
}

func (o *observer) checkTunnelLink(quiet *time.Timer) {
	l, err := netlink.LinkByName(tunnelLink)
	up := err == nil && l.Attrs().Flags&unix.IFF_UP != 0
	switch {
	case up && !o.tunnelUp:
		o.silent, o.lastRx, o.lastTx = 0, 0, 0
		quiet.Reset(quietCheck)
	case !up && o.tunnelUp:
		quiet.Stop()
		o.tunnelUp = false
		if o.a.tunnelWanted() {
			o.send(platform.EventTunnelLost, o.networkInfo())
		}
		return
	}
	o.tunnelUp = up
}

// checkSilence notices an exit that stopped answering. Traffic that only goes
// one way for two checks is something WireGuard itself would already be trying
// to repair with new handshakes.
func (o *observer) checkSilence() {
	s, err := o.a.peer()
	if err != nil {
		return
	}
	sentOnly := s.tx > o.lastTx && s.rx == o.lastRx && o.lastTx != 0
	o.lastRx, o.lastTx = s.rx, s.tx
	if !sentOnly {
		o.silent = 0
		return
	}
	if o.silent++; o.silent == 2 {
		o.send(platform.EventTunnelLost, o.networkInfo())
	}
}

// checkGuard repairs the guard when something else removed or changed it. Many
// firewall tools flush every table, and waiting for a decision would leave the
// computer open in the meantime.
func (o *observer) checkGuard() {
	if o.a.repairGuard() {
		o.send(platform.EventGuardTampered, o.networkInfo())
	}
}

func (a *Adapter) repairGuard() (tampered bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stateMu.Lock()
	plan, opts, want, leases := a.state.plan, a.state.opts, a.state.guard, a.state.leases
	a.stateMu.Unlock()
	if plan == nil {
		return false
	}
	live, err := readGuard()
	if err != nil {
		return false
	}
	if live.Exists && !live.Ours {
		return true // the name was taken over, and that is not ours to remove
	}
	if live.Digest == want.Digest && !slices.ContainsFunc(live.Leases, func(l string) bool { return !slices.Contains(leases, l) }) {
		return false
	}
	now := time.Now()
	if fixed, _, err := putGuard(a.o.RunDir, policy.BuildGuard(*plan, now, opts.Endpoints...), opts, now); err == nil {
		_ = dropWaiting()
		a.rememberGuard(plan, opts, fixed)
	}
	return true
}

// checkRouting repairs routes and rules. If something keeps removing them, the
// repair waits in between, so the two never spin against each other.
func (o *observer) checkRouting() {
	if time.Since(o.repaired) < settle/2 {
		return // the closing timer looks again
	}
	if o.a.repairRouting() {
		o.repaired = time.Now()
		o.send(platform.EventNetworkChanged, o.networkInfo())
	}
}

func (o *observer) checkPower() {
	now := readPower()
	if (now == nil) == (o.power == nil) && (now == nil || *now == *o.power) {
		return
	}
	o.power = now
	o.send(platform.EventPowerChanged, o.networkInfo())
}

func (o *observer) reportNetwork(first bool) {
	n := o.networkInfo()
	up := findUplink()
	sig := fmt.Sprint(n.ID, n.Kind, up.index, up.gateway, up.v4, up.v6, up.mtu, uplinkAddresses(up), boolText(n.CaptivePortal))
	if !first && sig == o.network {
		return
	}
	o.network = sig
	o.send(platform.EventNetworkChanged, n)
}

func boolText(b *bool) string {
	if b == nil {
		return "?"
	}
	return fmt.Sprint(*b)
}

func uplinkAddresses(u uplink) string {
	l, err := netlink.LinkByIndex(u.index)
	if err != nil {
		return ""
	}
	addrs, err := netlink.AddrList(l, netlink.FAMILY_ALL)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, a := range addrs {
		// In IPv4 the "temporary" bit means "secondary", which is a real change.
		skip := unix.IFA_F_TENTATIVE | unix.IFA_F_DEPRECATED
		if a.IP.To4() == nil {
			skip |= unix.IFA_F_TEMPORARY
		}
		if a.Flags&skip == 0 {
			b.WriteString(a.IPNet.String())
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func (o *observer) networkInfo() platform.NetworkInfo {
	n := platform.NetworkInfo{Kind: "other", OnBattery: o.power}
	up := findUplink()
	o.leadsOut.Store(int64(up.index))
	if up.index == 0 {
		return n
	}
	n.Kind = linkKind(up.name)
	if n.Kind == "wifi" {
		n.Label, n.Secured = wifiNetwork(up.index)
	}
	n.CaptivePortal = o.a.captivePortal()
	router := routerMAC(up)
	if router == "" && up.gateway.IsValid() && o.router != up.gateway {
		// Ask the kernel to find the router. Its answer arrives as a neighbour
		// message and leads back here.
		o.router = up.gateway
		askNeighbor(up)
	}
	n.ID = local.NetworkID(o.key, n.Kind, n.Label, router)
	return n
}

func linkKind(name string) string {
	base := filepath.Join("/sys/class/net", name)
	if fileExists(filepath.Join(base, "phy80211")) || fileExists(filepath.Join(base, "wireless")) {
		return "wifi"
	}
	if readTrim(filepath.Join(base, "type")) == "1" { // Ethernet
		return "wired"
	}
	return "other"
}

func routerMAC(up uplink) string {
	if !up.gateway.IsValid() {
		return ""
	}
	fam := netlink.FAMILY_V4
	if up.gateway.Is6() {
		fam = netlink.FAMILY_V6
	}
	ns, err := netlink.NeighList(up.index, fam)
	if err != nil {
		return ""
	}
	for _, n := range ns {
		if ad, ok := netip.AddrFromSlice(n.IP); ok && ad.Unmap() == up.gateway && n.State&(unix.NUD_FAILED|unix.NUD_INCOMPLETE) == 0 {
			return mac(n.HardwareAddr)
		}
	}
	return ""
}

func askNeighbor(up uplink) {
	n := &netlink.Neigh{LinkIndex: up.index, IP: net.IP(up.gateway.AsSlice()), Flags: netlink.NTF_USE, State: unix.NUD_NONE}
	if up.gateway.Is6() {
		n.Family = netlink.FAMILY_V6
	} else {
		n.Family = netlink.FAMILY_V4
	}
	_ = netlink.NeighAdd(n)
}

func readPower() *bool {
	entries, err := os.ReadDir("/sys/class/power_supply")
	if err != nil {
		return nil
	}
	var ps []powerSupply
	for _, e := range entries {
		d := filepath.Join("/sys/class/power_supply", e.Name())
		ps = append(ps, powerSupply{kind: readTrim(filepath.Join(d, "type")), online: readTrim(filepath.Join(d, "online")), scope: readTrim(filepath.Join(d, "scope"))})
	}
	return onBattery(ps)
}

// captivePortal uses NetworkManager's own connectivity state. Nothing here
// contacts a server to find out.
func (a *Adapter) captivePortal() *bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	c, err := a.system(ctx)
	if err != nil || !hasOwner(ctx, c, nmName) {
		return nil
	}
	st, err := property[uint32](ctx, c.Object(nmName, nmPath), nmName, "Connectivity")
	if err != nil {
		return nil
	}
	return signInPage(st)
}

// signInPage reads the connectivity of NetworkManager. Behind a closed guard its
// own question gets no answer either, and then it does not know about a page.
func signInPage(connectivity uint32) *bool {
	const portal, full = 2, 4
	b := connectivity == portal
	if !b && connectivity != full {
		return nil
	}
	return &b
}

func (o *observer) busSignal(s *dbus.Signal, later *time.Timer) {
	switch s.Name {
	case logindName + ".Manager.PrepareForSleep":
		if len(s.Body) == 1 {
			if going, _ := s.Body[0].(bool); going {
				o.send(platform.EventSuspend, o.networkInfo())
			} else {
				o.router = netip.Addr{}
				o.send(platform.EventResume, o.networkInfo())
				later.Reset(settle)
			}
		}
	case "org.freedesktop.DBus.Properties.PropertiesChanged":
		if len(s.Body) < 2 {
			return
		}
		iface, _ := s.Body[0].(string)
		props, _ := s.Body[1].(map[string]dbus.Variant)
		switch iface {
		case logindName + ".Seat":
			if _, ok := props["ActiveSession"]; ok {
				o.send(platform.EventUserSwitched, o.networkInfo())
			}
		case nmName:
			if _, ok := props["Connectivity"]; ok {
				later.Reset(settle)
			}
		}
	}
}

// busAgain is how long a computer without a bus is left alone.
const busAgain = 30 * time.Second

// watchBus subscribes to signals and filters them by their real sender, so no
// other program on the bus can pretend that the computer woke up.
func (a *Adapter) watchBus(ctx context.Context) (<-chan *dbus.Signal, func()) {
	none := func() {}
	c, err := connectBus(ctx)
	if err != nil {
		return nil, none
	}
	ctx, cancel := context.WithTimeout(ctx, busLimit)
	defer cancel()
	for _, m := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(logindName), dbus.WithMatchInterface(logindName + ".Manager"), dbus.WithMatchMember("PrepareForSleep")},
		{dbus.WithMatchSender(logindName), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"), dbus.WithMatchPathNamespace(logindPath + "/seat")},
		{dbus.WithMatchSender(nmName), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"), dbus.WithMatchObjectPath(nmPath)},
	} {
		if c.AddMatchSignalContext(ctx, m...) != nil {
			_ = c.Close()
			return nil, none
		}
	}
	ch := make(chan *dbus.Signal, 32)
	c.Signal(ch)
	return ch, func() { _ = c.Close() }
}

// netlinkSocket is a plain multicast listener.
type netlinkSocket struct{ f *os.File }

func (s netlinkSocket) Close() error { return s.f.Close() }

func listen(proto int, groups ...int) (netlinkSocket, error) {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, proto)
	if err != nil {
		return netlinkSocket{}, err
	}
	sa := &unix.SockaddrNetlink{Family: unix.AF_NETLINK}
	if proto == unix.NETLINK_KOBJECT_UEVENT {
		sa.Groups = 1
	}
	if err := unix.Bind(fd, sa); err != nil {
		_ = unix.Close(fd)
		return netlinkSocket{}, err
	}
	for _, g := range groups {
		if err := unix.SetsockoptInt(fd, unix.SOL_NETLINK, unix.NETLINK_ADD_MEMBERSHIP, g); err != nil {
			_ = unix.Close(fd)
			return netlinkSocket{}, err
		}
	}
	return netlinkSocket{os.NewFile(uintptr(fd), "netlink")}, nil
}

func subscribeRouting() (netlinkSocket, error) {
	return listen(unix.NETLINK_ROUTE, unix.RTNLGRP_LINK, unix.RTNLGRP_IPV4_IFADDR,
		unix.RTNLGRP_IPV6_IFADDR, unix.RTNLGRP_IPV4_ROUTE, unix.RTNLGRP_IPV6_ROUTE,
		unix.RTNLGRP_IPV4_RULE, unix.RTNLGRP_IPV6_RULE)
}

// subscribeNeighbours is kept apart. It only matters for the address of the
// router, and with containers around it is never quiet for long.
func subscribeNeighbours() (netlinkSocket, error) {
	return listen(unix.NETLINK_ROUTE, unix.RTNLGRP_NEIGH)
}

// besideRouter skips neighbours on every card but the one that leads out.
func (o *observer) besideRouter(b []byte) bool {
	msgs, err := unixParse(b)
	return err != nil || slices.ContainsFunc(msgs, func(m syscall.NetlinkMessage) bool {
		const family, card = 0, 4 // in struct ndmsg
		return len(m.Data) >= card+4 && m.Data[family] != unix.AF_BRIDGE &&
			int64(int32(binary.NativeEndian.Uint32(m.Data[card:]))) == o.leadsOut.Load()
	})
}

func subscribeFirewall() (netlinkSocket, error) {
	return listen(unix.NETLINK_NETFILTER, nfnlgrpNFTables)
}

func subscribeUevents() (netlinkSocket, error) { return listen(unix.NETLINK_KOBJECT_UEVENT) }

// pump turns kernel messages into one pending wake-up. The reader blocks in the
// Go runtime's poller, so an idle system costs nothing.
func pump(s netlinkSocket, wake chan<- struct{}, want func([]byte) bool) {
	buf := make([]byte, 64<<10)
	for {
		n, err := s.f.Read(buf)
		if err != nil {
			if n == 0 && isOverflow(err) {
				// Messages were lost, so look at everything once.
				select {
				case wake <- struct{}{}:
				default:
				}
				continue
			}
			return
		}
		if want != nil && !want(buf[:n]) {
			continue
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func isOverflow(err error) bool {
	pe, ok := err.(*os.PathError)
	return ok && pe.Err == unix.ENOBUFS
}

// notOurs skips the messages about our own firewall transactions.
func notOurs(b []byte) bool {
	pid := uint32(os.Getpid())
	msgs, err := unixParse(b)
	if err != nil {
		return true
	}
	const newGen = unix.NFNL_SUBSYS_NFTABLES<<8 | unix.NFT_MSG_NEWGEN
	for _, m := range msgs {
		if m.Header.Type == newGen && len(m.Data) > 4 {
			return genPID(m.Data[4:]) != pid
		}
	}
	return false // the closing message of the transaction decides
}
