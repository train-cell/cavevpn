package windows

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

// pc is a pretend computer. It keeps the state that Windows would keep, so the
// tests look at the result and at the order of the steps.
type pc struct {
	hidden  atomic.Bool  // the router has not told its hardware address
	lookups atomic.Int64 // how often it was looked up

	silent    map[netip.Addr]bool // DNS servers that never answer
	run, boot []filter
	serial    int
	foreign   int
	servers   []netip.Addr
	link      *fakeWire
	otherLink bool // another running copy has our link
	orphan    bool // a crashed process left our link behind
	going     int  // so often our link is still there after its process has ended
	lacks     []string
	leaky     bool          // the filters are listed but do not decide
	hole      string        // the filters miss this protocol
	stranger  bool          // another firewall drops what we do not
	first     bool          // and it decides before ours
	mute      bool          // Windows notes nothing
	late      time.Duration // how long a note takes
	noV6      bool
	noted     struct {
		sync.Mutex
		list []drop
	}
	detour  []netip.Prefix
	changes chan change
	level   atomic.Int32 // of the connectivity
	log     []string
	failOn  string
	diesAt  string // where in setFilters the service ends
}

// died ends the service in the middle of a step.
type died struct{}

func (m *pc) step(s string) error {
	m.log = append(m.log, s)
	if s == m.failOn {
		return errors.New("refused")
	}
	return nil
}

func (m *pc) admin() bool       { return true }
func (m *pc) missing() []string { return m.lacks }
func (m *pc) filters() (filterState, error) {
	st := filterState{boot: len(m.boot), foreign: m.foreign}
	for i := range m.run {
		st.ids = append(st.ids, fmt.Sprint(m.serial, "-", i))
	}
	return st, nil
}
func (m *pc) setFilters(run, boot []filter, announce func([]string)) error {
	next := pc{run: run, serial: m.serial + 1}
	st, _ := next.filters()
	announce(st.ids)
	if m.diesAt == "announced" {
		panic(died{})
	}
	if err := m.step("guard"); err != nil {
		return err
	}
	m.run, m.boot = run, boot
	m.serial++
	if m.diesAt == "set" {
		panic(died{})
	}
	return nil
}
func (m *pc) clearBoot() error { m.boot = nil; return m.step("clear boot") }
func (m *pc) clearFilters() error {
	m.run, m.boot = nil, nil
	if err := m.step("clear guard"); err != nil {
		return err
	}
	if m.foreign > 0 {
		return errForeignFilters
	}
	return nil
}
func (m *pc) openTunnel() (wire, error) {
	if m.otherLink {
		return nil, errForeignLink
	}
	if err := m.step("open"); err != nil {
		return nil, err
	}
	m.orphan = false
	m.link = &fakeWire{m: m}
	return m.link, nil
}
func (m *pc) linkExists() bool {
	m.going--
	return m.link != nil || m.otherLink || m.orphan || m.going >= 0
}
func (m *pc) dns() ([]netip.Addr, bool)   { return m.servers, m.servers != nil }
func (m *pc) setDNS(s []netip.Addr) error { m.servers = s; return m.step("dns") }
func (m *pc) clearDNS() error             { m.servers = nil; return m.step("clear dns") }
func (m *pc) uplink(v6 bool) (uplink, error) {
	if v6 && m.noV6 {
		return uplink{}, errors.New("no way to the Internet")
	}
	return uplink{index: 5, mtu: 1500, gateway: addr("192.168.1.1")}, nil
}
func (m *pc) nets() []policy.LocalNet { return nil }
func (m *pc) routesTo(_ uint64, to netip.Addr) bool {
	return m.link != nil && !slices.ContainsFunc(m.detour, func(d netip.Prefix) bool { return d.Contains(to) })
}
func (m *pc) bypass(uint64) []netip.Prefix { return m.detour }
func (m *pc) ask(ctx context.Context, s netip.Addr) bool {
	if m.silent[s] {
		<-ctx.Done()
		return false
	}
	return true
}
func (m *pc) network(uplink) (string, string, string, *bool) {
	m.lookups.Add(1)
	if m.hidden.Load() {
		return "wifi", "Home", "", nil
	}
	return "wifi", "Home", "02:00:00:00:00:01", nil
}
func (m *pc) portal(uplink) *bool                          { return signInPage(m.level.Load()) }
func (m *pc) battery() *bool                               { return nil }
func (m *pc) watch(context.Context) (<-chan change, error) { return m.changes, nil }
func (m *pc) probe(ctx context.Context, _ uint32, v6 bool) error {
	to := "192.0.2.1"
	if v6 {
		to = "2001:db8::1"
	}
	return stops(ctx, m, netip.AddrPortFrom(addr(to), 40000))
}

