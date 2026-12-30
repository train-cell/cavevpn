package gatewayclient

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/netstate"
	"github.com/train-cell/cavevpn/internal/onepacket"
)

// errSilent means that nobody answered. WireGuard says nothing to a key it does
// not know, so a gateway that is off and one whose owner did not approve this
// computer yet look the same.
var errSilent = errors.New("no answer")

const (
	knockEach  = 3500 * time.Millisecond
	knockAgain = 600 * time.Millisecond
)

// wire is a tunnel that exists in memory only. The system never sees an
// interface, a route or a rule, and this computer's traffic stays where it is.
type wire struct {
	out    chan []byte
	in     chan []byte
	events chan tun.Event
	once   sync.Once
	gone   chan struct{}
}

func newWire() *wire {
	return &wire{out: make(chan []byte, 8), in: make(chan []byte, 8), events: make(chan tun.Event), gone: make(chan struct{})}
}

func (w *wire) File() *os.File           { return nil }
func (w *wire) MTU() (int, error)        { return 1280, nil }
func (w *wire) Name() (string, error)    { return "memory", nil }
func (w *wire) Events() <-chan tun.Event { return w.events }
func (w *wire) BatchSize() int           { return 1 }

func (w *wire) Close() error {
	w.once.Do(func() { close(w.gone); close(w.events) })
	return nil
}

func (w *wire) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	select {
	case p := <-w.out:
		sizes[0] = copy(bufs[0][offset:], p)
		return 1, nil
	case <-w.gone:
		return 0, os.ErrClosed
	}
}

func (w *wire) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		select {
		case w.in <- append([]byte(nil), b[offset:]...):
		case <-w.gone:
			return 0, os.ErrClosed
		default: // nobody waits for more than one answer
		}
	}
	return len(bufs), nil
}

// question builds one request with an identity of its own, so an answer to an
// older one is never taken for a new one.
func question(code string) (invite.Ask, []byte, error) {
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return invite.Ask{}, nil, err
	}
	q := invite.Ask{SchemaVersion: 1, ID: hex.EncodeToString(id[:]), Code: code}
	b, err := json.Marshal(q)
	return q, b, err
}

func answerTo(q invite.Ask, i invite.Invite, b []byte) (invite.Answer, bool) {
	a, err := invite.Open(b, i.ChannelKey, q, i.Addresses)
	return a, err == nil
}

// knock asks the gateway through a tunnel of its own. It tries the addresses
// of the gateway one after the other and returns the one that answered.
func knock(ctx context.Context, private []byte, i invite.Invite, first int, code string) (invite.Answer, int, error) {
	order := []int{}
	if first >= 0 && first < len(i.Endpoints) {
		order = append(order, first)
	}
	for n := range i.Endpoints {
		if n != first {
			order = append(order, n)
		}
	}
	for _, n := range order {
		try, cancel := context.WithTimeout(ctx, knockEach)
		a, err := knockAt(try, private, i, i.Endpoints[n], code)
		cancel()
		if err == nil {
			return a, n, nil
		}
		if ctx.Err() != nil || !errors.Is(err, errSilent) {
			return a, n, err
		}
	}
	return invite.Answer{}, 0, errSilent
}

