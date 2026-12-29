package linux

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/netip"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/train-cell/cavevpn/internal/platform"
)

const (
	resolvedName      = "org.freedesktop.resolve1"
	resolvedPath      = "/org/freedesktop/resolve1"
	resolvedIface     = resolvedName + ".Manager"
	resolvedLinkIface = resolvedName + ".Link"

	nmName  = "org.freedesktop.NetworkManager"
	nmPath  = "/org/freedesktop/NetworkManager"
	nmConn  = nmName + ".Settings.Connection"
	nmDev   = nmName + ".Device"
	nmAct   = nmName + ".Connection.Active"
	nmDNSIf = nmName + ".DnsManager"

	systemdName = "org.freedesktop.systemd1"
	systemdPath = "/org/freedesktop/systemd1"
	logindName  = "org.freedesktop.login1"
	logindPath  = "/org/freedesktop/login1"
)

var errNoBus = errors.New("no system bus")

// busLimit is how long the bus may take to greet. The library waits for ever.
const busLimit = 5 * time.Second

// connectBus gives up when ctx ends or after busLimit. The connection itself
// does not end with ctx.
func connectBus(ctx context.Context) (*dbus.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, busLimit)
	defer cancel()
	life, end := context.WithCancel(context.WithoutCancel(ctx))
	inTime := context.AfterFunc(ctx, end)
	c, err := dbus.ConnectSystemBus(dbus.WithContext(life))
	if inTime() && err == nil {
		return c, nil
	}
	end() // this closes it
	return nil, errors.Join(errNoBus, err, ctx.Err())
}

// system returns the shared connection to the system bus and reconnects after
// the bus was restarted.
func (a *Adapter) system(ctx context.Context) (*dbus.Conn, error) {
	for !a.busMu.TryLock() { // somebody else may be waiting for the greeting, with more time
		select {
		case <-ctx.Done():
			return nil, errors.Join(errNoBus, ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	defer a.busMu.Unlock()
	if a.bus != nil && a.bus.Connected() {
		return a.bus, nil
	}
	c, err := connectBus(ctx)
	if err != nil {
		return nil, err
	}
	a.bus = c
	return c, nil
}

func hasOwner(ctx context.Context, c *dbus.Conn, name string) bool {
	ok, _ := findOwner(ctx, c, name)
	return ok
}

// findOwner tells "nobody is there" from "nobody answered".
func findOwner(ctx context.Context, c *dbus.Conn, name string) (ok bool, err error) {
	err = c.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, name).Store(&ok)
	return err == nil && ok, err
}

// nmProcess is the bus address of the running NetworkManager. A new process gets
// a new one.
func (a *Adapter) nmProcess(ctx context.Context) string {
	c, err := a.system(ctx)
	if err != nil {
		return ""
	}
	var owner string
	_ = c.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, nmName).Store(&owner)
	return owner
}

func property[T any](ctx context.Context, o dbus.BusObject, iface, name string) (T, error) {
	var v dbus.Variant
	var out T
	if err := o.CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, iface, name).Store(&v); err != nil {
		return out, err
	}
	return out, v.Store(&out)
}

// resolvedAddress matches the (iay) structure of resolved.
type resolvedAddress struct {
	Family  int32
	Address []byte
}

type resolvedDomain struct {
	Name    string
	Routing bool
}

func afOf(a netip.Addr) int32 {
	if a.Is4() {
		return 2 // AF_INET
	}
	return 10 // AF_INET6
}

