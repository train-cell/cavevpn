package linux

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

var errForeignLink = errors.New("a link with our name belongs to something else")

// ownLink returns our link, nil when there is none, and an error when the name
// is taken by somebody else.
func ownLink(name string) (netlink.Link, error) {
	l, err := netlink.LinkByName(name)
	if err != nil {
		var nf netlink.LinkNotFoundError
		if errors.As(err, &nf) {
			return nil, nil
		}
		return nil, err
	}
	if !isOurs(l) {
		return l, errForeignLink
	}
	return l, nil
}

func isOurs(l netlink.Link) bool {
	return l.Attrs().Group == linkGroup || l.Attrs().Alias == linkAlias
}

// addLink creates a link that carries our mark from its first moment.
func addLink(name string, l netlink.Link) (netlink.Link, error) {
	if name == tunnelLink {
		// Rules of an earlier tunnel lead to a table that only says "unreachable"
		// until the new routes are in. The first answer of the exit comes faster
		// than that, and the reverse path check of the kernel would discard it.
		// WireGuard then waits five seconds. Until the rules are back the guard
		// blocks everything.
		if err := removeRules(); err != nil {
			return nil, err
		}
	}
	at := l.Attrs()
	*at = netlink.NewLinkAttrs()
	at.Name, at.Group = name, linkGroup
	if err := netlink.LinkAdd(l); err != nil {
		return nil, err
	}
	made, err := ownLink(name)
	if err != nil {
		return nil, err
	}
	if made == nil {
		return nil, unix.ENODEV
	}
	return made, netlink.LinkSetAlias(made, linkAlias)
}

func deleteLink(name string) error {
	l, err := ownLink(name)
	if err != nil || l == nil {
		return err
	}
	return netlink.LinkDel(l)
}

// ensureTunnelLink creates the kernel WireGuard link or updates the existing
// one in place, so that a switch between exits keeps queued packets.
func (a *Adapter) ensureTunnelLink(t *platform.Tunnel, uplinkMTU int, ipv6 bool) (netlink.Link, error) {
	hasV6 := false
	for _, p := range t.Addresses {
		hasV6 = hasV6 || p.Addr().Is6()
	}
	mtu := t.MTU
	if mtu == 0 {
		mtu = tunnelMTU(uplinkMTU, hasV6)
	}

	l, err := ownLink(tunnelLink)
	if err != nil {
		return nil, err
	}
	if l == nil {
		if l, err = addLink(tunnelLink, &netlink.Wireguard{}); err != nil {
			return nil, err
		}
	}
	if l.Attrs().MTU != mtu {
		if err := netlink.LinkSetMTU(l, mtu); err != nil {
			return nil, err
		}
	}
	if err := a.configurePeer(t); err != nil {
		return nil, err
	}
	if err := setAddresses(l, t.Addresses, ipv6); err != nil {
		return nil, err
	}
	return l, netlink.LinkSetUp(l)
}

// configurePeer applies keys and the single peer. An unchanged peer keeps its
// session, so applying the same plan twice interrupts nothing.
func (a *Adapter) configurePeer(t *platform.Tunnel) error {
	wg, err := a.wireguard()
	if err != nil {
		return err
	}
	dev, err := wg.Device(tunnelLink)
	if err != nil {
		return err
	}
	priv, err := wgtypes.NewKey(t.PrivateKey)
	if err != nil {
		return err
	}
	pub, err := wgtypes.NewKey(t.PublicKey)
	if err != nil {
		return err
	}
	mark := transportMark
	keep := t.Keepalive
	peer := wgtypes.PeerConfig{
		PublicKey: pub, Endpoint: net.UDPAddrFromAddrPort(t.Endpoint),
		PersistentKeepaliveInterval: &keep, ReplaceAllowedIPs: true,
	}
	psk := wgtypes.Key{} // zero removes an older one
	if len(t.PresharedKey) == 32 {
		copy(psk[:], t.PresharedKey)
	}
	peer.PresharedKey = &psk
	for _, p := range t.AllowedIPs {
		peer.AllowedIPs = append(peer.AllowedIPs, *ipnet(p.Masked()))
	}
	cfg := wgtypes.Config{FirewallMark: &mark, ReplacePeers: true, Peers: []wgtypes.PeerConfig{peer}}
	if dev.PrivateKey != priv {
		// The session ends with the old key, and its last handshake would still pass
		// for an answer to the new one.
		cfg.PrivateKey = &priv
	} else if len(dev.Peers) == 1 && dev.Peers[0].PublicKey == pub {
		cfg.ReplacePeers = false
	}
	return wg.ConfigureDevice(tunnelLink, cfg)
}

