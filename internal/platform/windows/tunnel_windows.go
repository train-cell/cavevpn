package windows

import (
	"bytes"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/driver"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

const (
	linkName = "Cave VPN"
	driverIn = "wireguard.dll"
	signer   = "WireGuard LLC"
)

// linkGUID is fixed, so Windows remembers one network and not a new one for
// every connection, and a later process recognises the link.
var linkGUID = windows.GUID{Data1: 0x5b2c9d34, Data2: 0x71ae, Data3: 0x4f60, Data4: [8]byte{0x8d, 0x13, 0xca, 0xfe, 0x00, 0x00, 0x00, 0x01}}

var driverOnce = sync.OnceValue(checkDriver)

// checkDriver looks at the driver library before anything loads it. It must lie
// beside this program, where only administrators can change it, and carry a
// valid signature of its maker.
func checkDriver() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(exe), driverIn)
	if err := CheckProgram(path); err != nil {
		return err
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Held open without write sharing, so the file cannot change while it is
	// checked and loaded.
	h, err := windows.CreateFile(p16, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	file := &windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: p16, File: h}
	data := &windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE, RevocationChecks: windows.WTD_REVOKE_NONE,
		UnionChoice: windows.WTD_CHOICE_FILE, StateAction: windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(file), ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL,
	}
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	if err != nil {
		return err
	}
	if !signedBy(p16, signer) {
		return errors.New("the driver library has another signer")
	}
	return loadDriver() // now, while the file is held
}

func loadDriver() (err error) {
	// The package panics when the library does not load, for example because it
	// is meant for another processor.
	defer func() {
		if recover() != nil {
			err = errors.New("the driver library does not load")
		}
	}()
	_, err = driver.RunningVersion()
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil // loaded, but no tunnel has used the driver yet
	}
	return err
}

func signedBy(file *uint16, name string) bool {
	var store windows.Handle
	if err := windows.CryptQueryObject(windows.CERT_QUERY_OBJECT_FILE, unsafe.Pointer(file), windows.CERT_QUERY_CONTENT_FLAG_PKCS7_SIGNED_EMBED,
		windows.CERT_QUERY_FORMAT_FLAG_ALL, 0, nil, nil, nil, &store, nil, nil); err != nil {
		return false
	}
	defer windows.CertCloseStore(store, 0)
	var cert *windows.CertContext
	for {
		var err error
		if cert, err = windows.CertEnumCertificatesInStore(store, cert); err != nil || cert == nil {
			return false
		}
		buf := make([]uint16, 256)
		if n := windows.CertGetNameString(cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, nil, &buf[0], uint32(len(buf))); n > 1 &&
			windows.UTF16ToString(buf) == name {
			_ = windows.CertFreeCertificateContext(cert)
			return true
		}
	}
}

// kernelTunnel is a link of wireguard-nt. It disappears together with this
// process, and the guard then keeps everything closed.
type kernelTunnel struct {
	a    *driver.Adapter
	luid winipcfg.LUID
	last *platform.Tunnel
}

// openTunnel also takes over a link that a crashed process left behind: the
// driver replaces an unused one with the same identity. One that is in use
// belongs to another running copy.
func openTunnel() (wire, error) {
	// Not every way here has asked for what is missing first: a recovery also
	// removes a link.
	if err := driverOnce(); err != nil {
		return nil, err
	}
	a, err := driver.CreateAdapter(linkName, "CaveVPN", &linkGUID)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errForeignLink
	}
	if err != nil {
		return nil, err
	}
	return &kernelTunnel{a: a, luid: a.LUID()}, nil
}

func (k *kernelTunnel) link() uint64 { return uint64(k.luid) }
func (k *kernelTunnel) close() error { return k.a.Close() }

func (k *kernelTunnel) configure(t *platform.Tunnel) error {
	flags := driver.InterfaceHasPrivateKey
	if s, err := k.stats(); err != nil || !local.SameTunnel(t, s.own, s.peers...) { // the same peer keeps its session
		flags |= driver.InterfaceReplacePeers
	}
	if err := k.set(t, flags, driver.PeerReplaceAllowedIPs); err != nil {
		return err
	}
	c := *t
	k.last = &c
	return k.a.SetAdapterState(driver.AdapterStateUp)
}

