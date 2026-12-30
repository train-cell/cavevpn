//go:build linux

package nethelper

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Folders used on the machine. Only this program writes to them, except the
// two that belong to the resolvers.
type Folders struct {
	State    string // private keys and the journal
	Run      string // settings of the resolvers, no secrets
	Filters  string // filter lists
	DNSState string // trust anchors, one folder per resolver
	DNSRun   string // control sockets, one folder per resolver
}

// DefaultFolders match the units of the package.
var DefaultFolders = Folders{
	State: "/var/lib/cavevpn-net", Run: "/run/cavevpn-net", Filters: "/var/lib/cavevpn-filters",
	DNSState: "/var/lib/cavevpn-dns", DNSRun: "/run/cavevpn-dns",
}

const (
	rootAnchorFile = "/usr/share/dns/root.key"
	caBundleFile   = "/etc/ssl/certs/ca-certificates.crt"
	deviceMTU      = 1420
	tunnelOverhead = 80 // WireGuard over IPv6
)

// Linux carries out the steps with netlink. Programs are started only when a
// policy changes: nft loads a ruleset and systemctl runs a resolver.
type Linux struct {
	host netstate.Host
	dir  Folders

	mu       sync.Mutex
	system   savedSystem
	dirty    map[string]bool // zones whose file changed since the last reload
	listing  string          // the ruleset as the kernel showed it after loading
	children map[int]bool    // our own nft processes, to tell foreign edits apart
	dropped  map[string]uint64

	signs signs // of exits whose name service is silent
}

// savedSystem remembers settings of the machine before the gateway came.
type savedSystem struct {
	Before map[string]string `json:"before"`
}

const fileSystem = "system.json"

// NewLinux prepares the folders.
func NewLinux(h netstate.Host, dir Folders) (*Linux, error) {
	l := &Linux{host: h, dir: dir, dirty: map[string]bool{}, children: map[int]bool{}, dropped: map[string]uint64{}}
	for _, d := range []struct {
		path string
		mode fs.FileMode
	}{{dir.State, 0o700}, {filepath.Join(dir.State, "exits"), 0o700}, {filepath.Join(dir.Run, "dns"), 0o755}, {filepath.Join(dir.Run, "ns"), 0o755}, {dir.Filters, 0o755}} {
		if err := os.MkdirAll(d.path, d.mode); err != nil {
			return nil, err
		}
		if err := os.Chmod(d.path, d.mode); err != nil { // the umask of the service is stricter
			return nil, err
		}
	}
	if err := (store{dir.State}).read(fileSystem, &l.system); err != nil && !errors.Is(err, errNoFile) {
		return nil, err
	}
	if l.system.Before == nil {
		l.system.Before = map[string]string{}
	}
	return l, nil
}

// sysctl changes one kernel setting and remembers the previous value first, so
// removal can put it back.
func (l *Linux) sysctl(name, value string) error {
	path := filepath.Join("/proc/sys", name)
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	was := strings.TrimSpace(string(b))
	if was == value {
		return nil
	}
	l.mu.Lock()
	if _, known := l.system.Before[name]; !known {
		l.system.Before[name] = was
		if err := (store{l.dir.State}).write(fileSystem, l.system); err != nil {
			l.mu.Unlock()
			return err
		}
	}
	l.mu.Unlock()
	return os.WriteFile(path, []byte(value), 0o644)
}

// quiet sets a value that disappears together with its link or namespace.
func quiet(name, value string) error {
	return os.WriteFile(filepath.Join("/proc/sys", name), []byte(value), 0o644)
}

// settings are the switches that have to be on for packets to pass. The last
// ones let the check of the way back see the profile of an answer. They change
// nothing for packets that carry no mark.
func (l *Linux) settings() []string {
	out := []string{"net/ipv4/ip_forward", "net/ipv6/conf/all/forwarding", "net/ipv4/conf/" + l.host.WANIface + "/src_valid_mark"}
	if l.host.LANIface != "" && l.host.LANIface != l.host.WANIface {
		out = append(out, "net/ipv4/conf/"+l.host.LANIface+"/src_valid_mark")
	}
	return out
}