// The filtering platform as the first run on a real Windows showed it: a
// datagram is always "sent", a connection is refused at once, and what was
// thrown away is on a list with the number of the filter.
const ourFilter, theirFilter = 80136, 66

func (m *pc) passes(protocol string, to netip.AddrPort) bool {
	l := connectV4
	if to.Addr().Is6() {
		l = connectV6
	}
	pk := policy.Packet{Link: policy.LinkOutside, From: policy.AccountAgent, Protocol: protocol, Remote: to.Addr(), RemotePort: to.Port(), LocalPort: 40000}
	open := m.leaky || m.hole == protocol || decide(append(slices.Clone(m.run), m.boot...), l, pk)
	if open && !m.stranger {
		return true
	}
	d := drop{at: time.Now().Add(m.late), protocol: protocols[protocol], to: to, filter: ourFilter}
	if open || m.first {
		d.filter = theirFilter
	}
	m.noted.Lock()
	defer m.noted.Unlock()
	m.noted.list = append(m.noted.list, d)
	return false
}
func (m *pc) send(to netip.AddrPort) error { m.passes("udp", to); return nil }
func (m *pc) connect(_ context.Context, to netip.AddrPort) (bool, error) {
	return !m.passes("tcp", to), nil
}
func (m *pc) drops() (out []drop, err error) {
	m.noted.Lock()
	defer m.noted.Unlock()
	for _, d := range m.noted.list {
		if !m.mute && !d.at.After(time.Now()) {
			out = append(out, d)
		}
	}
	return out, nil
}
func (m *pc) ours() (map[uint64]bool, error) { return map[uint64]bool{ourFilter: true}, nil }

type fakeWire struct {
	m        *pc
	endpoint netip.AddrPort
	own      []byte
	peers    [][]byte
	dropped  int
}

func (w *fakeWire) link() uint64 { return tunnelLUID }
func (w *fakeWire) configure(t *platform.Tunnel) error {
	w.endpoint = t.Endpoint
	w.own, w.peers = publicKey(t.PrivateKey), [][]byte{t.PublicKey}
	return w.m.step("peer")
}
func (w *fakeWire) network(*platform.Tunnel, int, []netip.Addr) error { return w.m.step("network") }
func (w *fakeWire) dropStaged() error                                 { w.dropped++; return nil }
func (w *fakeWire) stats() (wireStats, error) {
	return wireStats{own: w.own, peers: w.peers, endpoint: w.endpoint, rx: 7, tx: 9, handshake: time.Now()}, nil
}
func (w *fakeWire) close() error { w.m.link = nil; return w.m.step("close") }

func publicKey(private []byte) []byte {
	k, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		panic(err)
	}
	return k.PublicKey().Bytes()
}

type journal map[string]platform.Resource

func (j journal) Intend(r platform.Resource) error   { j[r.ID] = r; return nil }
func (j journal) Observed(r platform.Resource) error { j[r.ID] = r; return nil }
func (j journal) Released(id string) error           { delete(j, id); return nil }
func (j journal) list() (rs []platform.Resource) {
	for _, r := range j {
		rs = append(rs, r)
	}
	return rs
}

func code(err error) string {
	var ae *agentapi.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return fmt.Sprint(err)
}

func strictPlan() platform.Plan { p := testPlan(); p.Strict = true; return p }