// setResolved makes our link the one that answers every name. "~." is a
// routing domain that matches everything, so no other link is asked.
func (a *Adapter) setResolved(ctx context.Context, link int, servers []netip.Addr) error {
	c, err := a.system(ctx)
	if err != nil {
		return err
	}
	o := c.Object(resolvedName, resolvedPath)
	var addrs []resolvedAddress
	for _, s := range servers {
		addrs = append(addrs, resolvedAddress{afOf(s), s.AsSlice()})
	}
	idx := int32(link)
	call := func(method string, args ...any) error {
		return o.CallWithContext(ctx, resolvedIface+"."+method, 0, args...).Err
	}
	// resolved learns about a new link a moment after the kernel created it.
	for deadline := time.Now().Add(2 * time.Second); ; {
		err = call("SetLinkDNS", idx, addrs)
		var de dbus.Error
		if err == nil || !errors.As(err, &de) || !strings.HasSuffix(de.Name, "NoSuchLink") || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	if err != nil {
		return err
	}
	if err := call("SetLinkDomains", idx, []resolvedDomain{{Name: ".", Routing: true}}); err != nil {
		return err
	}
	if err := call("SetLinkDefaultRoute", idx, true); err != nil {
		return err
	}
	// The resolver on the other end validates and is reached through the tunnel
	// or on this computer, so a stricter global setting must not break it. These
	// are refused on builds without the feature, which is just as good.
	_ = call("SetLinkDNSOverTLS", idx, "no")
	_ = call("SetLinkDNSSEC", idx, "no")
	_ = call("SetLinkLLMNR", idx, "no")
	_ = call("SetLinkMulticastDNS", idx, "no")
	// Answers from before the tunnel must not outlive it.
	return call("FlushCaches")
}

func (a *Adapter) revertResolved(ctx context.Context, link int) {
	if c, err := a.system(ctx); err == nil && hasOwner(ctx, c, resolvedName) {
		o := c.Object(resolvedName, resolvedPath)
		_ = o.CallWithContext(ctx, resolvedIface+".RevertLink", 0, int32(link)).Err
		_ = o.CallWithContext(ctx, resolvedIface+".FlushCaches", 0).Err
	}
}

// resolvedState reads back what resolved uses for a link, and whether another
// link would catch names before ours.
func (a *Adapter) resolvedState(ctx context.Context, link int) (servers []netip.Addr, all bool, others []string, err error) {
	c, err := a.system(ctx)
	if err != nil {
		return nil, false, nil, err
	}
	m := c.Object(resolvedName, resolvedPath)
	// The manager lists every loopback server under the loopback interface, so
	// only the object of the link itself says which servers it was given.
	var path dbus.ObjectPath
	if err := m.CallWithContext(ctx, resolvedIface+".GetLink", 0, int32(link)).Store(&path); err != nil {
		return nil, false, nil, err
	}
	dns, err := property[[]struct {
		Family  int32
		Address []byte
	}](ctx, c.Object(resolvedName, path), resolvedLinkIface, "DNS")
	if err != nil {
		return nil, false, nil, err
	}
	for _, d := range dns {
		if ad, ok := netip.AddrFromSlice(d.Address); ok {
			servers = append(servers, ad)
		}
	}
	domains, err := property[[]struct {
		Interface int32
		Name      string
		Routing   bool
	}](ctx, m, resolvedIface, "Domains")
	if err != nil {
		return nil, false, nil, err
	}
	rival := false
	for _, d := range domains {
		switch {
		case int(d.Interface) == link:
			all = all || d.Name == "."
		case d.Interface != 0:
			others = append(others, d.Name)
			if d.Name == "." { // another link would answer every name as well
				rival = true
			}
		}
	}
	return servers, all && !rival, others, nil
}

type settings = map[string]map[string]dbus.Variant

// nmSettings describes our link to NetworkManager. The profile lives in memory
// only, so nothing is left on disk and nothing comes back after a restart.
// NetworkManager keeps it below /run, readable by root alone, until the profile
// is deleted. Root can read the same key from the kernel, so asking for it
// through a separate secret service would protect nothing more.
func nmSettings(p platform.Plan, mtu int, ipv6 bool) settings {
	id, link, kind := nmDNS, dnsLink, "dummy"
	addrs := []netip.Prefix{dnsLinkAddress}
	if p.Tunnel != nil {
		id, link, kind, addrs = nmTunnel, tunnelLink, "wireguard", p.Tunnel.Addresses
	}
	s := settings{
		"connection": {
			"id":             dbus.MakeVariant(nmProfile),
			"uuid":           dbus.MakeVariant(id),
			"type":           dbus.MakeVariant(kind),
			"interface-name": dbus.MakeVariant(link),
			"autoconnect":    dbus.MakeVariant(false),
		},
		"ipv4": nmAddresses(addrs, p.DNS, false),
		"ipv6": nmAddresses(addrs, p.DNS, true),
	}
	if !ipv6 {
		s["ipv6"] = map[string]dbus.Variant{"method": dbus.MakeVariant("ignore")}
	}
	t := p.Tunnel
	if t == nil {
		s["dummy"] = map[string]dbus.Variant{}
		return s
	}
	peer := map[string]dbus.Variant{
		"public-key":           dbus.MakeVariant(base64.StdEncoding.EncodeToString(t.PublicKey)),
		"endpoint":             dbus.MakeVariant(t.Endpoint.String()),
		"persistent-keepalive": dbus.MakeVariant(uint32(t.Keepalive / time.Second)),
	}
	var allowed []string
	for _, a := range t.AllowedIPs {
		allowed = append(allowed, a.Masked().String())
	}
	peer["allowed-ips"] = dbus.MakeVariant(allowed)
	if len(t.PresharedKey) == 32 {
		peer["preshared-key"] = dbus.MakeVariant(base64.StdEncoding.EncodeToString(t.PresharedKey))
		peer["preshared-key-flags"] = dbus.MakeVariant(uint32(0))
	}
	s["wireguard"] = map[string]dbus.Variant{
		"private-key":            dbus.MakeVariant(base64.StdEncoding.EncodeToString(t.PrivateKey)),
		"private-key-flags":      dbus.MakeVariant(uint32(0)),
		"fwmark":                 dbus.MakeVariant(uint32(transportMark)),
		"mtu":                    dbus.MakeVariant(uint32(mtu)),
		"peer-routes":            dbus.MakeVariant(true),
		"ip4-auto-default-route": dbus.MakeVariant(int32(0)),
		"ip6-auto-default-route": dbus.MakeVariant(int32(0)),
		"peers":                  dbus.MakeVariant([]map[string]dbus.Variant{peer}),
	}
	return s
}

func nmAddresses(addrs []netip.Prefix, dns platform.DNS, v6 bool) map[string]dbus.Variant {
	var data []map[string]dbus.Variant
	for _, p := range addrs {
		if p.Addr().Is6() == v6 {
			data = append(data, map[string]dbus.Variant{
				"address": dbus.MakeVariant(p.Addr().String()),
				"prefix":  dbus.MakeVariant(uint32(p.Bits())),
			})
		}
	}
	if len(data) == 0 {
		return map[string]dbus.Variant{"method": dbus.MakeVariant("disabled")}
	}
	m := map[string]dbus.Variant{
		"method":       dbus.MakeVariant("manual"),
		"address-data": dbus.MakeVariant(data),
		"route-table":  dbus.MakeVariant(uint32(routeTable)),
	}
	if !dns.Manage {
		return m
	}
	var v4 []uint32
	var v6s [][]byte
	for _, s := range dns.Servers {
		if s.Is4() {
			b := s.As4()
			v4 = append(v4, binary.NativeEndian.Uint32(b[:]))
		} else {
			v6s = append(v6s, s.AsSlice())
		}
	}
	// A negative priority keeps the resolvers of every other connection out.
	m["dns-priority"] = dbus.MakeVariant(int32(-1000))
	m["dns-search"] = dbus.MakeVariant([]string{"~."})
	if v6 && len(v6s) > 0 {
		m["dns"] = dbus.MakeVariant(v6s)
	}
	if !v6 && len(v4) > 0 {
		m["dns"] = dbus.MakeVariant(v4)
	}
	return m
}

// nmActivate creates or updates our link through NetworkManager and waits until
// it is up.
func (a *Adapter) nmActivate(ctx context.Context, link string, s settings) error {
	c, err := a.system(ctx)
	if err != nil {
		return err
	}
	nm := c.Object(nmName, nmPath)

	// Reapply changes a running link in place, which keeps the gap of a switch
	// to one handshake.
	if dev, active := a.nmActiveDevice(ctx, c, link, s); active {
		err := c.Object(nmName, dev).CallWithContext(ctx, nmDev+".Reapply", 0, s, uint64(0), uint32(0)).Err
		if err == nil {
			err = a.nmKeep(ctx, c, s)
		}
		if err == nil {
			return nil
		}
		if err := a.nmRemove(ctx, link); err != nil {
			return err
		}
	}

	changes := make(chan *dbus.Signal, 16)
	match := []dbus.MatchOption{dbus.WithMatchInterface(nmAct), dbus.WithMatchMember("StateChanged"), dbus.WithMatchSender(nmName)}
	if err := c.AddMatchSignal(match...); err != nil {
		return err
	}
	c.Signal(changes)
	defer func() { c.RemoveSignal(changes); _ = c.RemoveMatchSignal(match...) }()

	// Adding and activating are two steps, because the combined call only knows
	// devices that already exist.
	const inMemory, noAutoconnect = 0x2, 0x20
	var conn, active dbus.ObjectPath
	var result map[string]dbus.Variant
	if err := c.Object(nmName, nmPath+"/Settings").CallWithContext(ctx, nmName+".Settings.AddConnection2", 0,
		s, uint32(inMemory|noAutoconnect), map[string]dbus.Variant{}).Store(&conn, &result); err != nil {
		return err
	}
	// NetworkManager calls a new link "unmanaged" until udev has announced it,
	// which takes about a millisecond. A link it was told to leave alone stays
	// that way, so the wait is short.
	for patience := time.Now().Add(300 * time.Millisecond); ; time.Sleep(2 * time.Millisecond) {
		err = nm.CallWithContext(ctx, nmName+".ActivateConnection", 0, conn, dbus.ObjectPath("/"), dbus.ObjectPath("/")).Store(&active)
		if err == nil {
			break
		}
		if time.Now().After(patience) || ctx.Err() != nil {
			return errors.Join(err, a.nmRemove(ctx, link))
		}
	}
	const activated, deactivating = 2, 3
	state := func() (uint32, error) { return property[uint32](ctx, c.Object(nmName, active), nmAct, "State") }
	if st, err := state(); err == nil && st == activated {
		return nil
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return context.DeadlineExceeded
		case sig := <-changes:
			if sig == nil || sig.Path != active || len(sig.Body) == 0 {
				continue
			}
			st, _ := sig.Body[0].(uint32)
			if st == activated {
				return nil
			}
			if st >= deactivating {
				return errors.New("NetworkManager gave up on the link")
			}
		}
	}
}