// Machine reads facts the rules depend on.
func (l *Linux) Machine() (Machine, error) {
	var m Machine
	was, changed := l.before("net/ipv4/ip_forward")
	if !changed {
		b, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
		if err != nil {
			return m, err
		}
		was = strings.TrimSpace(string(b))
	}
	m.OnlyOwnForwarding = was == "0"
	for _, s := range l.settings() {
		if b, err := os.ReadFile(filepath.Join("/proc/sys", s)); err == nil && strings.TrimSpace(string(b)) != "1" {
			m.SettingsLost = true
		}
	}
	if l.host.Role != netstate.RoleGateway {
		return m, nil // the other machines in a data centre are strangers, and so are their websites
	}
	name := l.host.LANIface
	if name == "" {
		name = l.host.WANIface
	}
	link, err := netlink.LinkByName(name)
	if err != nil {
		return m, err
	}
	addrs, err := netlink.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return m, err
	}
	for _, a := range addrs {
		ip, ok := netip.AddrFromSlice(a.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		bits, _ := a.Mask.Size()
		if ip.IsGlobalUnicast() && !ip.IsPrivate() {
			if p, err := ip.Prefix(bits); err == nil && !slices.Contains(m.OnLink, p) {
				m.OnLink = append(m.OnLink, p)
			}
		}
	}
	slices.SortFunc(m.OnLink, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return m, nil
}

func (l *Linux) before(name string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.system.Before[name]
	return v, ok
}

// Base turns on forwarding and creates the tunnel devices connect to.
func (l *Linux) Base(_ context.Context, v netstate.View) error {
	// A machine that forwards stops listening to router advertisements unless
	// told otherwise, and would lose its own IPv6.
	ra := "net/ipv6/conf/" + l.host.WANIface + "/accept_ra"
	if b, err := os.ReadFile(filepath.Join("/proc/sys", ra)); err == nil && strings.TrimSpace(string(b)) == "1" {
		if err := l.sysctl(ra, "2"); err != nil {
			return err
		}
	}
	for _, s := range l.settings() {
		if err := l.sysctl(s, "1"); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}

	key, err := l.tunnelKey()
	if err != nil {
		return err
	}
	mtu := l.host.MTU
	if mtu == 0 {
		mtu = deviceMTU
	}
	link, err := ensureLink(&netlink.Wireguard{LinkAttrs: attrs(netstate.TunnelLink, mtu)})
	if err != nil {
		return err
	}
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	dev, err := c.Device(netstate.TunnelLink)
	if err != nil {
		return err
	}
	port := int(l.host.ListenPort)
	if dev.PrivateKey != key || dev.ListenPort != port {
		if err := c.ConfigureDevice(netstate.TunnelLink, wgtypes.Config{PrivateKey: &key, ListenPort: &port}); err != nil {
			return err
		}
	}
	if err := setAddresses(nil, link, []netip.Prefix{
		netip.PrefixFrom(l.host.Gateway4(), l.host.Tunnel4.Bits()), netip.PrefixFrom(l.host.Gateway6(), l.host.Tunnel6.Bits()),
	}); err != nil {
		return err
	}
	return netlink.LinkSetUp(link)
}

func attrs(name string, mtu int) netlink.LinkAttrs {
	a := netlink.NewLinkAttrs()
	a.Name, a.MTU = name, mtu
	return a
}

// ensureLink creates a link or takes an existing one of the same kind.
func ensureLink(want netlink.Link) (netlink.Link, error) {
	name := want.Attrs().Name
	have, err := netlink.LinkByName(name)
	if err == nil && have.Type() != want.Type() {
		return nil, fmt.Errorf("link %s exists and is not ours", name)
	}
	if err != nil {
		if err := netlink.LinkAdd(want); err != nil {
			return nil, fmt.Errorf("create %s: %w", name, err)
		}
		if have, err = netlink.LinkByName(name); err != nil {
			return nil, err
		}
	}
	if have.Attrs().MTU != want.Attrs().MTU {
		if err := netlink.LinkSetMTU(have, want.Attrs().MTU); err != nil {
			return nil, err
		}
	}
	return have, nil
}

func ipnet(p netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}

// setAddresses gives a link exactly these addresses, link-local ones aside.
func setAddresses(h *netlink.Handle, link netlink.Link, want []netip.Prefix) error {
	if h == nil {
		h = &netlink.Handle{}
	}
	have, err := h.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return err
	}
	for _, a := range have {
		ip, _ := netip.AddrFromSlice(a.IP)
		ip = ip.Unmap()
		bits, _ := a.Mask.Size()
		p := netip.PrefixFrom(ip, bits)
		if i := slices.Index(want, p); i >= 0 {
			want = slices.Delete(slices.Clone(want), i, i+1)
			continue
		}
		if ip.IsLinkLocalUnicast() || ip.IsLoopback() {
			continue
		}
		if err := h.AddrDel(link, &a); err != nil {
			return err
		}
	}
	for _, p := range want {
		if err := h.AddrReplace(link, &netlink.Addr{IPNet: ipnet(p), Flags: unix.IFA_F_NODAD}); err != nil {
			return fmt.Errorf("address %s: %w", p, err)
		}
	}
	return nil
}

// Keys

func (l *Linux) tunnelKey() (wgtypes.Key, error) {
	return loadKey(filepath.Join(l.dir.State, "wg.key"), true)
}

func loadKey(path string, create bool) (wgtypes.Key, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		k, err := wgtypes.GeneratePrivateKey()
		if err != nil {
			return k, err
		}
		return k, WriteFile(path, []byte(k.String()+"\n"), 0o600)
	}
	if err != nil {
		return wgtypes.Key{}, err
	}
	k, err := wgtypes.ParseKey(strings.TrimSpace(string(b)))
	if err != nil {
		return k, errors.New("a key file is damaged") // never quote its content
	}
	return k, nil
}

// TunnelKey returns the gateway's public key and creates the pair on first use.
func (l *Linux) TunnelKey() (string, error) {
	k, err := l.tunnelKey()
	if err != nil {
		return "", err
	}
	return k.PublicKey().String(), nil
}