func connect(t *testing.T, a *Adapter, p platform.Plan, j journal) platform.Verification {
	t.Helper()
	ctx := context.Background()
	for _, step := range []func(context.Context, platform.Plan, platform.Recorder) error{a.Prepare, a.Guard, a.Activate} {
		if err := step(ctx, p, j); err != nil {
			t.Fatal(err)
		}
	}
	v, err := a.Verify(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestConnectCrashAndRestore(t *testing.T) {
	m, j, ctx := &pc{}, journal{}, context.Background()
	a := newAdapter(t.TempDir(), m)
	v := connect(t, a, strictPlan(), j)
	for name, f := range map[string]platform.Finding{"tunnel": v.Tunnel, "route": v.Route, "dns": v.DNS, "block": v.Block, "v4": v.EgressV4} {
		if f.Status != "pass" {
			t.Errorf("%s: %+v", name, f)
		}
	}
	if want := []string{"guard", "open", "network", "guard", "peer", "dns"}; !slices.Equal(m.log, want) {
		t.Errorf("steps %v, want %v", m.log, want)
	}
	if len(j) != 4 || len(m.boot) == 0 {
		t.Errorf("journal %v, %d filters for the next start", j, len(m.boot))
	}

	// After a restart only the filters for the next start are left.
	m.link, m.run = nil, nil
	next := newAdapter(a.dir, m)
	if m.probe(ctx, 5, false) == nil {
		t.Fatal("the network is open after a restart")
	}
	if states, _ := next.Inspect(ctx, nil); len(states) != 2 || states[1].Resource.ID != resBoot || states[1].State != owned {
		t.Errorf("found by marks alone: %+v", states)
	}
	if _, err := next.Restore(ctx, j.list(), false, j); err != nil {
		t.Fatal(err)
	}
	if len(m.run)+len(m.boot) != 0 || m.servers != nil || len(j) != 0 {
		t.Errorf("left: %d %d %v %v", len(m.run), len(m.boot), m.servers, j)
	}
	if err := next.RemoveOwned(ctx); err != nil {
		t.Error("running it twice is safe:", err)
	}
}

// The guard counts as working only when Windows names our filters for both kinds
// of packets. Whatever else it says is a hole, or nobody knows.
func TestTheGuardIsBelievedOnlyWithProof(t *testing.T) {
	for name, c := range map[string]struct {
		set          func(m *pc)
		status, code string
		before       time.Duration // the answer has to come within that time
	}{
		"it holds":                                {func(*pc) {}, "pass", "", time.Millisecond},
		"it holds, and Windows takes its time":    {func(m *pc) { m.late = 1500 * time.Millisecond }, "pass", "", 1600 * time.Millisecond},
		"a hole for datagrams":                    {func(m *pc) { m.hole = "udp" }, "fail", reasonGuardIneffect, 2100 * time.Millisecond},
		"a hole for connections":                  {func(m *pc) { m.hole = "tcp" }, "fail", reasonGuardIneffect, time.Millisecond},
		"no guard at all":                         {func(m *pc) { m.leaky = true }, "fail", reasonGuardIneffect, time.Millisecond},
		"another firewall stops what we do not":   {func(m *pc) { m.leaky, m.stranger = true, true }, "unknown", reasonNotConfirmed, time.Millisecond},
		"another firewall stops datagrams for us": {func(m *pc) { m.hole, m.stranger = "udp", true }, "unknown", reasonNotConfirmed, time.Millisecond},
		"another firewall decides before us":      {func(m *pc) { m.stranger, m.first = true, true }, "unknown", reasonNotConfirmed, time.Millisecond},
		"another firewall beside ours":            {func(m *pc) { m.stranger = true }, "pass", "", time.Millisecond},
		"Windows notes nothing":                   {func(m *pc) { m.mute = true }, "unknown", reasonNotConfirmed, 2100 * time.Millisecond},
		"Windows notes it too late":               {func(m *pc) { m.late = 10 * time.Second }, "unknown", reasonNotConfirmed, 2100 * time.Millisecond},
		"notes from an hour ago": {func(m *pc) {
			for _, p := range []uint8{protoTCP, protoUDP} {
				m.noted.list = append(m.noted.list, drop{at: time.Now().Add(-time.Hour), protocol: p, to: netip.MustParseAddrPort("192.0.2.1:40000"), filter: ourFilter})
			}
			m.late = time.Hour
		}, "unknown", reasonNotConfirmed, 2100 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := &pc{noV6: true}
				a := newAdapter(t.TempDir(), m)
				connect(t, a, strictPlan(), journal{})
				m.noted.list = nil
				c.set(m)
				began := time.Now()
				got := a.checkBlock(t.Context(), strictPlan())
				if took := time.Since(began); got.Status != c.status || got.ReasonCode != c.code || took > c.before {
					t.Errorf("%s %s after %v, want %s %s within %v", got.Status, got.ReasonCode, took, c.status, c.code, c.before)
				}
			})
		})
	}
	t.Run("the engine does not wait any longer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m := &pc{noV6: true, hole: "udp"} // the connection is on the list, but it is too early to miss the datagram
			a := newAdapter(t.TempDir(), m)
			connect(t, a, strictPlan(), journal{})
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if got := a.checkBlock(ctx, strictPlan()); got.Status != "unknown" {
				t.Errorf("%+v", got)
			}
		})
	})
	t.Run("both families count", func(t *testing.T) {
		m := &pc{}
		a := newAdapter(t.TempDir(), m)
		if v := connect(t, a, strictPlan(), journal{}); v.Block.Status != "pass" || len(m.noted.list) != 4 {
			t.Errorf("%+v after %d packets", v.Block, len(m.noted.list))
		}
	})
}