func knockAt(ctx context.Context, private []byte, i invite.Invite, at netip.AddrPort, code string) (invite.Answer, error) {
	server, err := base64.StdEncoding.DecodeString(i.GatewayKey)
	if err != nil {
		return invite.Answer{}, err
	}
	w := newWire()
	// The library writes keys and addresses only at levels that are off here.
	d := device.NewDevice(w, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer d.Close()
	var s strings.Builder
	s.WriteString("private_key=" + hex.EncodeToString(private) + "\npublic_key=" + hex.EncodeToString(server))
	s.WriteString("\nendpoint=" + at.String() + "\nallowed_ip=" + netip.PrefixFrom(i.Confirm.Addr(), i.Confirm.Addr().BitLen()).String() + "\n")
	if d.IpcSet(s.String()) != nil || d.Up() != nil {
		return invite.Answer{}, errors.New("the tunnel could not start") // the library may name values
	}
	q, body, err := question(code)
	if err != nil {
		return invite.Answer{}, err
	}
	var port [2]byte
	if _, err := rand.Read(port[:]); err != nil {
		return invite.Answer{}, err
	}
	from := netip.AddrPortFrom(i.Addresses[0], 49152+binary.BigEndian.Uint16(port[:])%16384)
	packet := datagram(from, i.Confirm, body)
	again := time.NewTicker(knockAgain)
	defer again.Stop()
	for {
		select {
		case w.out <- packet:
		default:
		}
	wait:
		for {
			select {
			case p := <-w.in:
				if b, ok := payload(p, i.Confirm, from); ok {
					if a, ok := answerTo(q, i, b); ok {
						return a, nil
					}
				}
			case <-again.C:
				break wait
			case <-ctx.Done():
				return invite.Answer{}, errSilent
			}
		}
	}
}

// datagram writes one IPv4 packet with UDP inside.
func datagram(from, to netip.AddrPort, body []byte) []byte {
	const ip, udp = 20, 8
	b := make([]byte, ip+udp+len(body))
	b[0], b[8], b[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)))
	b[6] = 0x40 // never in pieces
	src, dst := from.Addr().As4(), to.Addr().As4()
	copy(b[12:], src[:])
	copy(b[16:], dst[:])
	binary.BigEndian.PutUint16(b[10:], ^sum(b[:ip], 0))
	u := b[ip:]
	binary.BigEndian.PutUint16(u, from.Port())
	binary.BigEndian.PutUint16(u[2:], to.Port())
	binary.BigEndian.PutUint16(u[4:], uint16(len(u)))
	copy(u[udp:], body)
	c := ^sum(u, uint32(sum(b[12:20], 17+uint32(len(u)))))
	if c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(u[6:], c)
	return b
}

func sum(b []byte, start uint32) uint16 {
	s := start
	for len(b) > 1 {
		s += uint32(b[0])<<8 | uint32(b[1])
		b = b[2:]
	}
	if len(b) == 1 {
		s += uint32(b[0]) << 8
	}
	for s > 0xffff {
		s = s>>16 + s&0xffff
	}
	return uint16(s)
}

// payload reads an answer from exactly the expected sender. WireGuard already
// proved that the packet comes from the gateway.
func payload(p []byte, from, to netip.AddrPort) ([]byte, bool) {
	if len(p) < 28 || p[0] != 0x45 || p[9] != 17 || binary.BigEndian.Uint16(p[6:])&0x3fff != 0 {
		return nil, false
	}
	size := int(binary.BigEndian.Uint16(p[2:]))
	src, _ := netip.AddrFromSlice(p[12:16])
	dst, _ := netip.AddrFromSlice(p[16:20])
	u := p[20:]
	if size > len(p) || size < 28 || src != from.Addr() || dst != to.Addr() || binary.BigEndian.Uint16(u) != from.Port() || binary.BigEndian.Uint16(u[2:]) != to.Port() {
		return nil, false
	}
	n := int(binary.BigEndian.Uint16(u[4:]))
	if n < 8 || n > size-20 {
		return nil, false
	}
	return u[8:n], true
}

// through asks over the tunnel the system has open already. A second tunnel
// with the same key would take the session away from it.
func through(ctx context.Context, i invite.Invite) (invite.Answer, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "udp", i.Confirm.String())
	if err != nil {
		return invite.Answer{}, errSilent
	}
	defer c.Close()
	q, body, err := question("")
	if err != nil {
		return invite.Answer{}, err
	}
	b := make([]byte, invite.MaxInside+1)
	for ctx.Err() == nil {
		if err := onepacket.Send(c, body); err != nil {
			return invite.Answer{}, errSilent
		}
		_ = c.SetReadDeadline(time.Now().Add(knockAgain))
		for {
			n, err := c.Read(b)
			if err != nil {
				break
			}
			if a, ok := answerTo(q, i, b[:n]); ok {
				return a, nil
			}
		}
	}
	return invite.Answer{}, errSilent
}

// exitMode tells whether a route leaves through a second server.
func exitMode(m string) bool { return m == string(netstate.ModeExit) }
