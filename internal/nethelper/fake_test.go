package nethelper

import (
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// machine is a kernel made of maps. It records the order of steps and what a
// device could reach after each one.
type machine struct {
	mu      sync.Mutex
	steps   []string
	rules   netstate.View
	loaded  bool
	closed  []int
	peers   map[string]netstate.Peer
	flows   map[netip.Addr]bool
	failAt  map[string]error
	health  func(p netstate.Profile) Health
	onStep  func(name string)
	broken  bool   // somebody else changed the rules
	gone    string // a part somebody removed
	reset   bool   // somebody else changed the settings
	exits   map[string]string
	outside func() (ExitIP, error)
	changes chan string
}

func newMachine() *machine {
	return &machine{peers: map[string]netstate.Peer{}, flows: map[netip.Addr]bool{}, failAt: map[string]error{}, exits: map[string]string{}, changes: make(chan string, 4)}
}

func (m *machine) step(name string) error {
	m.mu.Lock()
	m.steps = append(m.steps, name)
	err, hook := m.failAt[name], m.onStep
	m.mu.Unlock()
	if hook != nil {
		hook(name)
	}
	return err
}

// path tells how a device's packets leave right now, from the rules alone.
func (m *machine) path(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.peers[id]
	if !m.loaded || !ok {
		return "none"
	}
	v := m.rules
	i := slices.IndexFunc(v.Peers, func(x netstate.Peer) bool { return x.ID == id })
	if i < 0 {
		return "none"
	}
	if _, on := v.PeerMark(v.Peers[i]); !on || p.State != netstate.PeerActive {
		return "none"
	}
	pr := v.Policy.ProfileOf(v.Peers[i])
	if slices.Contains(m.closed, pr.Slot) {
		return "closed"
	}
	return string(pr.Mode)
}

func (m *machine) Check(context.Context, netstate.View) error { return m.step("check") }
func (m *machine) Base(context.Context, netstate.View) error {
	err := m.step("base")
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reset = m.reset && err != nil
	return err
}
func (m *machine) Rules(_ context.Context, v netstate.View) error {
	if err := m.step("rules"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules, m.loaded, m.closed, m.broken = v, true, append(slices.Clone(v.Closed), v.Paused...), false
	return nil
}
func (m *machine) SetClosed(_ context.Context, s []int) error {
	if err := m.step("gate"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = s
	return nil
}
func (m *machine) Paths(context.Context, netstate.View) error      { return m.step("paths") }
func (m *machine) Resolvers(context.Context, netstate.View) error  { return m.step("resolvers") }
func (m *machine) Exceptions(context.Context, netstate.View) error { return m.step("exceptions") }
func (m *machine) Tidy(context.Context, netstate.View) error       { return m.step("tidy") }
func (m *machine) SyncPeers(_ context.Context, v netstate.View) error {
	if err := m.step("sync"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.peers = map[string]netstate.Peer{}
	for _, p := range v.Peers {
		m.peers[p.ID] = p
	}
	return nil
}
func (m *machine) PutPeer(_ context.Context, v netstate.View, p netstate.Peer) error {
	if err := m.step("put"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.peers[p.ID] = p
	m.rules.Peers, m.rules.Held = v.Peers, v.Held
	return nil
}
func (m *machine) DropPeer(_ context.Context, p netstate.Peer) error {
	if err := m.step("drop"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.peers, p.ID)
	delete(m.flows, p.Address4)
	return nil
}
func (m *machine) ForgetFlows(_ context.Context, a []netip.Addr) error {
	if err := m.step("flows"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range a {
		delete(m.flows, x)
	}
	return nil
}
func (m *machine) Probe(_ context.Context, _ netstate.View, p netstate.Profile) Health {
	_ = m.step("probe")
	m.mu.Lock()
	f := m.health
	m.mu.Unlock()
	if f != nil {
		return f(p)
	}
	return good()
}
func good() Health {
	ok := Finding{Status: "pass"}
	return Health{Resolver: ok, Filters: ok, Upstream: ok, Tunnel: ok, Route: ok, IPv4: ok, IPv6: ok}
}
func (m *machine) ExitAddress(context.Context, netstate.View, netstate.Exit, string) (ExitIP, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.outside == nil {
		return ExitIP{}, errBoom
	}
	return m.outside()
}
func (m *machine) Observe(_ context.Context, _ netstate.View, st *Status) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.peers {
		st.Peers = append(st.Peers, PeerStatus{ID: id, InKernel: true})
	}
	return nil
}
func (m *machine) TunnelKey() (string, error)           { return key(200), nil }
func (m *machine) NewExitKey(id string) (string, error) { m.exits[id] = key(201); return key(201), nil }
func (m *machine) StoreExitKey(id string, _, _ []byte) (string, error) {
	m.exits[id] = key(202)
	return key(202), nil
}
func (m *machine) DropExitKey(id string) error                         { delete(m.exits, id); return nil }
func (m *machine) WriteFilter(context.Context, string, []string) error { return m.step("filter") }
func (m *machine) Machine() (Machine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Machine{SettingsLost: m.reset}, nil
}
func (m *machine) Changes(context.Context) (<-chan string, error) { return m.changes, nil }
func (m *machine) Intact(context.Context, netstate.View) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.broken, nil
}
func (m *machine) Missing(netstate.View) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gone
}

func (m *machine) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.steps)
}
func (m *machine) forget() { m.mu.Lock(); m.steps = nil; m.mu.Unlock() }

// clock moves only when a test says so. Short pauses inside a step pass at
// once, because nobody else could move it meanwhile.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	mono   time.Duration
	timers map[int]*timer
	next   int
}
type timer struct {
	at time.Duration
	f  func()
}