// A connection from before the guard is not asked for again in time. Its packets
// have to be stopped one by one, and those that may leave must not be.
func TestOlderConnectionsAreCutOff(t *testing.T) {
	m := &pc{}
	a := newAdapter(t.TempDir(), m)
	connect(t, a, strictPlan(), journal{})
	for what, c := range map[string]struct {
		pk   policy.Packet
		pass bool
	}{
		"an open page":              {policy.Packet{Link: policy.LinkOutside, Protocol: "tcp", Remote: addr("198.51.100.1"), RemotePort: 443, LocalPort: 50035}, false},
		"with a tunnel address":     {policy.Packet{Link: policy.LinkOutside, Protocol: "udp", Remote: addr("203.0.113.7"), RemotePort: 51820, Local: addr("10.9.0.2")}, false},
		"the exit":                  {policy.Packet{Link: policy.LinkOutside, Protocol: "udp", Remote: addr("203.0.113.7"), RemotePort: 51820}, true},
		"inside the tunnel":         {policy.Packet{Link: policy.LinkTunnel, Protocol: "tcp", Remote: addr("198.51.100.1"), RemotePort: 443}, true},
		"on this computer":          {policy.Packet{Link: policy.LinkLoopback, Protocol: "tcp", Remote: addr("127.0.0.1"), RemotePort: 8000}, true},
		"an address for the card":   {policy.Packet{Link: policy.LinkOutside, Protocol: "udp", Remote: addr("192.168.1.1"), RemotePort: 67, LocalPort: 68}, true},
		"a network that is allowed": {policy.Packet{Link: policy.LinkOutside, Protocol: "udp", Remote: addr("192.168.1.9"), RemotePort: 443}, true},
		"a neighbour is asked":      {policy.Packet{Link: policy.LinkOutside, Protocol: "icmpv6", ICMPType: 135, Remote: addr("2001:db8::7")}, true},
	} {
		l := packetV4
		if c.pk.Remote.Is6() {
			l = packetV6
		}
		if got := decide(m.run, l, c.pk); got != c.pass {
			t.Errorf("%s: %v", what, got)
		}
	}
	for _, f := range m.boot {
		if f.layer.packet() {
			t.Errorf("nothing is older than the start of Windows: %+v", f)
		}
	}
}

// A plan without anything takes the guard away. The tunnel has to go first, or
// the exit could reach this computer in between.
func TestNoTunnelWithoutAGuard(t *testing.T) {
	m, j := &pc{}, journal{}
	a := newAdapter(t.TempDir(), m)
	connect(t, a, testPlan(), j)
	m.log = nil
	if err := a.Guard(context.Background(), platform.Plan{}, j); err != nil {
		t.Fatal(err)
	}
	if want := []string{"close", "clear guard"}; !slices.Equal(m.log, want) {
		t.Errorf("steps %v, want %v", m.log, want)
	}
	if _, left := j[resLink]; left {
		t.Error("the journal still names the tunnel")
	}
}

func TestRecoveryIsNotUndoneByARestart(t *testing.T) {
	m, ctx := &pc{}, context.Background()
	a := newAdapter(t.TempDir(), m)
	connect(t, a, strictPlan(), journal{})
	m.log, m.failOn = nil, "clear guard" // interrupted in the middle
	if a.RemoveOwned(ctx) == nil {
		t.Fatal("the failure must be reported")
	}
	if m.log[0] != "clear boot" || len(m.boot) != 0 {
		t.Errorf("the next start would close the network again: %v", m.log)
	}
}

// This exit does not carry IPv6. Only the filters keep it from leaving, so
// without them nobody may call it closed.
func TestFamilyThatOnlyTheGuardHolds(t *testing.T) {
	for _, leaky := range []bool{false, true} {
		a := newAdapter(t.TempDir(), &pc{leaky: leaky})
		p := testPlan()
		p.Tunnel.Addresses = []netip.Prefix{netip.MustParsePrefix("10.9.0.2/32")}
		want := "unsupported"
		if leaky {
			want = "fail"
		}
		if v := connect(t, a, p, journal{}); v.EgressV6.Status != want {
			t.Errorf("leaky %v: IPv6 %+v, block %+v", leaky, v.EgressV6, v.Block)
		}
	}
}

// Another program can bring an earlier exit back on our link. Its handshake may
// be fresh, so only the keys tell. The next attempt sets them again.
func TestSomebodyElseChangesTheTunnel(t *testing.T) {
	earlier := bytes.Repeat([]byte{9}, 32)
	for name, change := range map[string]func(*fakeWire){
		"an earlier exit":           func(w *fakeWire) { w.peers = [][]byte{earlier} },
		"an earlier exit beside it": func(w *fakeWire) { w.peers = append(w.peers, earlier) },
		"the key for another exit":  func(w *fakeWire) { w.own = earlier },
		"no exit":                   func(w *fakeWire) { w.peers = nil },
	} {
		m, j := &pc{}, journal{}
		a := newAdapter(t.TempDir(), m)
		if v := connect(t, a, testPlan(), j); v.Tunnel.Status != "pass" {
			t.Fatalf("%+v", v.Tunnel)
		}
		change(m.link)
		v, _ := a.Verify(context.Background(), testPlan())
		if v.Tunnel.Status != "fail" || v.Tunnel.ReasonCode != "TUNNEL_CHANGED" || v.EgressV4.Status != "fail" {
			t.Errorf("%s: tunnel %+v, IPv4 %+v", name, v.Tunnel, v.EgressV4)
		}
		if v := connect(t, a, testPlan(), j); v.Tunnel.Status != "pass" {
			t.Errorf("%s: a new attempt leaves it: %+v", name, v.Tunnel)
		}
	}
}