func (l *Linux) exitFile(id, kind string) string {
	return filepath.Join(l.dir.State, "exits", id+"."+kind)
}

// NewExitKey creates the key this machine uses towards an exit.
func (l *Linux) NewExitKey(id string) (string, error) {
	k, err := loadKey(l.exitFile(id, "key"), true)
	if err != nil {
		return "", err
	}
	return k.PublicKey().String(), nil
}

// StoreExitKey keeps the key of a profile that came from a provider.
func (l *Linux) StoreExitKey(id string, private, preshared []byte) (string, error) {
	if len(private) != wgtypes.KeyLen || len(preshared) != 0 && len(preshared) != wgtypes.KeyLen {
		return "", errors.New("wrong key length")
	}
	k, err := wgtypes.NewKey(private)
	if err != nil {
		return "", err
	}
	if len(preshared) > 0 {
		if err := WriteFile(l.exitFile(id, "psk"), []byte(base64.StdEncoding.EncodeToString(preshared)+"\n"), 0o600); err != nil {
			return "", err
		}
	} else if err := removeFile(l.exitFile(id, "psk")); err != nil {
		return "", err
	}
	return k.PublicKey().String(), WriteFile(l.exitFile(id, "key"), []byte(k.String()+"\n"), 0o600)
}

// DropExitKey deletes the keys of an exit.
func (l *Linux) DropExitKey(id string) error {
	return errors.Join(removeFile(l.exitFile(id, "key")), removeFile(l.exitFile(id, "psk")))
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Devices

func peerConfig(p netstate.Peer) (wgtypes.PeerConfig, error) {
	k, err := wgtypes.ParseKey(p.PublicKey)
	if err != nil {
		return wgtypes.PeerConfig{}, errors.New("device key")
	}
	return wgtypes.PeerConfig{PublicKey: k, ReplaceAllowedIPs: true, AllowedIPs: []net.IPNet{
		*ipnet(netip.PrefixFrom(p.Address4, 32)), *ipnet(netip.PrefixFrom(p.Address6, 128)),
	}}, nil
}

// SyncPeers removes devices nobody asked for and adds the missing ones.
// Devices that are already right keep their session.
func (l *Linux) SyncPeers(_ context.Context, v netstate.View) error {
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	dev, err := c.Device(netstate.TunnelLink)
	if err != nil {
		return err
	}
	have := map[wgtypes.Key]wgtypes.Peer{}
	for _, p := range dev.Peers {
		have[p.PublicKey] = p
	}
	var cfg wgtypes.Config
	want := map[wgtypes.Key]bool{}
	for _, p := range v.Peers {
		pc, err := peerConfig(p)
		if err != nil {
			return err
		}
		want[pc.PublicKey] = true
		if h, ok := have[pc.PublicKey]; !ok || !sameNets(h.AllowedIPs, pc.AllowedIPs) {
			cfg.Peers = append(cfg.Peers, pc)
		}
	}
	for k := range have {
		if !want[k] {
			// Removals go first, so an address can move to another key.
			cfg.Peers = slices.Insert(cfg.Peers, 0, wgtypes.PeerConfig{PublicKey: k, Remove: true})
		}
	}
	if len(cfg.Peers) == 0 {
		return nil
	}
	return c.ConfigureDevice(netstate.TunnelLink, cfg)
}

func sameNets(a, b []net.IPNet) bool {
	if len(a) != len(b) {
		return false
	}
	text := func(l []net.IPNet) []string {
		var out []string
		for _, n := range l {
			out = append(out, n.String())
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(text(a), text(b))
}

// PutPeer adds one device. The rules learn about it first, so there is no
// moment in which a known key has no profile.
func (l *Linux) PutPeer(_ context.Context, v netstate.View, p netstate.Peer) error {
	mark, on := v.PeerMark(p)
	if err := l.mapDevice(p, mark, on); err != nil {
		return err
	}
	pc, err := peerConfig(p)
	if err != nil {
		return err
	}
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.ConfigureDevice(netstate.TunnelLink, wgtypes.Config{Peers: []wgtypes.PeerConfig{pc}}); err != nil {
		return err
	}
	// Whatever the device had open belongs to its previous profile.
	return l.ForgetFlows(context.Background(), addresses(p))
}

// DropPeer removes a device from the tunnel, the rules and the table of open
// connections, in this order.
func (l *Linux) DropPeer(_ context.Context, p netstate.Peer) error {
	k, err := wgtypes.ParseKey(p.PublicKey)
	if err != nil {
		return errors.New("device key")
	}
	c, err := wgctrl.New()
	if err != nil {
		return err
	}
	defer c.Close()
	err = c.ConfigureDevice(netstate.TunnelLink, wgtypes.Config{Peers: []wgtypes.PeerConfig{{PublicKey: k, Remove: true, UpdateOnly: true}}})
	return errors.Join(err, l.mapDevice(p, 0, false), forget(addresses(p), nil))
}

// flows picks connections of some devices.
type flows struct {
	of   map[netip.Addr]bool
	keep []netip.Addr // the gateway's own addresses, where self service answers
}

func (f flows) MatchConntrackFlow(c *netlink.ConntrackFlow) bool {
	if to, ok := netip.AddrFromSlice(c.Forward.DstIP); ok && (c.Forward.Protocol == unix.IPPROTO_TCP || c.Forward.Protocol == unix.IPPROTO_UDP) && c.Forward.DstPort == netstate.SelfPort && slices.Contains(f.keep, to.Unmap()) {
		return false
	}
	for _, ip := range []net.IP{c.Forward.SrcIP, c.Forward.DstIP, c.Reverse.SrcIP, c.Reverse.DstIP} {
		if a, ok := netip.AddrFromSlice(ip); ok && f.of[a.Unmap()] {
			return true
		}
	}
	return false
}

// ForgetFlows ends connections here and inside every exit. The connection of a
// device to its own status page stays, because it takes no path that could
// change, and it often carries the very request that led here.
func (l *Linux) ForgetFlows(_ context.Context, devices []netip.Addr) error {
	return forget(devices, []netip.Addr{l.host.Gateway4(), l.host.Gateway6()})
}

func forget(devices, keep []netip.Addr) error {
	if len(devices) == 0 {
		return nil
	}
	match := flows{of: map[netip.Addr]bool{}, keep: keep}
	for _, a := range devices {
		match.of[a] = true
	}
	// The kernel goes through its whole table for each question, however few
	// connections there are, and that table grows with the memory of the machine.
	// So one question covers both families, and only what it finds costs another.
	drop := func() error {
		list, err := netlink.ConntrackTableList(netlink.ConntrackTable, unix.AF_UNSPEC)
		if err != nil && !errors.Is(err, netlink.ErrDumpInterrupted) {
			return err
		}
		found := map[netlink.InetFamily]bool{}
		if err != nil { // incomplete, so nothing can be ruled out
			found[unix.AF_INET], found[unix.AF_INET6] = true, true
		}
		for _, f := range list {
			if match.MatchConntrackFlow(f) {
				found[netlink.InetFamily(f.FamilyType)] = true
			}
		}
		for family := range found {
			if _, err := netlink.ConntrackDeleteFilters(netlink.ConntrackTable, family, match); err != nil {
				return err
			}
		}
		return nil
	}
	slots := namespaces()
	errs := make([]error, len(slots)+1)
	var wg sync.WaitGroup
	for i, slot := range slots {
		wg.Go(func() { errs[i] = inNamespace(slot, drop) })
	}
	errs[len(slots)] = drop()
	wg.Wait()
	return errors.Join(errs...)
}

// Namespaces

const nsDir = "/run/netns"

func namespaces() []int {
	var out []int
	list, _ := os.ReadDir(nsDir)
	for _, d := range list {
		if n, err := strconv.Atoi(strings.TrimPrefix(d.Name(), strings.TrimSuffix(netstate.Namespace(0), "0"))); err == nil && d.Name() == netstate.Namespace(n) {
			out = append(out, n)
		}
	}
	return out
}

func openNamespace(slot int) (netns.NsHandle, error) {
	return netns.GetFromPath(filepath.Join(nsDir, netstate.Namespace(slot)))
}

// inNamespace runs f on a thread that lives inside an exit's namespace.
// Sockets opened by f stay there, and programs started by f begin there.
func inNamespace(slot int, f func() error) error {
	done := make(chan error, 1)
	go func() {
		defer crash.Report()
		runtime.LockOSThread()
		home, err := netns.Get()
		if err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		defer home.Close()
		ns, err := openNamespace(slot)
		if err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		defer ns.Close()
		if err := netns.Set(ns); err != nil {
			runtime.UnlockOSThread()
			done <- err
			return
		}
		err = f()
		// A thread that cannot return stays locked, and Go throws it away.
		if netns.Set(home) == nil {
			runtime.UnlockOSThread()
		}
		done <- err
	}()
	return <-done
}

// Paths creates every way out that v needs. Nothing that already exists is
// taken away, so the previous version keeps working until it is dropped.
func (l *Linux) Paths(ctx context.Context, v netstate.View) error {
	used := v.Policy.InUse()
	var here []netip.Prefix
	exits := map[int]netstate.Exit{}
	for _, p := range used {
		if p.Mode == netstate.ModeExit {
			e, ok := v.Exits[p.ExitID]
			if !ok {
				return errors.New("exit is unknown")
			}
			exits[e.Slot] = e
			continue
		}
		here = append(here, netip.PrefixFrom(l.host.Resolver4(p.Slot), 32), netip.PrefixFrom(l.host.Resolver6(p.Slot), 128))
	}
	dummy, err := ensureLink(&netlink.Dummy{LinkAttrs: attrs(netstate.ResolverLink, 1500)})
	if err != nil {
		return err
	}
	if err := setAddresses(nil, dummy, here); err != nil {
		return err
	}
	if err := netlink.LinkSetUp(dummy); err != nil {
		return err
	}
	for _, slot := range sortedKeys(exits) {
		if err := l.exitPath(ctx, v, exits[slot]); err != nil {
			return fmt.Errorf("exit in slot %d: %w", slot, err)
		}
	}
	return l.routes(v)
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

var (
	outerHop = netip.MustParseAddr("fe80::ca7e:1") // the machine's side
	innerHop = netip.MustParseAddr("fe80::ca7e:2") // the namespace's side
)

// Missing looks for the parts that everything else hangs on. It asks the
// kernel only and starts no program.
func (l *Linux) Missing(v netstate.View) string {
	stands := func(h *netlink.Handle, name string) bool {
		link, err := h.LinkByName(name)
		return err == nil && link.Attrs().Flags&net.FlagUp != 0
	}
	here := &netlink.Handle{}
	for _, name := range []string{netstate.TunnelLink, netstate.ResolverLink} {
		if !stands(here, name) {
			return name
		}
	}
	for _, p := range v.Policy.InUse() {
		if p.Mode != netstate.ModeExit {
			continue
		}
		slot := v.Exits[p.ExitID].Slot
		if !stands(here, netstate.OuterLink(slot)) {
			return netstate.OuterLink(slot)
		}
		ns, err := openNamespace(slot)
		if err != nil {
			return netstate.Namespace(slot)
		}
		h, err := netlink.NewHandleAt(ns)
		ns.Close()
		if err != nil {
			return netstate.Namespace(slot)
		}
		ok := stands(h, netstate.ExitLink(slot)) && stands(h, netstate.InnerLink(slot))
		h.Close()
		if !ok {
			return netstate.ExitLink(slot)
		}
	}
	return ""
}

// exitPath builds one namespace. Its only door to the outside is the second
// tunnel, so there is nothing to fall back to when that tunnel is down.
func (l *Linux) exitPath(ctx context.Context, v netstate.View, e netstate.Exit) error {
	if _, err := os.Stat(filepath.Join(nsDir, netstate.Namespace(e.Slot))); err != nil {
		// When somebody removed the namespace, its resolvers still live in the
		// old one and hold the other end of the link pair. They start again.
		if err := endTunnel(e.Slot); err != nil {
			return err
		}
		if old, err := netlink.LinkByName(netstate.OuterLink(e.Slot)); err == nil {
			if err := netlink.LinkDel(old); err != nil {
				return err
			}
		}
		for _, p := range v.Policy.InUse() {
			if p.Mode == netstate.ModeExit && p.ExitID == e.ID {
				if err := removeFile(l.nsLink(p.Slot)); err != nil {
					return err
				}
			}
		}
		if err := systemctl(ctx, "restart", fmt.Sprintf("cavevpn-netns@%d.service", e.Slot)); err != nil {
			return err
		}
	}
	ns, err := openNamespace(e.Slot)
	if err != nil {
		return err
	}
	defer ns.Close()
	// Rules first. Until they are in, the namespace has no links at all.
	if err := inNamespace(e.Slot, func() error { return l.nft(ctx, v.Namespace(e)) }); err != nil {
		return err
	}
	wan, err := netlink.LinkByName(l.host.WANIface)
	if err != nil {
		return err
	}
	mtu := e.MTU
	if mtu == 0 {
		mtu = max(1280, wan.Attrs().MTU-tunnelOverhead)
	}

	outer, err := netlink.LinkByName(netstate.OuterLink(e.Slot))
	if err != nil {
		// The pair is born half inside, so the inner end never exists here.
		veth := &netlink.Veth{LinkAttrs: attrs(netstate.OuterLink(e.Slot), mtu), PeerName: netstate.InnerLink(e.Slot), PeerNamespace: netlink.NsFd(ns)}
		if err := netlink.LinkAdd(veth); err != nil {
			return fmt.Errorf("link pair: %w", err)
		}
		if outer, err = netlink.LinkByName(netstate.OuterLink(e.Slot)); err != nil {
			return err
		}
	}
	if err := prepareHop(&netlink.Handle{}, outer, outerHop); err != nil {
		return err
	}

	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		return err
	}
	defer h.Close()
	if err := l.exitTunnel(h, ns, e, mtu); err != nil {
		return err
	}
	return l.insideRoutes(h, v, e)
}

func prepareHop(h *netlink.Handle, link netlink.Link, addr netip.Addr) error {
	name := link.Attrs().Name
	if err := quiet("net/ipv6/conf/"+name+"/disable_ipv6", "0"); err != nil {
		return err
	}
	if err := errors.Join(quiet("net/ipv4/conf/"+name+"/rp_filter", "2"), quiet("net/ipv4/conf/"+name+"/src_valid_mark", "1")); err != nil {
		return err
	}
	if link.Attrs().OperState != netlink.OperUp {
		if err := h.LinkSetIP6AddrGenMode(link, 1); err != nil { // none: only our own address
			return err
		}
	}
	if err := h.AddrReplace(link, &netlink.Addr{IPNet: ipnet(netip.PrefixFrom(addr, 64)), Flags: unix.IFA_F_NODAD}); err != nil {
		return err
	}
	return h.LinkSetUp(link)
}

func (l *Linux) exitTunnel(h *netlink.Handle, ns netns.NsHandle, e netstate.Exit, mtu int) error {
	cfg, err := l.exitConfig(e)
	if err != nil {
		return err
	}
	name := netstate.ExitLink(e.Slot)
	inside, err := h.LinkByName(name)
	if err != nil {
		// WireGuard keeps its socket where the link was created. Creating it here
		// and moving it means encrypted packets use this machine's connection
		// while everything inside sees nothing but the tunnel.
		if half, err := netlink.LinkByName(name); err == nil {
			if err := netlink.LinkDel(half); err != nil {
				return err
			}
		}
		born := &netlink.Wireguard{LinkAttrs: attrs(name, mtu)}
		if err := netlink.LinkAdd(born); err != nil {
			return fmt.Errorf("second tunnel: %w", err)
		}
		if err := netlink.LinkSetNsFd(born, int(ns)); err != nil {
			return errors.Join(err, netlink.LinkDel(born))
		}
		if inside, err = h.LinkByName(name); err != nil {
			return err
		}
	}
	if inside.Attrs().MTU != mtu {
		if err := h.LinkSetMTU(inside, mtu); err != nil {
			return err
		}
	}
	if err := inNamespace(e.Slot, func() error {
		c, err := wgctrl.New()
		if err != nil {
			return err
		}
		defer c.Close()
		dev, err := c.Device(name)
		if err != nil {
			return err
		}
		if sameExit(dev, cfg) {
			return nil // keep the running session
		}
		return c.ConfigureDevice(name, cfg)
	}); err != nil {
		return err
	}
	var addrs []netip.Prefix
	if e.HasV4() {
		addrs = append(addrs, netip.PrefixFrom(e.Address4, 32))
	}
	if e.HasV6() {
		addrs = append(addrs, netip.PrefixFrom(e.Address6, 128))
	}
	if err := setAddresses(h, inside, addrs); err != nil {
		return err
	}
	return h.LinkSetUp(inside)
}

func (l *Linux) exitConfig(e netstate.Exit) (wgtypes.Config, error) {
	var cfg wgtypes.Config
	key, err := loadKey(l.exitFile(e.ID, "key"), false)
	if err != nil {
		return cfg, fmt.Errorf("the key of the exit is missing: %w", err)
	}
	if key.PublicKey().String() != e.OwnKey {
		return cfg, errors.New("the key of the exit does not match")
	}
	server, err := wgtypes.ParseKey(e.PublicKey)
	if err != nil {
		return cfg, err
	}
	peer := wgtypes.PeerConfig{PublicKey: server, Endpoint: net.UDPAddrFromAddrPort(e.Endpoint), ReplaceAllowedIPs: true}
	if e.HasV4() {
		peer.AllowedIPs = append(peer.AllowedIPs, *ipnet(netip.MustParsePrefix("0.0.0.0/0")))
	}
	if e.HasV6() {
		peer.AllowedIPs = append(peer.AllowedIPs, *ipnet(netip.MustParsePrefix("::/0")))
	}
	psk, err := loadKey(l.exitFile(e.ID, "psk"), false)
	switch {
	case err == nil:
		peer.PresharedKey = &psk
	case !errors.Is(err, fs.ErrNotExist):
		return cfg, err
	default:
		peer.PresharedKey = &wgtypes.Key{}
	}
	keep := 25 * time.Second // without it nobody notices a dead exit
	if e.Keepalive > 0 {
		keep = time.Duration(e.Keepalive) * time.Second
	}
	peer.PersistentKeepaliveInterval = &keep
	return wgtypes.Config{PrivateKey: &key, ReplacePeers: true, Peers: []wgtypes.PeerConfig{peer}}, nil
}

func sameExit(dev *wgtypes.Device, cfg wgtypes.Config) bool {
	if dev.PrivateKey != *cfg.PrivateKey || len(dev.Peers) != 1 {
		return false
	}
	a, b := dev.Peers[0], cfg.Peers[0]
	return a.PublicKey == b.PublicKey && a.PresharedKey == *b.PresharedKey && a.Endpoint != nil && a.Endpoint.String() == b.Endpoint.String() &&
		a.PersistentKeepaliveInterval == *b.PersistentKeepaliveInterval && sameNets(a.AllowedIPs, b.AllowedIPs)
}

// insideRoutes finishes the namespace: devices are behind the machine, the
// resolvers of its profiles live here, and everything else is the tunnel.
func (l *Linux) insideRoutes(h *netlink.Handle, v netstate.View, e netstate.Exit) error {
	return inNamespace(e.Slot, func() error {
		for _, s := range [][2]string{{"net/ipv4/ip_forward", "1"}, {"net/ipv6/conf/all/forwarding", "1"}, {"net/ipv4/conf/" + netstate.ExitLink(e.Slot) + "/rp_filter", "2"}} {
			if err := quiet(s[0], s[1]); err != nil {
				return err
			}
		}
		lo, err := h.LinkByName("lo")
		if err != nil {
			return err
		}
		var names []netip.Prefix
		for _, p := range v.Policy.InUse() {
			if p.Mode == netstate.ModeExit && p.ExitID == e.ID {
				names = append(names, netip.PrefixFrom(l.host.Resolver4(p.Slot), 32), netip.PrefixFrom(l.host.Resolver6(p.Slot), 128))
			}
		}
		if err := setAddresses(h, lo, names); err != nil {
			return err
		}
		if err := h.LinkSetUp(lo); err != nil {
			return err
		}
		inner, err := h.LinkByName(netstate.InnerLink(e.Slot))
		if err != nil {
			return err
		}
		if err := prepareHop(h, inner, innerHop); err != nil {
			return err
		}
		out, err := h.LinkByName(netstate.ExitLink(e.Slot))
		if err != nil {
			return err
		}
		var routes []*netlink.Route
		for _, p := range []netip.Prefix{l.host.Tunnel4.Masked(), l.host.Tunnel6.Masked()} {
			routes = append(routes, viaHop(p, inner, outerHop, unix.RT_TABLE_MAIN))
		}
		for _, f := range []struct {
			on  bool
			all string
		}{{e.HasV4(), "0.0.0.0/0"}, {e.HasV6(), "::/0"}} {
			routes = append(routes, nowhere(netip.MustParsePrefix(f.all), unix.RT_TABLE_MAIN))
			if f.on {
				routes = append(routes, &netlink.Route{LinkIndex: out.Attrs().Index, Dst: ipnet(netip.MustParsePrefix(f.all)), Priority: 10})
			}
		}
		for _, r := range routes {
			if err := h.RouteReplace(r); err != nil {
				return fmt.Errorf("route %s: %w", r.Dst, err)
			}
		}
		return nil
	})
}

// viaHop is a route to the other end of a link pair. IPv4 uses the IPv6
// neighbour too, so the pair needs no IPv4 addresses of its own.
func viaHop(p netip.Prefix, link netlink.Link, hop netip.Addr, table int) *netlink.Route {
	r := &netlink.Route{LinkIndex: link.Attrs().Index, Dst: ipnet(p), Table: table, Priority: 10}
	if p.Addr().Is4() {
		r.Via = &netlink.Via{AddrFamily: unix.AF_INET6, Addr: hop.AsSlice()}
		r.Flags = int(netlink.FLAG_ONLINK)
	} else {
		r.Gw = hop.AsSlice()
	}
	return r
}

// nowhere refuses what no better route takes.
func nowhere(p netip.Prefix, table int) *netlink.Route {
	return &netlink.Route{Dst: ipnet(p), Table: table, Type: unix.RTN_UNREACHABLE, Priority: 1 << 30}
}

// routes sends each profile to its own table. The refusing routes exist before
// any rule points at them.
func (l *Linux) routes(v netstate.View) error {
	every := []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}
	for _, p := range every {
		if err := netlink.RouteReplace(nowhere(p, netstate.CatchAll)); err != nil {
			return fmt.Errorf("refusing route: %w", err)
		}
	}
	type key struct {
		family, priority int
	}
	want := map[key]netlink.Rule{}
	add := func(priority, table int, mark uint32) {
		for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
			r := netlink.NewRule()
			r.Family, r.Priority, r.Table, r.IifName = fam, priority, table, netstate.TunnelLink
			if mark != 0 {
				all := ^uint32(0)
				r.Mark, r.Mask = mark, &all
			}
			want[key{fam, priority}] = *r
		}
	}
	add(netstate.CatchAll, netstate.CatchAll, 0)
	for _, p := range v.Policy.InUse() {
		switch p.Mode {
		case netstate.ModeHome, netstate.ModeServer:
			add(netstate.RulePriority(p.Slot), unix.RT_TABLE_MAIN, netstate.Mark(p.Slot))
		case netstate.ModeExit:
			e := v.Exits[p.ExitID]
			table := netstate.RoutingTable(e.Slot)
			outer, err := netlink.LinkByName(netstate.OuterLink(e.Slot))
			if err != nil {
				return err
			}
			list := []*netlink.Route{nowhere(every[0], table), nowhere(every[1], table),
				viaHop(netip.PrefixFrom(l.host.Resolver4(p.Slot), 32), outer, innerHop, table),
				viaHop(netip.PrefixFrom(l.host.Resolver6(p.Slot), 128), outer, innerHop, table)}
			if e.HasV4() {
				list = append(list, viaHop(every[0], outer, innerHop, table))
			}
			if e.HasV6() {
				list = append(list, viaHop(every[1], outer, innerHop, table))
			}
			for _, r := range list {
				if err := netlink.RouteReplace(r); err != nil {
					return fmt.Errorf("route %s: %w", r.Dst, err)
				}
			}
			add(netstate.RulePriority(p.Slot), table, netstate.Mark(p.Slot))
		}
	}
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		have, err := netlink.RuleList(fam)
		if err != nil {
			return err
		}
		for _, r := range have {
			if !ownRule(r) {
				continue
			}
			k := key{fam, r.Priority}
			if w, ok := want[k]; ok && r.Table == w.Table && r.Mark == w.Mark && r.IifName == w.IifName {
				delete(want, k)
				continue
			}
			r.Family = fam
			if err := netlink.RuleDel(&r); err != nil {
				return fmt.Errorf("old rule: %w", err)
			}
		}
	}
	for _, r := range want {
		if err := netlink.RuleAdd(&r); err != nil {
			return fmt.Errorf("rule: %w", err)
		}
	}
	return nil
}

