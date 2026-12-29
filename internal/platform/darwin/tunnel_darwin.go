package darwin

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

// userspace runs WireGuard inside this process. The link disappears together
// with the process, and the guard then keeps everything closed.
type userspace struct {
	dev  *device.Device
	bind *cardBind
	link int
	peer string // settings of the peer, to put it back after dropStaged
}

func openTunnel(mtu int) (wire, error) {
	t, err := tun.CreateTUN(tunnelLink, mtu)
	if err != nil {
		return nil, err
	}
	ifi, err := net.InterfaceByName(tunnelLink)
	if err != nil {
		_ = t.Close()
		return nil, err
	}
	return newUserspace(t, ifi.Index), nil
}

func newUserspace(t tun.Device, link int) *userspace {
	b := &cardBind{}
	// The library writes keys and addresses only at levels that are off here.
	return &userspace{dev: device.NewDevice(t, b, device.NewLogger(device.LogLevelSilent, "")), bind: b, link: link}
}

func (u *userspace) index() int { return u.link }

func (u *userspace) configure(t *platform.Tunnel, card int) error {
	if err := u.moveTo(card); err != nil {
		return err
	}
	have, err := u.stats()
	if err != nil {
		return err
	}
	var b strings.Builder
	set := func(k, v string) { b.WriteString(k + "=" + v + "\n") }
	set("private_key", hex.EncodeToString(t.PrivateKey))
	if !local.SameTunnel(t, have.own, have.peers...) { // the same peer keeps its session
		set("replace_peers", "true")
	}
	b.WriteString(peerSettings(t))
	if err := u.dev.IpcSet(b.String()); err != nil {
		return errors.New("the tunnel refused its settings") // the library may name values
	}
	u.peer = peerSettings(t)
	return u.dev.Up()
}

func peerSettings(t *platform.Tunnel) string {
	var b strings.Builder
	set := func(k, v string) { b.WriteString(k + "=" + v + "\n") }
	set("public_key", hex.EncodeToString(t.PublicKey))
	psk := t.PresharedKey
	if len(psk) != 32 {
		psk = make([]byte, 32) // zero removes an older one
	}
	set("preshared_key", hex.EncodeToString(psk))
	set("endpoint", t.Endpoint.String())
	set("persistent_keepalive_interval", strconv.Itoa(int(t.Keepalive/time.Second)))
	set("replace_allowed_ips", "true")
	for _, p := range t.AllowedIPs {
		set("allowed_ip", p.Masked().String())
	}
	return b.String()
}

// dropStaged discards packets that still wait for an exit without a session.
// They were accepted before a hold and would leave with the first handshake.
func (u *userspace) dropStaged() error {
	const renewAfter = 2 * time.Minute
	s, err := u.stats()
	if err != nil || len(s.peers) == 0 || time.Since(s.handshake) < renewAfter {
		return err
	}
	if err := u.dev.IpcSet("public_key=" + hex.EncodeToString(s.peers[0]) + "\nremove=true\n"); err != nil {
		return errors.New("the tunnel refused to drop its queue")
	}
	if err := u.dev.IpcSet(u.peer); err != nil {
		return errors.New("the tunnel refused its settings")
	}
	return nil
}

// moveTo ties the transport to one network card. Without that, the routes of
// the tunnel would send its own packets back into it.
func (u *userspace) moveTo(card int) error {
	if !u.bind.use(card) {
		return nil
	}
	return u.dev.BindUpdate()
}

func (u *userspace) stats() (wireStats, error) {
	out, err := u.dev.IpcGet()
	if err != nil {
		return wireStats{}, err
	}
	return parseStats(out), nil
}

func (u *userspace) close() error { u.dev.Close(); return nil }

// cardUp belongs to the tunnel's way out: whether that card is there and switched on.
func (system) cardUp(index int) bool {
	i, err := net.InterfaceByIndex(index)
	return err == nil && i.Flags&net.FlagUp != 0
}

// cardBind is a UDP transport on one network card.
type cardBind struct {
	mu     sync.Mutex
	card   int
	v4, v6 *net.UDPConn
}

type endpoint netip.AddrPort

func (e endpoint) ClearSrc()           {}
func (e endpoint) SrcToString() string { return "" }
func (e endpoint) DstToString() string { return netip.AddrPort(e).String() }
func (e endpoint) DstToBytes() []byte  { b, _ := netip.AddrPort(e).MarshalBinary(); return b }
func (e endpoint) DstIP() netip.Addr   { return netip.AddrPort(e).Addr() }
func (e endpoint) SrcIP() netip.Addr   { return netip.Addr{} }

// use reports whether the card changed.
func (b *cardBind) use(card int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := b.card != card
	b.card = card
	return changed
}

func (b *cardBind) listen(network string, port uint16, level, option int) (*net.UDPConn, error) {
	card := b.card
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var e error
		if err := c.Control(func(fd uintptr) {
			if card != 0 {
				e = unix.SetsockoptInt(int(fd), level, option, card)
			}
			// Room for a burst while the agent is busy.
			_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_RCVBUF, 4<<20)
			_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUF, 4<<20)
		}); err != nil {
			return err
		}
		return e
	}}
	pc, err := lc.ListenPacket(context.Background(), network, ":"+strconv.Itoa(int(port)))
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}

func (b *cardBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.v4 != nil || b.v6 != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	v4, err4 := b.listen("udp4", port, unix.IPPROTO_IP, unix.IP_BOUND_IF)
	if err4 == nil {
		port = uint16(v4.LocalAddr().(*net.UDPAddr).Port)
	}
	v6, err6 := b.listen("udp6", port, unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF)
	if err6 == nil && err4 != nil {
		port = uint16(v6.LocalAddr().(*net.UDPAddr).Port)
	}
	if err4 != nil && err6 != nil {
		return nil, 0, errors.Join(err4, err6)
	}
	var fns []conn.ReceiveFunc
	for _, c := range []*net.UDPConn{v4, v6} {
		if c == nil {
			continue
		}
		fns = append(fns, func(bufs [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
			n, from, err := c.ReadFromUDPAddrPort(bufs[0])
			if err != nil {
				return 0, err
			}
			sizes[0], eps[0] = n, endpoint(netip.AddrPortFrom(from.Addr().Unmap(), from.Port()))
			return 1, nil
		})
	}
	b.v4, b.v6 = v4, v6
	return fns, port, nil
}

func (b *cardBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var errs []error
	for _, c := range []*net.UDPConn{b.v4, b.v6} {
		if c != nil {
			errs = append(errs, c.Close())
		}
	}
	b.v4, b.v6 = nil, nil
	return errors.Join(errs...)
}

func (b *cardBind) SetMark(uint32) error { return nil } // macOS has no packet marks
func (b *cardBind) BatchSize() int       { return 1 }

func (b *cardBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	ap, err := netip.ParseAddrPort(s)
	return endpoint(ap), err
}

func (b *cardBind) Send(bufs [][]byte, ep conn.Endpoint) error {
	e, ok := ep.(endpoint)
	if !ok {
		return conn.ErrWrongEndpointType
	}
	to := netip.AddrPort(e)
	b.mu.Lock()
	c := b.v4
	if to.Addr().Is6() {
		c = b.v6
	}
	b.mu.Unlock()
	if c == nil {
		return fmt.Errorf("no socket: %w", syscall.EAFNOSUPPORT)
	}
	for _, buf := range bufs {
		if _, err := c.WriteToUDPAddrPort(buf, to); err != nil {
			return err
		}
	}
	return nil
}