func TestVerifyLooksAtTraffic(t *testing.T) {
	m := &pc{leaky: true}
	a := newAdapter(t.TempDir(), m)
	if v := connect(t, a, testPlan(), journal{}); v.Block.ReasonCode != reasonGuardIneffect {
		t.Errorf("filters that decide nothing were believed: %+v", v.Block)
	}
	m.leaky = false
	m.run = m.run[1:]
	if v, _ := a.Verify(context.Background(), testPlan()); v.Block.ReasonCode != reasonGuardChanged {
		t.Errorf("%+v", v.Block)
	}
	if !a.repairGuard(false) {
		t.Error("the guard was not put back")
	}
	if a.repairGuard(false) {
		t.Error("an intact guard was written again")
	}
	m.detour = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/25")}
	if v, _ := a.Verify(context.Background(), testPlan()); v.Route.ReasonCode != reasonBypassRoute || v.Block.Status != "pass" {
		t.Errorf("%+v", v)
	}
	m.detour = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/1"), netip.MustParsePrefix("128.0.0.0/1")}
	if v, _ := a.Verify(context.Background(), testPlan()); v.Route.ReasonCode != reasonRouteMissing {
		t.Errorf("everything goes elsewhere, and it says %+v", v.Route)
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		pc   *pc
		want string
	}{
		"driver missing": {&pc{lacks: []string{"signed-wireguard-driver"}}, "PROFILE_UNSUPPORTED"},
	} {
		a := newAdapter(t.TempDir(), c.pc)
		if err := a.Prepare(ctx, testPlan(), nil); code(err) != c.want || len(c.pc.log) != 0 {
			t.Errorf("%s: %v, steps %v", name, err, c.pc.log)
		}
	}
}

// Without a VPN there is no tunnel, so the driver of WireGuard is not needed.
func TestFiltersWorkWithoutTheDriver(t *testing.T) {
	ctx := context.Background()
	p := testPlan()
	p.Tunnel = nil
	p.DNS.Servers = []netip.Addr{addr("127.0.0.1")}
	for lacks, works := range map[string]bool{missingDriver: true, "name-resolution-not-set-by-group-policy": false} {
		m := &pc{lacks: []string{lacks}}
		a := newAdapter(t.TempDir(), m)
		if err := errors.Join(a.Prepare(ctx, p, nil), a.Activate(ctx, p, nil)); works && err != nil || !works && code(err) != "PROFILE_UNSUPPORTED" {
			t.Errorf("without %s: %v", lacks, err)
		}
		if (m.servers != nil) != works {
			t.Errorf("without %s the system asks %v", lacks, m.servers)
		}
		for _, it := range a.Capabilities(ctx).Items {
			if (it.Name == "local-filters" || it.Name == "dns") && it.Supported != works || it.Name == "wireguard" && it.Supported {
				t.Errorf("without %s: %+v", lacks, it)
			}
		}
	}
}

