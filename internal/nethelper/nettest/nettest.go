// Package nettest runs the real helper engine on a computer that is not a
// gateway, with a kernel made of maps. Tests and the local preview of the
// admin panel use it. No shipped program imports it, and a test checks that.
package nettest

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Kernel remembers what the engine asked for.
type Kernel struct {
	mu     sync.Mutex
	view   netstate.View
	closed []int
	peers  map[string]netstate.Peer
	seen   map[string]nethelper.PeerStatus
	flows  map[netip.Addr]bool
	fail   map[string]error
	health func(netstate.Profile) nethelper.Health
	outer  func() (nethelper.ExitIP, error)
	begun  time.Time
	events chan string
	key    *ecdh.PrivateKey
}

// NewKernel is empty.
func NewKernel() *Kernel {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Kernel{key: key, peers: map[string]netstate.Peer{}, seen: map[string]nethelper.PeerStatus{}, flows: map[netip.Addr]bool{}, fail: map[string]error{}, begun: time.Now(), events: make(chan string, 4)}
}

// ErrBroken is a failure a test asked for.
var ErrBroken = errors.New("the simulated kernel refused")

// Fail makes a step fail until it is called with false.
func (k *Kernel) Fail(step string, on bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.fail, step)
	if on {
		k.fail[step] = ErrBroken
	}
}

// Health replaces the result of the probes.
func (k *Kernel) Health(f func(netstate.Profile) nethelper.Health) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.health = f
}

// Outside replaces the answer of the service that sees the exit.
func (k *Kernel) Outside(f func() (nethelper.ExitIP, error)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.outer = f
}

// Traffic pretends that a device was just active.
func (k *Kernel) Traffic(id string, rx, tx uint64) {
	k.mu.Lock()
	defer k.mu.Unlock()
	s := k.seen[id]
	k.seen[id] = nethelper.PeerStatus{ID: id, InKernel: true, LastHandshake: time.Now(), Rx: s.Rx + rx, Tx: s.Tx + tx}
}

// Has tells whether the tunnel accepts a device.
func (k *Kernel) Has(id string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := k.peers[id]
	return ok
}

// Path is how a device's packets leave: a mode, "closed" or "none".
func (k *Kernel) Path(id string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	p, ok := k.peers[id]
	if !ok {
		return "none"
	}
	if _, on := k.view.PeerMark(p); !on {
		return "none"
	}
	pr := k.view.Policy.ProfileOf(p)
	if slices.Contains(k.closed, pr.Slot) {
		return "closed"
	}
	return string(pr.Mode)
}

func (k *Kernel) do(step string, f func()) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.fail[step]; err != nil {
		return err
	}
	if f != nil {
		f()
	}
	return nil
}

func (k *Kernel) Check(context.Context, netstate.View) error { return k.do("check", nil) }
func (k *Kernel) Base(context.Context, netstate.View) error  { return k.do("base", nil) }
func (k *Kernel) Rules(_ context.Context, v netstate.View) error {
	return k.do("rules", func() { k.view, k.closed = v, v.Closed })
}
func (k *Kernel) SetClosed(_ context.Context, s []int) error {
	return k.do("gate", func() { k.closed = s })
}
func (k *Kernel) Paths(context.Context, netstate.View) error      { return k.do("paths", nil) }
func (k *Kernel) Resolvers(context.Context, netstate.View) error  { return k.do("resolvers", nil) }
func (k *Kernel) Exceptions(context.Context, netstate.View) error { return k.do("exceptions", nil) }
func (k *Kernel) Tidy(context.Context, netstate.View) error       { return k.do("tidy", nil) }
func (k *Kernel) SyncPeers(_ context.Context, v netstate.View) error {
	return k.do("sync", func() {
		k.peers = map[string]netstate.Peer{}
		for _, p := range v.Peers {
			k.peers[p.ID] = p
		}
	})
}
func (k *Kernel) PutPeer(_ context.Context, v netstate.View, p netstate.Peer) error {
	return k.do("put", func() { k.peers[p.ID] = p; k.view.Peers, k.view.Held = v.Peers, v.Held })
}
func (k *Kernel) DropPeer(_ context.Context, p netstate.Peer) error {
	return k.do("drop", func() { delete(k.peers, p.ID); delete(k.seen, p.ID) })
}
func (k *Kernel) ForgetFlows(context.Context, []netip.Addr) error { return k.do("flows", nil) }

// Good is a profile without any problem.
func Good(p netstate.Profile) nethelper.Health {
	ok := nethelper.Finding{Status: "pass", At: time.Now().UTC()}
	h := nethelper.Health{Resolver: ok, Filters: ok, Upstream: ok, Tunnel: ok, Route: ok, IPv4: ok, IPv6: ok}
	if p.Mode != netstate.ModeExit {
		h.Tunnel = nethelper.Finding{Status: "unsupported"}
	}
	return h
}

func (k *Kernel) Probe(_ context.Context, _ netstate.View, p netstate.Profile) nethelper.Health {
	k.mu.Lock()
	f := k.health
	k.mu.Unlock()
	if f != nil {
		return f(p)
	}
	return Good(p)
}
func (k *Kernel) ExitAddress(context.Context, netstate.View, netstate.Exit, string) (nethelper.ExitIP, error) {
	k.mu.Lock()
	f := k.outer
	k.mu.Unlock()
	if f == nil {
		return nethelper.ExitIP{}, ErrBroken
	}
	return f()
}
func (k *Kernel) Observe(_ context.Context, v netstate.View, st *nethelper.Status) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	st.TunnelUp = true
	st.Peers = []nethelper.PeerStatus{}
	for _, p := range v.Peers {
		s := k.seen[p.ID]
		_, s.InKernel = k.peers[p.ID]
		s.ID = p.ID
		st.Peers = append(st.Peers, s)
	}
	if st.Drops != nil {
		for _, c := range netstate.Counters {
			st.Drops[c] = 0
		}
		var none uint64
		for _, p := range v.Policy.InUse() {
			st.Resolvers = append(st.Resolvers, nethelper.ResolverStats{ProfileID: p.ID, Queries: &none, Blocked: &none})
		}
	}
	return nil
}

