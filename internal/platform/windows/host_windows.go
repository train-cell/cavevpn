package windows

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"

	"github.com/train-cell/cavevpn/internal/policy"
)

// New returns the adapter for this computer. Nothing happens until a method is
// called.
func New(o Options) *Adapter {
	if o.StateDir == "" {
		o.StateDir = defaultStateDir()
	}
	self, _ := os.Executable()
	if o.Resolver == "" {
		o.Resolver = filepath.Join(filepath.Dir(self), "unbound.exe")
	}
	return newAdapter(o.StateDir, &system{self: self, resolver: o.Resolver})
}

func defaultStateDir() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		dir = `C:\ProgramData`
	}
	return filepath.Join(dir, "Cave VPN", "guard")
}

type system struct {
	self, resolver string // programs that the guard recognises

	placeOnce sync.Once
	placeErr  error
}

func (s *system) admin() bool { return windows.GetCurrentProcessToken().IsElevated() }

func (s *system) missing() []string {
	var miss []string
	// The guard lets this program out, so nobody else may take its place.
	s.placeOnce.Do(func() { s.placeErr = CheckProgram(s.self) })
	if s.placeErr != nil {
		miss = append(miss, "programs-that-only-administrators-can-change")
	}
	if driverOnce() != nil {
		miss = append(miss, "signed-wireguard-driver")
	}
	if groupPolicyNames() {
		// Windows then ignores every rule that did not come from the policy.
		miss = append(miss, "name-resolution-not-set-by-group-policy")
	}
	return miss
}

func (s *system) openTunnel() (wire, error) { return openTunnel() }

func (s *system) linkExists() bool {
	luid, err := winipcfg.LUIDFromGUID(&linkGUID)
	if err != nil {
		return false
	}
	_, err = luid.Interface()
	return err == nil
}

// The name resolution policy sends every name to the given servers, whatever
// the network cards say. Our rule has a key of its own, so nothing of the person
// changes and removing the key undoes it.
const (
	nameRules   = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	nameRule    = nameRules + `\{9A1F6E52-0C7B-4D28-B4E6-CAFE00000001}`
	policyRules = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
)

func groupPolicyNames() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, policyRules, registry.READ)
	if err != nil {
		return false
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(1)
	return err == nil && len(names) > 0
}

func (s *system) dns() ([]netip.Addr, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, nameRule, registry.QUERY_VALUE)
	if err != nil {
		return nil, false
	}
	defer k.Close()
	text, _, err := k.GetStringValue("GenericDNSServers")
	if err != nil {
		return nil, true
	}
	var out []netip.Addr
	for _, t := range strings.Split(text, ";") {
		if a, err := netip.ParseAddr(strings.TrimSpace(t)); err == nil {
			out = append(out, a)
		}
	}
	return out, true
}