func (k *kernelTunnel) set(t *platform.Tunnel, ifFlags driver.InterfaceFlag, peerFlags driver.PeerFlag) error {
	i := driver.Interface{Flags: ifFlags, PeerCount: 1}
	copy(i.PrivateKey[:], t.PrivateKey)
	p := driver.Peer{Flags: peerFlags | driver.PeerHasPublicKey | driver.PeerHasPresharedKey | driver.PeerHasPersistentKeepalive | driver.PeerHasEndpoint,
		PersistentKeepalive: uint16(t.Keepalive / time.Second), AllowedIPsCount: uint32(len(t.AllowedIPs))}
	copy(p.PublicKey[:], t.PublicKey)
	copy(p.PresharedKey[:], t.PresharedKey) // zero removes an older one
	if err := p.Endpoint.SetAddrPort(t.Endpoint); err != nil {
		return err
	}
	var b driver.ConfigBuilder
	b.AppendInterface(&i)
	b.AppendPeer(&p)
	for _, a := range t.AllowedIPs {
		a = a.Masked()
		x := driver.AllowedIP{AddressFamily: windows.AF_INET, Cidr: uint8(a.Bits())}
		if a.Addr().Is6() {
			x.AddressFamily = windows.AF_INET6
		}
		copy(x.Address[:], a.Addr().AsSlice())
		b.AppendAllowedIP(&x)
	}
	c, size := b.Interface()
	return k.a.SetConfiguration(c, size)
}

// dropStaged discards packets that still wait for an exit without a session.
// They were accepted before a hold and would leave with the first handshake.
func (k *kernelTunnel) dropStaged() error {
	const renewAfter = 2 * time.Minute
	s, err := k.stats()
	if err != nil || k.last == nil || time.Since(s.handshake) < renewAfter {
		return err
	}
	return k.set(k.last, driver.InterfaceHasPrivateKey|driver.InterfaceReplacePeers, driver.PeerReplaceAllowedIPs)
}

func (k *kernelTunnel) stats() (wireStats, error) {
	var s wireStats
	c, err := k.a.Configuration()
	if err != nil {
		return s, err
	}
	if c.Flags&driver.InterfaceHasPublicKey != 0 {
		s.own = bytes.Clone(c.PublicKey[:])
	}
	if c.PeerCount == 0 {
		return s, nil
	}
	p := c.FirstPeer()
	s.peers = [][]byte{bytes.Clone(p.PublicKey[:])}
	for i, x := uint32(1), p; i < c.PeerCount; i++ {
		x = x.NextPeer()
		s.peers = append(s.peers, bytes.Clone(x.PublicKey[:]))
	}
	s.endpoint, s.rx, s.tx = p.Endpoint.AddrPort(), p.RxBytes, p.TxBytes
	if p.LastHandshake != 0 {
		const from1601 = 116444736000000000 // steps of 100 ns between 1601 and 1970
		s.handshake = time.Unix(0, (int64(p.LastHandshake)-from1601)*100)
	}
	return s, nil
}

// network gives the link its addresses, routes, MTU and resolver.
func (k *kernelTunnel) network(t *platform.Tunnel, mtu int, dns []netip.Addr) error {
	for _, fam := range []winipcfg.AddressFamily{windows.AF_INET, windows.AF_INET6} {
		v6 := fam == windows.AF_INET6
		var addrs []netip.Prefix
		for _, a := range t.Addresses {
			if a.Addr().Is6() == v6 {
				addrs = append(addrs, a)
			}
		}
		if len(addrs) == 0 {
			continue
		}
		var routes []*winipcfg.RouteData
		for _, a := range t.AllowedIPs {
			if a.Addr().Is6() == v6 {
				routes = append(routes, &winipcfg.RouteData{Destination: a.Masked(), NextHop: unspecified(v6)})
			}
		}
		var servers []netip.Addr
		for _, s := range dns {
			if s.Is6() != v6 {
				continue
			}
			servers = append(servers, s)
			if !s.IsLoopback() {
				// Windows routes by prefix only, so a resolver whose address also
				// fits the network around the computer needs a route of its own.
				routes = append(routes, &winipcfg.RouteData{Destination: netip.PrefixFrom(s, s.BitLen()), NextHop: unspecified(v6)})
			}
		}
		if err := k.luid.SetRoutesForFamily(fam, routes); err != nil {
			return err
		}
		if err := k.luid.SetIPAddressesForFamily(fam, addrs); err != nil {
			return err
		}
		row, err := k.luid.IPInterface(fam)
		if err != nil {
			return err
		}
		row.RouterDiscoveryBehavior = winipcfg.RouterDiscoveryDisabled
		row.DadTransmits = 0
		row.ManagedAddressConfigurationSupported = false
		row.OtherStatefulConfigurationSupported = false
		row.NLMTU = uint32(mtu)
		row.UseAutomaticMetric = false
		row.Metric = 0
		if err := row.Set(); err != nil {
			return err
		}
		if err := k.luid.SetDNS(fam, servers, nil); err != nil {
			return err
		}
	}
	return nil
}

func unspecified(v6 bool) netip.Addr {
	if v6 {
		return netip.IPv6Unspecified()
	}
	return netip.IPv4Unspecified()
}