func ownRule(r netlink.Rule) bool {
	return r.IifName == netstate.TunnelLink && r.Priority > netstate.RulePriority(0) && r.Priority <= netstate.CatchAll
}

// Tidy removes namespaces and resolvers that v does not use.
func (l *Linux) Tidy(ctx context.Context, v netstate.View) error {
	slots, exits := map[int]bool{}, map[int]bool{}
	for _, p := range v.Policy.InUse() {
		slots[p.Slot] = true
		if p.Mode == netstate.ModeExit {
			exits[v.Exits[p.ExitID].Slot] = true
		}
	}
	var units []string
	list, err := os.ReadDir(filepath.Join(l.dir.Run, "dns"))
	if err != nil {
		return err
	}
	for _, d := range list {
		if n, err := strconv.Atoi(strings.TrimSuffix(d.Name(), ".conf")); err == nil && !slots[n] {
			units = append(units, resolverUnit(n))
		}
	}
	if len(units) > 0 {
		if err := systemctl(ctx, append([]string{"stop"}, units...)...); err != nil {
			return err
		}
	}
	for _, d := range list {
		if n, err := strconv.Atoi(strings.TrimSuffix(d.Name(), ".conf")); err == nil && !slots[n] {
			if err := errors.Join(removeFile(filepath.Join(l.dir.Run, "dns", d.Name())), removeFile(l.nsLink(n))); err != nil {
				return err
			}
		}
	}
	for _, n := range namespaces() {
		if exits[n] {
			continue
		}
		if err := l.dropExitPath(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

// endTunnel removes the second tunnel of a slot from its namespace. Removing the
// namespace is not enough: a connection of the resolver that nobody closed keeps
// it alive without a name for a minute, and the tunnel in it. If the same exit
// is used again by then, two tunnels with one key take the session from each
// other, and devices hear nothing for 15 seconds each time.
func endTunnel(slot int) error {
	name := netstate.ExitLink(slot)
	outer, err := netlink.LinkByName(netstate.OuterLink(slot))
	if err == nil && outer.Attrs().NetNsID >= 0 {
		// The other end of the pair leads there, also when the name is gone.
		r := nl.NewNetlinkRequest(unix.RTM_DELLINK, unix.NLM_F_ACK)
		r.AddData(nl.NewIfInfomsg(unix.AF_UNSPEC))
		r.AddData(nl.NewRtAttr(unix.IFLA_TARGET_NETNSID, nl.Uint32Attr(uint32(outer.Attrs().NetNsID))))
		r.AddData(nl.NewRtAttr(unix.IFLA_IFNAME, nl.ZeroTerminated(name)))
		if _, err := r.Execute(unix.NETLINK_ROUTE, 0); err != nil && !errors.Is(err, unix.ENODEV) {
			return fmt.Errorf("second tunnel: %w", err)
		}
		return nil
	}
	ns, err := openNamespace(slot)
	if err != nil {
		return nil // neither a pair nor a namespace, so there is no tunnel
	}
	defer ns.Close()
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		return err
	}
	defer h.Close()
	if link, err := h.LinkByName(name); err == nil {
		return h.LinkDel(link)
	}
	return nil
}

func (l *Linux) dropExitPath(ctx context.Context, slot int) error {
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		old, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: netstate.RoutingTable(slot)}, netlink.RT_FILTER_TABLE)
		if err != nil {
			return err
		}
		for _, r := range old {
			_ = netlink.RouteDel(&r)
		}
	}
	if err := endTunnel(slot); err != nil {
		return err
	}
	if link, err := netlink.LinkByName(netstate.OuterLink(slot)); err == nil {
		if err := netlink.LinkDel(link); err != nil {
			return err
		}
	}
	return systemctl(ctx, "stop", fmt.Sprintf("cavevpn-netns@%d.service", slot))
}