func (s *system) setDNS(servers []netip.Addr) error {
	if have, ok := s.dns(); ok && slices.Equal(have, servers) {
		return nil
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, nameRule, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	text := make([]string, len(servers))
	for i, a := range servers {
		text[i] = a.String()
	}
	const genericServers = 0x8
	if err := errors.Join(
		k.SetDWordValue("Version", 2),
		k.SetStringsValue("Name", []string{"."}),
		k.SetDWordValue("ConfigOptions", genericServers),
		k.SetStringValue("GenericDNSServers", strings.Join(text, ";")),
		k.SetStringValue("Comment", "Cave VPN"),
	); err != nil {
		return err
	}
	return refreshNames()
}

func (s *system) clearDNS() error {
	err := registry.DeleteKey(registry.LOCAL_MACHINE, nameRule)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return refreshNames()
}

var (
	dnsapi       = windows.NewLazySystemDLL("dnsapi.dll")
	flushNames   = dnsapi.NewProc("DnsFlushResolverCache")
	iphlpapi     = windows.NewLazySystemDLL("iphlpapi.dll")
	resolveLink  = iphlpapi.NewProc("ResolveIpNetEntry2")
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	powerStatus  = kernel32.NewProc("GetSystemPowerStatus")
	getBestRoute = iphlpapi.NewProc("GetBestRoute2")
)

// refreshNames makes the DNS client read its rules again and forget old answers.
func refreshNames() error {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString("Dnscache")
	svc, err := windows.OpenService(scm, name, windows.SERVICE_PAUSE_CONTINUE)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(svc)
	var st windows.SERVICE_STATUS
	if err := windows.ControlService(svc, windows.SERVICE_CONTROL_PARAMCHANGE, &st); err != nil {
		return err
	}
	_, _, _ = flushNames.Call()
	return nil
}

// uplink is the best default route that is not ours.
func (s *system) uplink(v6 bool) (uplink, error) {
	fam := winipcfg.AddressFamily(windows.AF_INET)
	if v6 {
		fam = windows.AF_INET6
	}
	rows, err := winipcfg.GetIPForwardTable2(fam)
	if err != nil {
		return uplink{}, err
	}
	own, _ := winipcfg.LUIDFromGUID(&linkGUID)
	var best *winipcfg.MibIPforwardRow2
	var bestMetric uint32
	var mtu uint32
	for i := range rows {
		r := &rows[i]
		if r.DestinationPrefix.PrefixLength != 0 || r.InterfaceLUID == own {
			continue
		}
		ifc, err := r.InterfaceLUID.IPInterface(fam)
		if err != nil || !ifc.Connected {
			continue
		}
		if m := r.Metric + ifc.Metric; best == nil || m < bestMetric {
			best, bestMetric, mtu = r, m, ifc.NLMTU
		}
	}
	if best == nil {
		return uplink{}, errors.New("no way to the Internet")
	}
	return uplink{index: best.InterfaceIndex, mtu: int(mtu), gateway: best.NextHop.Addr()}, nil
}

func (s *system) nets() []policy.LocalNet {
	own, _ := winipcfg.LUIDFromGUID(&linkGUID)
	list, err := winipcfg.GetAdaptersAddresses(windows.AF_UNSPEC, winipcfg.GAAFlagIncludeGateways)
	if err != nil {
		return nil
	}
	var out []policy.LocalNet
	for _, i := range list {
		if i.OperStatus != winipcfg.IfOperStatusUp || i.LUID == own || i.IfType == winipcfg.IfTypeSoftwareLoopback {
			continue
		}
		gateway := map[bool]netip.Addr{}
		for g := i.FirstGatewayAddress; g != nil; g = g.Next {
			if a, ok := netip.AddrFromSlice(g.Address.IP()); ok {
				gateway[a.Unmap().Is6()] = a.Unmap()
			}
		}
		for u := i.FirstUnicastAddress; u != nil; u = u.Next {
			if a, ok := netip.AddrFromSlice(u.Address.IP()); ok {
				a = a.Unmap()
				out = append(out, policy.LocalNet{Prefix: netip.PrefixFrom(a, int(u.OnLinkPrefixLength)), Gateway: gateway[a.Is6()]})
			}
		}
	}
	return out
}

func (s *system) routesTo(link uint64, to netip.Addr) bool {
	var dst, src winipcfg.RawSockaddrInet
	var row winipcfg.MibIPforwardRow2
	if dst.SetAddr(to) != nil {
		return false
	}
	r, _, _ := getBestRoute.Call(0, 0, 0, uintptr(unsafe.Pointer(&dst)), 0, uintptr(unsafe.Pointer(&row)), uintptr(unsafe.Pointer(&src)))
	return r == 0 && uint64(row.InterfaceLUID) == link
}

// bypass finds public destinations that go somewhere more specific than the
// tunnel. The guard blocks them.
func (s *system) bypass(link uint64) []netip.Prefix {
	var out []netip.Prefix
	for _, fam := range []winipcfg.AddressFamily{windows.AF_INET, windows.AF_INET6} {
		rows, err := winipcfg.GetIPForwardTable2(fam)
		if err != nil {
			continue
		}
		for i := range rows {
			r := &rows[i]
			p := r.DestinationPrefix.Prefix()
			if uint64(r.InterfaceLUID) == link || r.Loopback || p.Bits() == 0 || !isPublic(p.Addr()) {
				continue
			}
			// Windows lists every own address as a route of one address.
			if p.IsSingleIP() && r.Protocol == winipcfg.RouteProtocolLocal {
				continue
			}
			out = append(out, p)
		}
	}
	return out
}

func isPublic(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLinkLocalUnicast()
}

// unicastIF is IP_UNICAST_IF and IPV6_UNICAST_IF, which have the same number.
const unicastIF = 31

// probe sends one empty packet to an address reserved for documentation, tied
// to the network card. Nobody can receive it.
func (s *system) probe(card uint32, v6 bool) error {
	network, to := "udp4", "192.0.2.1:9"
	if v6 {
		network, to = "udp6", "[2001:db8::1]:9"
	}
	d := net.Dialer{Timeout: time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var e error
		if err := c.Control(func(fd uintptr) {
			if v6 {
				e = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, unicastIF, int(card))
				return
			}
			// For IPv4 the number is expected in network byte order.
			b := [4]byte{byte(card >> 24), byte(card >> 16), byte(card >> 8), byte(card)}
			e = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, unicastIF, int(*(*int32)(unsafe.Pointer(&b[0]))))
		}); err != nil {
			return err
		}
		return e
	}}
	c, err := d.Dial(network, to)
	if err == nil {
		defer c.Close()
		_, err = c.Write([]byte{0})
	}
	if errors.Is(err, windows.WSAEACCES) {
		return errBlocked
	}
	return err
}