// nmKeep puts the settings into the profile as well. Reapply changes only the
// running link, and NetworkManager would bring the earlier exit back from the
// profile when it is started again.
func (a *Adapter) nmKeep(ctx context.Context, c *dbus.Conn, s settings) error {
	var conn dbus.ObjectPath
	if err := c.Object(nmName, nmPath+"/Settings").CallWithContext(ctx, nmName+".Settings.GetConnectionByUuid", 0,
		s["connection"]["uuid"].Value()).Store(&conn); err != nil {
		return err
	}
	const inMemory, noReapply = 0x2, 0x40
	return c.Object(nmName, conn).CallWithContext(ctx, nmConn+".Update2", 0, s, uint32(inMemory|noReapply), map[string]dbus.Variant{}).Err
}

// nmActiveDevice finds our running link if it was made from the same profile.
func (a *Adapter) nmActiveDevice(ctx context.Context, c *dbus.Conn, link string, s settings) (dbus.ObjectPath, bool) {
	var dev dbus.ObjectPath
	if c.Object(nmName, nmPath).CallWithContext(ctx, nmName+".GetDeviceByIpIface", 0, link).Store(&dev) != nil {
		return "", false
	}
	ac, err := property[dbus.ObjectPath](ctx, c.Object(nmName, dev), nmDev, "ActiveConnection")
	if err != nil || ac == "/" {
		return "", false
	}
	id, err := property[string](ctx, c.Object(nmName, ac), nmAct, "Uuid")
	want, _ := s["connection"]["uuid"].Value().(string)
	return dev, err == nil && id == want
}