func TestLinkLeftBehind(t *testing.T) {
	ctx := context.Background()
	defer func(d time.Duration) { linkGoes = d }(linkGoes)
	linkGoes = 0
	m := &pc{orphan: true}
	a := newAdapter(t.TempDir(), m)
	if s, _ := a.Inspect(ctx, nil); len(s) != 1 || s[0].Resource.ID != resLink || s[0].State != owned {
		t.Errorf("%+v", s)
	}
	if err := a.RemoveOwned(ctx); err != nil || m.linkExists() {
		t.Errorf("the link of a crashed process stays: %v", err)
	}
	m.orphan = true
	if v := connect(t, a, testPlan(), journal{}); v.Tunnel.Status != "pass" {
		t.Errorf("no way back after a crash: %+v", v)
	}

	other := &pc{otherLink: true}
	b := newAdapter(t.TempDir(), other)
	if err := b.Guard(ctx, testPlan(), nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Activate(ctx, testPlan(), nil); code(err) != "CONFLICT" {
		t.Errorf("another running copy: %v", err)
	}
	if err := b.RemoveOwned(ctx); code(err) != "RESTORE_CONFLICT" {
		t.Errorf("another running copy: %v", err)
	}
}

// The setup removes the app right after the service has stopped. Windows then
// still takes its link away, and a setup in a folder of downloads may not load
// the driver to do it itself.
func TestLinkThatIsStillGoing(t *testing.T) {
	m := &pc{going: 3, failOn: "open"}
	if err := newAdapter(t.TempDir(), m).RemoveOwned(context.Background()); err != nil {
		t.Errorf("it did not wait for the link: %v", err)
	}
	if slices.Contains(m.log, "open") {
		t.Error("it opened a link that went by itself")
	}
}

func TestForeignFiltersStay(t *testing.T) {
	m := &pc{}
	a := newAdapter(t.TempDir(), m)
	connect(t, a, testPlan(), journal{})
	m.foreign = 1
	if err := a.RemoveOwned(context.Background()); code(err) != "RESTORE_CONFLICT" {
		t.Error(err)
	}
	if m.link != nil || m.servers != nil || len(m.run) != 0 {
		t.Error("the rest must be removed all the same")
	}
}

// While the exit changes, the guard keeps the way to the old one. What is on the
// link does not say whose it is, so only an exit that the guard was open for counts.
func TestGuardOpensForNoForeignExit(t *testing.T) {
	own, next, foreign := "203.0.113.7", "203.0.113.8", "203.0.113.99"
	to := func(ip string) platform.Plan {
		p := testPlan()
		p.Tunnel.Endpoint = netip.AddrPortFrom(addr(ip), 51820)
		return p
	}
	for name, c := range map[string]struct {
		on    string // the exit on the link
		fresh bool   // the service has just started and knows nothing
		to    string
		open  bool
	}{
		"own exit, another one is chosen":          {own, false, next, true},
		"foreign exit, another one is chosen":      {foreign, false, next, false},
		"foreign exit, the same one again":         {foreign, false, own, false},
		"own exit after a start, another one":      {own, true, next, false},
		"foreign exit after a start, the same one": {foreign, true, own, false},
	} {
		m := &pc{}
		a := newAdapter(t.TempDir(), m)
		connect(t, a, to(own), journal{})
		if c.fresh {
			a = newAdapter(t.TempDir(), m)
			a.tunnel = m.link
		}
		m.link.endpoint = netip.AddrPortFrom(addr(c.on), 51820)
		if err := a.Guard(context.Background(), to(c.to), nil); err != nil {
			t.Fatal(err)
		}
		open := func(ip string) bool {
			return slices.ContainsFunc(m.run, func(f filter) bool { return f.permit && f.remote == netip.PrefixFrom(addr(ip), 32) })
		}
		if open(c.on) != c.open || !open(c.to) {
			t.Errorf("%s: open for the exit on the link %v, for the chosen one %v", name, open(c.on), open(c.to))
		}
		if err := a.Activate(context.Background(), to(c.to), nil); err != nil {
			t.Fatal(err)
		}
		if open(c.on) || !open(c.to) {
			t.Errorf("%s, afterwards: open for the exit before %v, for the chosen one %v", name, open(c.on), open(c.to))
		}
	}
}

func TestSwitchAndHold(t *testing.T) {
	m, ctx := &pc{}, context.Background()
	a := newAdapter(t.TempDir(), m)
	connect(t, a, testPlan(), journal{})
	next := testPlan()
	next.Hold = true
	next.Tunnel.Endpoint = netip.MustParseAddrPort("203.0.113.8:51820")
	has := func(ip string) bool {
		return slices.ContainsFunc(m.run, func(f filter) bool { return f.permit && f.remote == netip.PrefixFrom(addr(ip), 32) })
	}
	if err := a.Guard(ctx, next, nil); err != nil {
		t.Fatal(err)
	}
	if !has("203.0.113.7") || !has("203.0.113.8") {
		t.Error("the old exit must work until the new one takes over")
	}
	if m.link.dropped != 1 {
		t.Error("packets of applications still wait inside the tunnel")
	}
	app := policy.Packet{Link: policy.LinkTunnel, Protocol: "tcp", Remote: addr("198.51.100.1"), RemotePort: 443}
	if decide(m.run, connectV4, app) {
		t.Error("an application can use the tunnel during the hold")
	}
	if err := a.Activate(ctx, next, nil); err != nil {
		t.Fatal(err)
	}
	if has("203.0.113.7") {
		t.Error("the old exit is still open")
	}
	if m.link.dropped != 1 {
		t.Error("the handshake with the new exit was thrown away")
	}
	next.Hold = false
	if err := a.Guard(ctx, next, nil); err != nil || !decide(m.run, connectV4, app) {
		t.Errorf("applications stay out after the hold: %v", err)
	}
}

func TestObserve(t *testing.T) {
	m := &pc{changes: make(chan change, 4)}
	a := newAdapter(t.TempDir(), m)
	ctx, cancel := context.WithCancel(context.Background())
	ev, err := a.Observe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if e := <-ev; e.Kind != platform.EventNetworkChanged || !strings.HasPrefix(e.Network.ID, "net_") || e.Network.Label != "Home" {
		t.Errorf("%+v", e)
	}
	for c, want := range map[change]platform.EventKind{changeSuspend: platform.EventSuspend, changeResume: platform.EventResume, changeUser: platform.EventUserSwitched} {
		m.changes <- c
		if e := <-ev; e.Kind != want {
			t.Errorf("%+v, want %s", e, want)
		}
	}
	m.changes <- changeNetwork // nothing really changed
	select {
	case e := <-ev:
		t.Errorf("an event without a change: %+v", e)
	case <-time.After(3 * settle):
	}
	cancel()
	for range ev { // the stream must end
	}
}

// The address of the router can arrive long after the network itself. Nothing
// announces it, and without it a trusted network looks like an unknown one.
func TestRouterThatAnswersLate(t *testing.T) {
	for after, atMost := range map[time.Duration]time.Duration{
		2500 * time.Millisecond: 4 * time.Second, // before the network counts as unknown
		5 * time.Minute:         5*time.Minute + slowCheck,
	} {
		synctest.Test(t, func(t *testing.T) {
			m := &pc{changes: make(chan change, 4)}
			a := newAdapter(t.TempDir(), m)
			m.hidden.Store(true)
			ctx, cancel := context.WithCancel(context.Background())
			ev, err := a.Observe(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if e := <-ev; e.Network.ID != "" {
				t.Fatalf("a router nobody knows gave an identity: %+v", e)
			}
			start := time.Now()
			time.AfterFunc(after, func() { m.hidden.Store(false) })
			e := <-ev
			if took := time.Since(start); e.Kind != platform.EventNetworkChanged || e.Network.ID == "" || took < after || took > atMost {
				t.Errorf("the router answered after %v, reported after %v: %+v", after, took, e)
			}
			asked := m.lookups.Load()
			time.Sleep(time.Hour)
			if n := m.lookups.Load() - asked; n != 0 {
				t.Errorf("asked %d more times for a router that is known", n)
			}
			cancel()
			for range ev {
			}
		})
	}
}

// A router that never answers may not keep the computer awake.
func TestRouterThatNeverAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &pc{changes: make(chan change, 4)}
		a := newAdapter(t.TempDir(), m)
		m.hidden.Store(true)
		ctx, cancel := context.WithCancel(context.Background())
		ev, err := a.Observe(ctx)
		if err != nil {
			t.Fatal(err)
		}
		<-ev
		time.Sleep(time.Hour)
		if n, most := m.lookups.Load(), int64(2*askTimes+time.Hour/slowCheck); n < askTimes || n > most {
			t.Errorf("asked %d times in an hour, at most %d expected", n, most)
		}
		select {
		case e := <-ev:
			t.Errorf("an event without a change: %+v", e)
		default:
		}
		cancel()
		for range ev {
		}
	})
}