// ask sends one question for the root zone and waits for the matching answer.
func (s *system) ask(ctx context.Context, server netip.Addr) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: uint16(time.Now().UnixNano()), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeNS, Class: dnsmessage.ClassINET}}}
	msg, err := q.Pack()
	if err != nil {
		return false
	}
	try := func() bool {
		var d net.Dialer
		c, err := d.DialContext(ctx, "udp", netip.AddrPortFrom(server, 53).String())
		if err != nil {
			return false
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
		buf := make([]byte, 4096)
		if _, err := c.Write(msg); err != nil {
			return false
		}
		n, err := c.Read(buf)
		if err != nil {
			return false
		}
		var p dnsmessage.Parser
		h, err := p.Start(buf[:n])
		return err == nil && h.ID == q.ID && h.Response
	}
	for ctx.Err() == nil {
		if try() {
			return true
		}
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond): // a refusal comes back at once
		}
	}
	return false
}

func (s *system) network(u uplink) (kind, name, router string, secured *bool) {
	kind = "other"
	luid, err := winipcfg.LUIDFromIndex(u.index)
	if err != nil {
		return
	}
	if row, err := luid.Interface(); err == nil {
		switch row.Type {
		case winipcfg.IfTypeIEEE80211:
			kind = "wifi"
		case winipcfg.IfTypeEthernetCSMACD:
			kind = "wired"
		}
	}
	if kind == "wifi" {
		if g, err := luid.GUID(); err == nil {
			name, secured = wifiNetwork(g)
		}
	}
	return kind, name, routerMAC(u), secured
}

// netEntry is MIB_IPNET_ROW2.
type netEntry struct {
	Address  winipcfg.RawSockaddrInet
	Index    uint32
	LUID     uint64
	Physical [32]byte
	Length   uint32
	State    int32
	Flags    uint32
	Reach    uint32
}

func routerMAC(u uplink) string {
	if !u.gateway.IsValid() || u.gateway.IsUnspecified() {
		return ""
	}
	var e netEntry
	if e.Address.SetAddr(u.gateway) != nil {
		return ""
	}
	e.Index = u.index
	if r, _, _ := resolveLink.Call(uintptr(unsafe.Pointer(&e)), 0); r != 0 || e.Length != 6 {
		return ""
	}
	return net.HardwareAddr(e.Physical[:6]).String()
}

func (s *system) battery() *bool {
	var st struct {
		ACLine, Battery, Percent, Saver byte
		Life, Full                      uint32
	}
	if r, _, _ := powerStatus.Call(uintptr(unsafe.Pointer(&st))); r == 0 {
		return nil
	}
	const noBattery, unknown = 128, 255
	if st.Battery&noBattery != 0 || st.ACLine == unknown {
		return nil
	}
	b := st.ACLine == 0
	return &b
}

func (s *system) watch(ctx context.Context) (<-chan change, error) {
	out := make(chan change, 16)
	send := func(c change) {
		select {
		case out <- c:
		default: // full: the reader looks at everything anyway
		}
	}
	routes, err := winipcfg.RegisterRouteChangeCallback(func(winipcfg.MibNotificationType, *winipcfg.MibIPforwardRow2) { send(changeNetwork) })
	if err != nil {
		return nil, err
	}
	links, err := winipcfg.RegisterInterfaceChangeCallback(func(winipcfg.MibNotificationType, *winipcfg.MibIPInterfaceRow) { send(changeNetwork) })
	if err != nil {
		_ = routes.Unregister()
		return nil, err
	}
	addrs, err := winipcfg.RegisterUnicastAddressChangeCallback(func(winipcfg.MibNotificationType, *winipcfg.MibUnicastIPAddressRow) { send(changeNetwork) })
	if err != nil {
		_, _ = routes.Unregister(), links.Unregister()
		return nil, err
	}
	stop := serviceChanges.add(send)
	context.AfterFunc(ctx, func() {
		stop()
		_, _, _ = routes.Unregister(), links.Unregister(), addrs.Unregister()
	})
	return out, nil
}