// nmRemove deletes our profile, which also takes its link down. It never
// touches another profile.
func (a *Adapter) nmRemove(ctx context.Context, link string) error {
	id := nmTunnel
	if link == dnsLink {
		id = nmDNS
	}
	c, err := a.system(ctx)
	if err != nil {
		if errors.Is(err, errNoBus) {
			return nil
		}
		return err
	}
	if !hasOwner(ctx, c, nmName) {
		return nil
	}
	var path dbus.ObjectPath
	err = c.Object(nmName, nmPath+"/Settings").CallWithContext(ctx, nmName+".Settings.GetConnectionByUuid", 0, id).Store(&path)
	if err != nil {
		var de dbus.Error
		if errors.As(err, &de) && strings.Contains(de.Name, "InvalidConnection") {
			return nil
		}
		return err
	}
	return c.Object(nmName, path).CallWithContext(ctx, nmConn+".Delete", 0).Err
}

func (a *Adapter) nmOwns(ctx context.Context, link string) bool {
	c, err := a.system(ctx)
	if err != nil || !hasOwner(ctx, c, nmName) {
		return false
	}
	id := nmTunnel
	if link == dnsLink {
		id = nmDNS
	}
	_, ok := a.nmActiveDevice(ctx, c, link, settings{"connection": {"uuid": dbus.MakeVariant(id)}})
	return ok
}