func TestParseWifi(t *testing.T) {
	b := make([]byte, 604)
	binary.LittleEndian.PutUint32(b[520:], 4)
	copy(b[524:], "Home")
	binary.LittleEndian.PutUint32(b[588:], 1)
	if name, secured := parseWifi(b); name != "Home" || secured == nil || !*secured {
		t.Errorf("%q %v", name, secured)
	}
	binary.LittleEndian.PutUint32(b[520:], 400) // a length from outside must not be trusted
	if name, _ := parseWifi(b); name != "" {
		t.Errorf("%q", name)
	}
	if name, secured := parseWifi(b[:100]); name != "" || secured != nil {
		t.Error("half an answer")
	}
}

// An answer over IPv4 says nothing about IPv6. A server that stays silent is
// not waited for until the end either.
func TestEveryFamilyNeedsItsOwnAnswer(t *testing.T) {
	v4, v6, local := netip.MustParseAddr("10.2.0.1"), netip.MustParseAddr("fd00:2::1"), netip.MustParseAddr("127.0.0.1")
	const none = "FAMILY_NOT_ANSWERED"
	for name, c := range map[string]struct {
		servers []netip.Addr
		silent  netip.Addr
		v4, v6  string
	}{
		"both answer":           {[]netip.Addr{v4, v6}, netip.Addr{}, "", ""},
		"IPv6 stays silent":     {[]netip.Addr{v4, v6}, v6, "", none},
		"IPv4 stays silent":     {[]netip.Addr{v4, v6}, v4, none, ""},
		"only an IPv4 server":   {[]netip.Addr{v4}, netip.Addr{}, "", none},
		"a resolver of our own": {[]netip.Addr{local}, netip.Addr{}, none, none},
	} {
		a := newAdapter(t.TempDir(), &pc{silent: map[netip.Addr]bool{c.silent: true}})
		p := testPlan()
		p.DNS.Servers = c.servers
		p.Tunnel.Addresses = []netip.Prefix{netip.MustParsePrefix("10.2.0.2/32"), netip.MustParsePrefix("fd00:2::2/128")}
		p.Tunnel.AllowedIPs = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}
		began := time.Now()
		v := connect(t, a, p, journal{})
		if v.EgressV4.Status != "pass" || v.EgressV6.Status != "pass" || v.EgressV4.ReasonCode != c.v4 || v.EgressV6.ReasonCode != c.v6 || v.DNS.Status != "pass" {
			t.Errorf("%s: v4 %+v, v6 %+v, dns %+v", name, v.EgressV4, v.EgressV6, v.DNS)
		}
		if took := time.Since(began); took > 20*time.Second {
			t.Errorf("%s: waited %v for a silent server", name, took)
		}
	}
}