// Key makes a valid public key from a small number.
func Key(n byte) string {
	raw := make([]byte, 32)
	raw[0], raw[31] = n, 9
	return base64.StdEncoding.EncodeToString(raw)
}

// Private is the key of the simulated tunnel, for a test that opens a real one.
func (k *Kernel) Private() []byte { return k.key.Bytes() }

func (k *Kernel) TunnelKey() (string, error) {
	return base64.StdEncoding.EncodeToString(k.key.PublicKey().Bytes()), nil
}
func (k *Kernel) NewExitKey(string) (string, error)                   { return Key(201), nil }
func (k *Kernel) StoreExitKey(string, []byte, []byte) (string, error) { return Key(202), nil }
func (k *Kernel) DropExitKey(string) error                            { return nil }
func (k *Kernel) WriteFilter(context.Context, string, []string) error { return k.do("filter", nil) }
func (k *Kernel) Machine() (nethelper.Machine, error)                 { return nethelper.Machine{}, nil }
func (k *Kernel) Changes(context.Context) (<-chan string, error)      { return k.events, nil }
func (k *Kernel) Intact(context.Context, netstate.View) (bool, error) { return true, nil }
func (k *Kernel) Missing(netstate.View) string                        { return "" }
func (k *Kernel) Remove(context.Context) error                        { return k.do("remove", nil) }

// Host is a gateway for tests.
func Host() netstate.Host {
	return netstate.Host{
		SchemaVersion: 1, Role: netstate.RoleGateway, Name: "home", WANIface: "wan0", LANIface: "lan0", ListenPort: 51820,
		Tunnel4: netip.MustParsePrefix("10.83.100.0/24"), Tunnel6: netip.MustParsePrefix("fd83:100::/64"),
		Endpoints: []netip.Addr{netip.MustParseAddr("10.83.10.2")}, Dedicated: true, Management: []netstate.Port{{Protocol: "tcp", Port: 22}},
		Upstream: netstate.Upstream{ProviderID: "quad9-secured", Servers: []netip.AddrPort{netip.MustParseAddrPort("9.9.9.9:853")}, TLSName: "dns.quad9.net"},
	}
}

// Exit is a second tunnel for tests.
func Exit(id string) netstate.Exit {
	return netstate.Exit{ID: id, Label: "Server", OwnServer: true, PublicKey: Key(1), OwnKey: Key(202), Endpoint: netip.MustParseAddrPort("203.0.113.9:51820"),
		Address4: netip.MustParseAddr("10.84.0.40"), Expected4: netip.MustParseAddr("203.0.113.9")}
}

// Lists are filters that count as real.
func Lists() ([]nethelper.FilterArgs, error) {
	var out []nethelper.FilterArgs
	for _, c := range netstate.Categories {
		out = append(out, nethelper.FilterArgs{Category: c, Source: "test", License: "CC0-1.0", Version: "1", Domains: []string{c + ".example.com"}})
	}
	return out, nil
}

// Helper is a running engine behind a real socket.
type Helper struct {
	*nethelper.Client
	Kernel *Kernel
	Engine *nethelper.Engine
	Root   *nethelper.Client // may use the actions of the console
	stop   []func()
}

// Serve answers at one more path, for one user.
func (h *Helper) Serve(path string, uid int) (*nethelper.Client, error) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&nethelper.Server{Engine: h.Engine, DaemonUID: 901, Caller: func(net.Conn) (int, error) { return uid, nil }}).Serve(ctx, ln)
	}()
	c := nethelper.NewClient(path)
	h.stop = append(h.stop, func() { c.Close(); cancel(); <-done })
	return c, nil
}

// Stop ends it, like a stopped service.
func (h *Helper) Stop() {
	for i := len(h.stop) - 1; i >= 0; i-- {
		h.stop[i]()
	}
	h.stop = nil
}

// Start runs the engine on the files of dir.
func Start(dir string, k *Kernel) (*Helper, error) {
	e, err := nethelper.New(nethelper.Options{Host: Host(), Dir: dir, System: k, DaemonUID: 901, ResolverUID: 902, Seed: Lists})
	if err != nil {
		return nil, err
	}
	if err := e.Start(context.Background()); err != nil {
		return nil, err
	}
	h := &Helper{Kernel: k, Engine: e, stop: []func(){e.Stop}}
	run, err := os.MkdirTemp("", "nh") // a socket path has to be short
	if err != nil {
		return nil, err
	}
	h.stop = append(h.stop, func() { os.RemoveAll(run) })
	if h.Client, err = h.Serve(filepath.Join(run, "d"), 901); err == nil {
		h.Root, err = h.Serve(filepath.Join(run, "r"), 0)
	}
	if err != nil {
		h.Stop()
		return nil, err
	}
	return h, nil
}

// StartFor runs it for one test.
//
// It skips the test on Windows. The helper runs only on Linux: it answers on a
// Unix socket that knows who asks, and it needs folders that can be synced.
func StartFor(t testing.TB) *Helper {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the gateway and its helper run only on Linux")
	}
	h, err := Start(t.TempDir(), NewKernel())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Stop)
	return h
}