func sameTunnel(d *wgtypes.Device, t *platform.Tunnel) bool {
	var exits [][]byte
	for _, p := range d.Peers {
		exits = append(exits, p.PublicKey[:])
	}
	return local.SameTunnel(t, d.PublicKey[:], exits...)
}

// useKey gives a link that is there already the key for the next exit, because
// NetworkManager keeps the private key of a running link and an exit that knows
// this computer by another key never answers. It has to be there before the new
// peer: the first handshake begins at once, and WireGuard waits five seconds for
// the second.
//
// The earlier exit gets nothing to carry first. Otherwise the next packet of a
// program would greet it with the new key, and whoever runs it could tell that
// both keys are of one computer. NetworkManager removes it when it sets the next
// one.
func (a *Adapter) useKey(t *platform.Tunnel) error {
	if l, err := ownLink(tunnelLink); err != nil || l == nil {
		return err
	}
	key, err := wgtypes.NewKey(t.PrivateKey)
	if err != nil {
		return err
	}
	d, err := a.device()
	if err != nil || d.PrivateKey == key {
		return err
	}
	var peers []wgtypes.PeerConfig
	for _, p := range d.Peers {
		c := wgtypes.PeerConfig{PublicKey: p.PublicKey, UpdateOnly: true, ReplaceAllowedIPs: true, PersistentKeepaliveInterval: new(time.Duration)}
		if bytes.Equal(p.PublicKey[:], t.PublicKey) {
			// Its session ends with the old key, and its last handshake would still
			// pass for an answer to the new one.
			c = wgtypes.PeerConfig{PublicKey: p.PublicKey, Remove: true}
		}
		peers = append(peers, c)
	}
	if err := a.wg.ConfigureDevice(tunnelLink, wgtypes.Config{Peers: peers}); err != nil {
		return err
	}
	return a.wg.ConfigureDevice(tunnelLink, wgtypes.Config{PrivateKey: &key})
}

// dropOthers leaves only the chosen exit on the link. NetworkManager removes what
// it has set before, and adds the chosen exit beside one that another program has
// put there. It comes last, because the handshake with the chosen one has begun
// by now and has to go on.
func (a *Adapter) dropOthers(t *platform.Tunnel) error {
	d, err := a.device()
	if err != nil {
		return err
	}
	var others []wgtypes.PeerConfig
	for _, p := range d.Peers {
		if !bytes.Equal(p.PublicKey[:], t.PublicKey) {
			others = append(others, wgtypes.PeerConfig{PublicKey: p.PublicKey, Remove: true})
		}
	}
	if len(others) == 0 {
		return nil
	}
	return a.wg.ConfigureDevice(tunnelLink, wgtypes.Config{Peers: others})
}

// dropStaged discards packets of applications that WireGuard still keeps for an
// exit it has no session with. They were accepted before the hold and would
// leave with the first handshake, before anybody checked the tunnel. Taking the
// peer out and putting it back empties that queue. With a running session
// nothing waits, and the session stays.
func (a *Adapter) dropStaged() error {
	if l, err := ownLink(tunnelLink); err != nil || l == nil {
		return err
	}
	wg, err := a.wireguard()
	if err != nil {
		return err
	}
	dev, err := wg.Device(tunnelLink)
	if err != nil {
		return err
	}
	const renewAfter = 2 * time.Minute // WireGuard asks for new keys after this time
	var peers []wgtypes.PeerConfig
	for _, p := range dev.Peers {
		if time.Since(p.LastHandshakeTime) < renewAfter {
			continue
		}
		psk, keep := p.PresharedKey, p.PersistentKeepaliveInterval
		peers = append(peers, wgtypes.PeerConfig{PublicKey: p.PublicKey, Remove: true},
			wgtypes.PeerConfig{PublicKey: p.PublicKey, PresharedKey: &psk, Endpoint: p.Endpoint,
				PersistentKeepaliveInterval: &keep, ReplaceAllowedIPs: true, AllowedIPs: p.AllowedIPs})
	}
	if len(peers) == 0 {
		return nil
	}
	return wg.ConfigureDevice(tunnelLink, wgtypes.Config{Peers: peers})
}

