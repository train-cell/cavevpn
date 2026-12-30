package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/train-cell/cavevpn/internal/advice"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/pathsize"
	"github.com/train-cell/cavevpn/internal/speed"
	"github.com/train-cell/cavevpn/internal/verify"
)

// Network fills in what the engine asks of the network.
func Network(o *engine.Options) {
	o.Download = (&filters.Downloader{}).Download
	o.Address = verify.Client{}.Address
	o.Lookup = lookup
	o.Probe = Probe
	o.Handshake = Handshake
	o.Complete = advice.Complete
	o.Speed = speed.Client{}.Run
	o.PathSize = pathsize.Measure
}

func lookup(ctx context.Context, host string, names []netip.Addr) ([]netip.Addr, error) {
	if len(names) == 0 {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	servers := make([]netip.AddrPort, len(names))
	for i, n := range names {
		servers[i] = netip.AddrPortFrom(n, 53)
	}
	return lookupAt(ctx, host, servers)
}

func lookupAt(ctx context.Context, host string, servers []netip.AddrPort) ([]netip.Addr, error) {
	six := make(chan []netip.Addr, 1)
	go func() {
		defer crash.Report()
		defer close(six)
		six <- dns.Addresses(ctx, servers, host, dnsmessage.TypeAAAA)
	}()
	found := append(dns.Addresses(ctx, servers, host, dnsmessage.TypeA), <-six...)
	if len(found) == 0 {
		return nil, errors.New("no address")
	}
	return found, nil
}

// Probe asks a name server for a name nobody has asked for before, so the answer
// cannot come from its memory. The domain is reserved for examples.
func Probe(ctx context.Context, server netip.Addr) error {
	return probe(ctx, netip.AddrPortFrom(server, 53))
}

func probe(ctx context.Context, at netip.AddrPort) error {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	r, err := dns.Exchange(ctx, "udp", at, "cavevpn-"+hex.EncodeToString(b)+".example.com", dnsmessage.TypeA)
	if err != nil {
		return err
	}
	if r.RCode != dnsmessage.RCodeSuccess && r.RCode != dnsmessage.RCodeNameError {
		return errors.New("the name server cannot look up names")
	}
	return nil
}

// Handshake times one WireGuard handshake. It creates no tunnel and no route.
func Handshake(ctx context.Context, s exits.Spec, at netip.AddrPort) (time.Duration, error) {
	w := &stopwatch{Bind: conn.NewDefaultBind(), done: make(chan time.Duration, 1)}
	nowhere := &noTunnel{closed: make(chan struct{}), events: make(chan tun.Event)}
	// The library writes keys and addresses only at levels that are off here.
	dev := device.NewDevice(nowhere, w, device.NewLogger(device.LogLevelSilent, ""))
	defer dev.Close()
	var b bytes.Buffer
	set := func(k, v string) { b.WriteString(k + "=" + v + "\n") }
	set("private_key", hex.EncodeToString(s.PrivateKey[:]))
	set("public_key", hex.EncodeToString(s.PublicKey[:]))
	if s.PresharedKey != nil {
		set("preshared_key", hex.EncodeToString(s.PresharedKey[:]))
	}
	set("endpoint", at.String())
	if dev.IpcSet(b.String()) != nil || dev.Up() != nil {
		return 0, errors.New("the handshake cannot start") // the library may name values
	}
	p := dev.LookupPeer(device.NoisePublicKey(s.PublicKey))
	if p == nil {
		return 0, errors.New("the handshake cannot start")
	}
	if err := p.SendHandshakeInitiation(false); err != nil {
		return 0, errors.New("the exit cannot be reached")
	}
	select {
	case d := <-w.done:
		return d, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// First byte of a WireGuard message.
const (
	initiation = 1
	response   = 2
	transport  = 4
)

// stopwatch measures from the question to its answer. The library sends data
// only after it has accepted the answer, so a forged one ends no measurement.
type stopwatch struct {
	conn.Bind
	mu       sync.Mutex
	sent     time.Time
	answered time.Duration
	done     chan time.Duration
}

func (w *stopwatch) Send(bufs [][]byte, ep conn.Endpoint) error {
	w.mu.Lock()
	if len(bufs) > 0 && len(bufs[0]) > 0 {
		switch bufs[0][0] {
		case initiation:
			w.sent = time.Now()
		case transport:
			if w.answered > 0 {
				select {
				case w.done <- w.answered:
				default:
				}
			}
		}
	}
	w.mu.Unlock()
	return w.Bind.Send(bufs, ep)
}

func (w *stopwatch) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	fs, port, err := w.Bind.Open(port)
	for i, f := range fs {
		fs[i] = func(packets [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
			n, err := f(packets, sizes, eps)
			for j := range n {
				if sizes[j] == device.MessageResponseSize && packets[j][0] == response {
					w.mu.Lock()
					w.answered = time.Since(w.sent)
					w.mu.Unlock()
				}
			}
			return n, err
		}
	}
	return fs, port, err
}

// noTunnel stands where the library expects a network card.
type noTunnel struct {
	once   sync.Once
	closed chan struct{}
	events chan tun.Event
}

func (n *noTunnel) File() *os.File { return nil }
func (n *noTunnel) Read([][]byte, []int, int) (int, error) {
	<-n.closed
	return 0, os.ErrClosed
}
func (n *noTunnel) Write(b [][]byte, _ int) (int, error) { return len(b), nil }
func (n *noTunnel) MTU() (int, error)                    { return 1420, nil }
func (n *noTunnel) Name() (string, error)                { return "none", nil }
func (n *noTunnel) Events() <-chan tun.Event             { return n.events }
func (n *noTunnel) BatchSize() int                       { return 1 }
func (n *noTunnel) Close() error {
	n.once.Do(func() { close(n.closed); close(n.events) })
	return nil
}