// Remove takes the project off the machine and puts old settings back.
func (l *Linux) Remove(ctx context.Context) error {
	var errs []error
	keep := func(err error) { errs = append(errs, err) }
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		rules, err := netlink.RuleList(fam)
		keep(err)
		for _, r := range rules {
			if ownRule(r) {
				r.Family = fam
				keep(netlink.RuleDel(&r))
			}
		}
		old, err := netlink.RouteListFiltered(fam, &netlink.Route{Table: netstate.CatchAll}, netlink.RT_FILTER_TABLE)
		keep(err)
		for _, r := range old {
			keep(netlink.RouteDel(&r))
		}
	}
	// The tunnel goes before the rules, so no device is connected without them.
	for _, name := range []string{netstate.TunnelLink} {
		if link, err := netlink.LinkByName(name); err == nil {
			keep(netlink.LinkDel(link))
		}
	}
	empty := netstate.View{Host: l.host}
	keep(l.Tidy(ctx, empty))
	if link, err := netlink.LinkByName(netstate.ResolverLink); err == nil {
		keep(netlink.LinkDel(link))
	}
	keep(l.dropTable())
	l.mu.Lock()
	before := l.system.Before
	l.mu.Unlock()
	for name, was := range before {
		if err := quiet(name, was); err != nil && !errors.Is(err, fs.ErrNotExist) {
			keep(err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	return (store{l.dir.State}).remove(fileSystem)
}