// nmDNSServers returns the servers NetworkManager uses now, best first.
func (a *Adapter) nmDNSServers(ctx context.Context, link string) (ours []netip.Addr, others bool, err error) {
	c, err := a.system(ctx)
	if err != nil {
		return nil, false, err
	}
	conf, err := property[[]map[string]dbus.Variant](ctx, c.Object(nmName, nmPath+"/DnsManager"), nmDNSIf, "Configuration")
	if err != nil {
		return nil, false, err
	}
	for _, e := range conf {
		name, _ := e["interface"].Value().(string)
		list, _ := e["nameservers"].Value().([]string)
		if name != link {
			others = others || len(list) > 0
			continue
		}
		for _, s := range list {
			if ad, err := netip.ParseAddr(s); err == nil && !slices.Contains(ours, ad) {
				ours = append(ours, ad)
			}
		}
	}
	return ours, others, nil
}

// atLeast compares dotted versions.
func atLeast(version string, major, minor int) bool {
	f := strings.SplitN(version, ".", 3)
	if len(f) < 2 {
		return false
	}
	ma, _ := strconv.Atoi(f[0])
	mi, _ := strconv.Atoi(strings.TrimRight(f[1], "abcdefghijklmnopqrstuvwxyz-"))
	return ma > major || ma == major && mi >= minor
}

// findFacts looks at the machine and changes nothing.
func (a *Adapter) findFacts(ctx context.Context) Facts {
	f := Facts{Admin: isAdmin()}
	f.IPv6 = fileExists("/proc/net/if_inet6")
	_, err := readGuard()
	f.Netfilter = err == nil || errors.Is(err, errForeignTable)
	f.KernelWG = kernelWireGuard()
	if u := findUplink(); u.name != "" {
		all := readTrim("/proc/sys/net/ipv4/conf/all/rp_filter")
		dev := readTrim("/proc/sys/net/ipv4/conf/" + u.name + "/rp_filter")
		// Loose checking also drops the exit's answer while the tunnel has no route,
		// which is the case for a moment whenever the link is set up again.
		f.RestrictedRPF = max(all, dev) != "0"
	}
	f.ResolvConf = readResolvConf()
	if u, err := user.Lookup(DNSAccount); err == nil {
		// Number 0 would be the administrator, who is no resolver.
		if n, err := strconv.ParseUint(u.Uid, 10, 32); err == nil && n != 0 {
			uid := uint32(n)
			f.DNSAccount = &uid
		}
	}

	c, err := a.system(ctx)
	if err != nil {
		f.BusSilent = silent(err)
		return f
	}
	var resolved, nm error
	f.Resolved, resolved = findOwner(ctx, c, resolvedName)
	if f.NM, nm = findOwner(ctx, c, nmName); f.NM {
		f.NMVersion, _ = property[string](ctx, c.Object(nmName, nmPath), nmName, "Version")
		f.NMWireGuard = atLeast(f.NMVersion, 1, 20)
		f.NMDNSMode, _ = property[string](ctx, c.Object(nmName, nmPath+"/DnsManager"), nmDNSIf, "Mode")
		f.NMResolvConf, _ = property[string](ctx, c.Object(nmName, nmPath+"/DnsManager"), nmDNSIf, "RcManager")
	}
	var state string
	unit := c.Object(systemdName, systemdPath).CallWithContext(ctx, systemdName+".Manager.GetUnitFileState", 0, GuardUnit).Store(&state)
	if unit == nil {
		f.BootUnit = state == "enabled" || state == "static"
	}
	// A service that says no is an answer. Nothing within the time is none.
	f.BusSilent = ctx.Err() != nil || slices.ContainsFunc([]error{resolved, nm, unit}, silent)
	return f
}