func setAddresses(l netlink.Link, want []netip.Prefix, ipv6 bool) error {
	have, err := netlink.AddrList(l, netlink.FAMILY_ALL)
	if err != nil {
		return err
	}
	for _, p := range want {
		if p.Addr().Is6() {
			if !ipv6 {
				continue
			}
			// The person may have IPv6 off by default. This link needs it to
			// carry, or to block, IPv6.
			_ = os.WriteFile("/proc/sys/net/ipv6/conf/"+l.Attrs().Name+"/disable_ipv6", []byte("0"), 0o644)
		}
		n := ipnet(p)
		if slices.ContainsFunc(have, func(h netlink.Addr) bool { return h.IPNet.String() == n.String() }) {
			continue
		}
		// No prefix route: the main routing table stays exactly as it was.
		ad := &netlink.Addr{IPNet: n, Flags: unix.IFA_F_NOPREFIXROUTE}
		if p.Addr().Is6() {
			ad.Flags |= unix.IFA_F_NODAD
		}
		if err := netlink.AddrReplace(l, ad); err != nil {
			return fmt.Errorf("address: %w", err)
		}
	}
	for _, h := range have {
		if h.IP.IsLinkLocalUnicast() {
			continue
		}
		if !slices.ContainsFunc(want, func(p netip.Prefix) bool { return ipnet(p).String() == h.IPNet.String() }) {
			if err := netlink.AddrDel(l, &h); err != nil && !errors.Is(err, unix.EADDRNOTAVAIL) {
				return err
			}
		}
	}
	return nil
}

func ipnet(p netip.Prefix) *net.IPNet {
	return &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}
}

func prefixOf(n *net.IPNet) (netip.Prefix, bool) {
	if n == nil {
		return netip.Prefix{}, false
	}
	a, ok := netip.AddrFromSlice(n.IP)
	ones, bits := n.Mask.Size()
	a = a.Unmap()
	return netip.PrefixFrom(a, ones), ok && bits == a.BitLen()
}

func (a *Adapter) wireguard() (*wgctrl.Client, error) {
	a.wgOnce.Do(func() { a.wg, a.wgErr = wgctrl.New() })
	return a.wg, a.wgErr
}

// peerState is what the kernel knows about the current peer.
type peerState struct {
	endpoint  netip.AddrPort
	publicKey wgtypes.Key
	handshake time.Time
	rx, tx    uint64
}

func (a *Adapter) peer() (peerState, error) {
	d, err := a.device()
	if err != nil {
		return peerState{}, err
	}
	return onlyPeer(d)
}

func (a *Adapter) device() (*wgtypes.Device, error) {
	wg, err := a.wireguard()
	if err != nil {
		return nil, err
	}
	return wg.Device(tunnelLink)
}

func onlyPeer(d *wgtypes.Device) (peerState, error) {
	var s peerState
	if len(d.Peers) != 1 {
		return s, os.ErrNotExist
	}
	p := d.Peers[0]
	s.publicKey, s.handshake = p.PublicKey, p.LastHandshakeTime
	s.rx, s.tx = uint64(p.ReceiveBytes), uint64(p.TransmitBytes)
	if p.Endpoint != nil {
		ep := p.Endpoint.AddrPort()
		s.endpoint = netip.AddrPortFrom(ep.Addr().Unmap(), ep.Port())
	}
	return s, nil
}

// ensureDNSLink gives the resolver setting a link of its own when there is no
// tunnel. Removing the link undoes the setting completely, and the links of the
// person are never changed.
func ensureDNSLink() (netlink.Link, error) {
	l, err := ownLink(dnsLink)
	if err != nil {
		return nil, err
	}
	if l == nil {
		if l, err = addLink(dnsLink, &netlink.Dummy{}); err != nil {
			return nil, err
		}
	}
	if err := setAddresses(l, []netip.Prefix{dnsLinkAddress}, false); err != nil {
		return nil, err
	}
	return l, netlink.LinkSetUp(l)
}

// digest shortens a description of what was written, so the journal can detect
// a later change without holding addresses.
func digest(parts ...any) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%v\x00", p)
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