// The service can end at any moment of a change. The next one has to recognise
// the guard, or it holds everything until a person decides, and nobody has
// touched anything.
func TestAGuardSurvivesTheDeathOfItsProcess(t *testing.T) {
	guard := platform.Resource{ID: resGuard, Kind: kinds[resGuard]}
	for _, first := range []string{"announced", "set"} {
		for _, again := range []string{"", "announced", "set"} {
			for _, somebody := range []bool{false, true} {
				dir, m := t.TempDir(), &pc{}
				name := fmt.Sprintf("%s, then %q, somebody else %v", first, again, somebody)
				guardIs := func(want string) {
					t.Helper()
					if got := newAdapter(dir, m).inspect(guard); got != want {
						t.Errorf("%s: %s, want %s", name, got, want)
					}
				}
				change := func(dies string) {
					t.Helper()
					defer func() {
						if r := recover(); (r != nil) != (dies != "") {
							t.Fatalf("%s: it ended with %v", name, r)
						}
					}()
					m.diesAt = dies
					if err := newAdapter(dir, m).Guard(context.Background(), testPlan(), nil); err != nil {
						t.Fatal(err)
					}
				}
				change("")
				guardIs(owned)
				change(first)
				guardIs(owned)
				want := owned
				if somebody {
					m.serial += 10 // other filters than ours
					want = changed
					guardIs(want)
				}
				if again == "set" {
					want = owned // it has replaced what the other one did
				}
				if again != "" {
					change(again)
					guardIs(want)
				}
				change("")
				guardIs(owned)
				m.serial += 10
				guardIs(changed)
			}
		}
	}
}

// With a full disk the old note cannot be replaced. It has to go, because it
// would call the new filters somebody else's.
func TestAnOldNoteDoesNotOutliveAFullDisk(t *testing.T) {
	for _, dies := range []string{"set", ""} {
		dir, m := t.TempDir(), &pc{}
		if err := newAdapter(dir, m).Guard(context.Background(), testPlan(), nil); err != nil {
			t.Fatal(err)
		}
		writeNote = func(string, []byte) error { return errors.New("no space left") }
		func() {
			defer func() { writeNote = local.WriteFile; _ = recover() }()
			m.diesAt = dies
			if err := newAdapter(dir, m).Guard(context.Background(), testPlan(), nil); err != nil {
				t.Errorf("the filters are set, and it says %v", err)
			}
		}()
		if m.serial != 2 {
			t.Fatalf("the filters were set %d times", m.serial)
		}
		if got := newAdapter(dir, m).inspect(platform.Resource{ID: resGuard, Kind: kinds[resGuard]}); got != owned {
			t.Errorf("it ended at %q: %s", dies, got)
		}
	}
}

// A full disk keeps the note about the filters from being written. They are set
// all the same, and a change by somebody else is still noticed.
func TestGuardWithoutItsNote(t *testing.T) {
	dir, m := t.TempDir(), &pc{}
	a := newAdapter(dir, m)
	if err := os.MkdirAll(filepath.Join(dir, noteFile, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if local.WriteFile(filepath.Join(dir, noteFile), []byte("x")) == nil {
		t.Fatal("the note can be written, so this proves nothing")
	}
	p := testPlan()
	p.Strict = true
	if err := a.Guard(context.Background(), p, nil); err != nil {
		t.Fatalf("the filters are set, and it says %v", err)
	}
	if v, _ := a.Verify(context.Background(), p); v.Block.Status != "pass" {
		t.Errorf("the block says %s %s", v.Block.Status, v.Block.ReasonCode)
	}
	m.serial++
	if v, _ := a.Verify(context.Background(), p); v.Block.ReasonCode != reasonGuardChanged {
		t.Errorf("after a change by somebody else: %s %s", v.Block.Status, v.Block.ReasonCode)
	}
}