func newClock() *clock {
	return &clock{now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC), timers: map[int]*timer{}}
}
func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Mono() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.mono }
func (c *clock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d < time.Second {
		c.mono += d
		go f()
		return func() bool { return false }
	}
	c.next++
	id := c.next
	c.timers[id] = &timer{c.mono + d, f}
	return func() bool { c.mu.Lock(); defer c.mu.Unlock(); _, ok := c.timers[id]; delete(c.timers, id); return ok }
}

// advance moves time and runs what became due, on this goroutine.
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.mono += d
	c.now = c.now.Add(d)
	var due []*timer
	for id, t := range c.timers {
		if t.at <= c.mono {
			due = append(due, t)
			delete(c.timers, id)
		}
	}
	c.mu.Unlock()
	slices.SortFunc(due, func(a, b *timer) int { return int(a.at - b.at) })
	for _, t := range due {
		t.f()
	}
}

func key(n byte) string {
	raw := make([]byte, 32)
	raw[0], raw[31] = n, 9
	return base64.StdEncoding.EncodeToString(raw)
}

func host() netstate.Host {
	return netstate.Host{
		SchemaVersion: 1, Role: netstate.RoleGateway, Name: "home", WANIface: "wan0", LANIface: "lan0", ListenPort: 51820,
		Tunnel4: netip.MustParsePrefix("10.83.100.0/24"), Tunnel6: netip.MustParsePrefix("fd83:100::/64"),
		Endpoints: []netip.Addr{netip.MustParseAddr("10.83.10.2")}, Dedicated: true,
		Upstream: netstate.Upstream{ProviderID: "quad9", Servers: []netip.AddrPort{netip.MustParseAddrPort("9.9.9.9:853")}, TLSName: "dns.quad9.net"},
	}
}

func exit() netstate.Exit {
	return netstate.Exit{ID: "ex-1", Label: "Server", PublicKey: key(1), Endpoint: netip.MustParseAddrPort("203.0.113.9:51820"), Address4: netip.MustParseAddr("10.84.0.40")}
}

func device(i int, group string) netstate.Peer {
	a, b, _ := host().Device(i)
	return netstate.Peer{ID: "d" + string(rune('1'+i)), PublicKey: key(byte(10 + i)), Address4: a.Addr(), Address6: b.Addr(), GroupID: group, State: netstate.PeerActive}
}

type rig struct {
	*Engine
	m     *machine
	c     *clock
	dir   string
	t     *testing.T
	stops []func()
}

func seed() ([]FilterArgs, error) {
	return []FilterArgs{
		{Category: "ads", Source: "test", Domains: []string{"ads.example.com"}},
		{Category: "malware", Source: "sample", Domains: []string{"bad.invalid"}},
	}, nil
}

// boot starts an engine on the files of dir, like the machine coming up.
func boot(t *testing.T, dir string, m *machine, c *clock) *rig {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the helper runs only on Linux, and its files need folders that can be synced")
	}
	e, err := New(Options{Host: host(), Dir: dir, System: m, Clock: c, DaemonUID: 901, ResolverUID: 902, Seed: seed})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Stop)
	return &rig{Engine: e, m: m, c: c, dir: dir, t: t}
}

// quiet ends the background. From then on only the test works on the machine,
// so everything happens when it asks for it.
func (r *rig) quiet() {
	r.Stop()
	r.life = context.Background()
}

func fresh(t *testing.T) *rig {
	t.Helper()
	r := boot(t, t.TempDir(), newMachine(), newClock())
	r.must(r.PutPeer(context.Background(), PeerArgs{Peer: device(0, "home")}))
	x := exit()
	x.OwnKey = key(202)
	if _, err := r.SaveExit(ExitSaveArgs{Exit: x, PrivateKey: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err, cause(err))
	}
}

// awayPolicy sends the home group through the exit.
func (r *rig) awayPolicy() netstate.Policy {
	p := r.view().Policy.Clone()
	p.Revision += 10
	p.Profiles = append(p.Profiles, netstate.Profile{ID: "away", Slot: 2, Mode: netstate.ModeExit, ExitID: "ex-1", Filters: []string{"ads"}})
	p.Groups[0].ProfileID = "away"
	return p
}

func (r *rig) apply(id string, p netstate.Policy) ApplyResult {
	r.t.Helper()
	res, err := r.Apply(context.Background(), ApplyArgs{ChangeID: id, Policy: p, ConfirmWithin: time.Minute})
	r.must(err)
	return res
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || Code(err) != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

var errBoom = errors.New("boom")

func order(steps []string, names ...string) bool {
	i := 0
	for _, s := range steps {
		if i < len(names) && s == names[i] {
			i++
		}
	}
	return i == len(names)
}

func joined(s []string) string { return strings.Join(s, " ") }
