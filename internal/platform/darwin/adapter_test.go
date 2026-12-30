package darwin

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

// mac is a pretend computer. It keeps the state that the tools would keep, so
// the tests look at the result and at the order of the steps.
type mac struct {
	silent    map[netip.Addr]bool // DNS servers that never answer
	mainRules string
	anchor    string
	other     map[string]string // routes of other programs
	routes    map[string]bool
	dns       string
	link      *fakeWire
	foreign   bool // somebody else owns our link name
	lingers   int  // how often a closed link is still seen
	tokens    int
	drops     uint64
	leaky     bool // PF accepts the rules but does not ask them
	skipLo    bool
	noAccount bool
	wake      int64
	user      uint32
	routeCh   chan struct{}
	log       []string
	failOn    string
	failLate  bool         // it has done its work before it fails
	diesAt    string       // the service is killed at this command
	diesAfter bool         // and the command has done its work by then
	hidden    atomic.Bool  // the router has not told its hardware address
	lookups   atomic.Int64 // how often it was looked up
	anchored  bool         // PF knows our anchor since an earlier start of the service
	ways      string       // what the name service has open past PF, and which signal ends it
	others    int          // how many more looks find a connection of another program past PF
	noList    bool         // macOS does not say who goes around PF
	nameless  bool         // the name service does not come back
	cardGone  atomic.Bool
	wifi      bool
	captive   atomic.Pointer[string] // what macOS notes about a sign-in page
}

const flows = `Proto Local Address        Remote Address          InBytes OutBytes InPkts/InSPkts OutPkts/OutSPkts SvC NetIf Port Adv Flags             Local State  Remote State Local RTT  Remote RTT Process.PID
 tcp4 192.168.64.8.49158  192.0.2.21.443          10474   0        28/26          0/0              BE  en0   1    -   -c-q------------_                                                  kernel_task.0(Runner.Worker.1042)
quic6 *.61377             *.*                     0       0        0/0            0/0              BE  en0   10   0   --lq------------_                                                  replicatord.472
quic6 fe80::1%awdl0.61378 fe80::2%awdl0.61379     10      10       1/0            1/0              BE  awdl0 10   0   tc-q------------_  MULTIPLE     MULTIPLE                           sharingd.473
 udp4 10.77.201.2.54065   192.0.2.139.443         0       580      0/0            20/0             BE  utun4300 3 0   tc-q------------_  SINGLE       NO_TRAFFIC                         cloudd.411
`
const otherWay = ` tcp4 192.168.64.11.56032  192.0.2.163.443       11370   3039     16/10          12/0             BE  en0   26   0   tc-qwe----------_  ESTABLISHED  ESTABLISHED  10.250ms     5.250ms    parsecd.453
`
const oldWay = `quic4 192.168.64.8.61778  192.0.2.233.443         6089    6089     14/0           12/0             BE  en0   17   1   tc-q-----------S_  MULTIPLE     MULTIPLE                           mDNSResponder.193
`

func newMac() *mac {
	return &mac{mainRules: "scrub-anchor \"com.apple/*\" all fragment reassemble\nanchor \"com.apple/*\" all\n",
		routes: map[string]bool{}, other: map[string]string{}, routeCh: make(chan struct{}, 1)}
}

// died ends the service in the middle of a step.
type died struct{}

func (m *mac) run(_ context.Context, stdin, tool string, args ...string) (_ string, err error) {
	cmd := tool[strings.LastIndex(tool, "/")+1:] + " " + strings.Join(args, " ")
	m.log = append(m.log, cmd)
	if m.diesAt != "" && strings.Contains(cmd, m.diesAt) {
		if !m.diesAfter {
			panic(died{})
		}
		defer panic(died{})
	}
	if m.failOn != "" && strings.Contains(cmd, m.failOn) {
		failed := errors.New("a system tool failed")
		if !m.failLate {
			return "", failed
		}
		defer func() { err = failed }()
	}
	switch {
	case cmd == "pfctl -s rules":
		return m.mainRules, nil
	case cmd == "pfctl -v -s Anchors":
		if m.anchored {
			return "  com.apple\n  " + anchor + "\n", nil
		}
		return "  com.apple\n", nil
	case cmd == "skywalkctl flow -n":
		if m.noList {
			return "", errors.New("no such tool")
		}
		out := flows
		if m.others > 0 {
			m.others--
			out += otherWay
		}
		if m.ways != "" {
			out += oldWay
		}
		return out, nil
	case strings.HasPrefix(cmd, "killall "):
		if m.ways == "refused" {
			return "", errors.New("operation not permitted")
		}
		if args[0] == m.ways {
			m.ways = ""
		}
	case strings.HasPrefix(cmd, "dscacheutil "):
		if m.nameless {
			return "", nil
		}
		return "name: localhost\nip_address: 127.0.0.1\n", nil
	case cmd == "pfctl -a "+anchor+" -f -":
		m.anchor, m.anchored = stdin, true
	case cmd == "pfctl -a "+anchor+" -F rules":
		m.anchor = ""
	case cmd == "pfctl -a "+anchor+" -s rules":
		return m.anchor, nil
	case cmd == "pfctl -a "+anchor+" -s labels":
		if m.anchor == "" {
			return "", nil
		}
		return fmt.Sprintf("cavevpn:guard_drops 1 %d 0 0 0 0 0 0\n", m.drops), nil
	case strings.Contains(cmd, "pfctl -E"):
		m.tokens++
		return "", os.WriteFile(args[len(args)-1], []byte("No ALTQ support in kernel\npf enabled\nToken : 4242\n"), 0o600)
	case cmd == "pfctl -s References":
		out := "TOKENS:\nPID      Process Name                 TOKEN                    TIMESTAMP\n"
		for range m.tokens {
			out += "8178     pfctl                        4242                     0 days 00:00:01\n"
		}
		return out, nil
	case strings.HasPrefix(cmd, "pfctl -X "):
		if args[1] != "4242" || m.tokens == 0 {
			return "", errors.New("a system tool failed") // "pf: token invalid"
		}
		m.tokens--
	case cmd == "pfctl -s info":
		return "Status: Enabled for 0 days\n", nil
	case cmd == "pfctl -v -s Interfaces":
		if m.skipLo {
			return "all\nlo0 (skip)\n", nil
		}
		return "all\nlo0\n", nil
	case strings.HasPrefix(cmd, "pfctl"):
		if !strings.Contains(cmd, "states") {
			return "", fmt.Errorf("unexpected: %s", cmd)
		}
	case strings.HasPrefix(cmd, "scutil --dns"):
		s, _ := parseEntry(m.dns)
		out := "DNS configuration\n\nresolver #1\n"
		for i, a := range s {
			out += fmt.Sprintf("  nameserver[%d] : %s\n", i, a)
		}
		return out, nil
	case cmd == "scutil ":
		switch {
		case strings.Contains(stdin, "/en0/CaptiveNetwork"):
			if s := m.captive.Load(); s != nil {
				return *s, nil
			}
			return "  No such key\n", nil
		case strings.Contains(stdin, "show "):
			return m.dns, nil
		case strings.Contains(stdin, "remove "+storeBase+"/DNS"):
			m.dns = ""
		default:
			_, rest, _ := strings.Cut(stdin, "ServerAddresses * ")
			line, _, _ := strings.Cut(rest, "\n")
			m.dns = "<dictionary> {\n  ServerAddresses : <array> {\n"
			for i, s := range strings.Fields(line) {
				m.dns += fmt.Sprintf("    %d : %s\n", i, s)
			}
			m.dns += "  }\n}\n"
		}
	case strings.HasPrefix(cmd, "route -n add"):
		if m.other[args[3]] == "" {
			m.routes[args[3]] = true
		} // like the real tool, it does not always say that it failed
	case strings.HasPrefix(cmd, "route -n get"):
		return m.lookup(args[3]), nil
	case strings.HasPrefix(cmd, "netstat"):
		out := "default 192.168.1.1 UGScg en0\n"
		for r, l := range m.other {
			out += r + " " + l + " USc " + l + "\n"
		}
		for r := range m.routes {
			out += r + " " + tunnelLink + " USc " + tunnelLink + "\n"
		}
		return out, nil
	case strings.HasPrefix(cmd, "ifconfig -v") && m.wifi:
		return "\ttype: Wi-Fi\n", nil
	case strings.HasPrefix(cmd, "ifconfig"), strings.HasPrefix(cmd, "pmset"),
		strings.HasPrefix(cmd, "ipconfig"):
		return "", nil
	case strings.HasPrefix(cmd, "arp"), strings.HasPrefix(cmd, "ndp"):
		m.lookups.Add(1)
		if m.hidden.Load() {
			return "? (192.168.1.1) at (incomplete) on en0", nil
		}
		return "? (192.168.1.1) at 2:0:0:0:0:1 on en0", nil
	default:
		return "", fmt.Errorf("unexpected: %s", cmd)
	}
	return "", nil
}

func (m *mac) lookup(dst string) string {
	best, link := -1, "en0"
	if a, err := netip.ParseAddr(dst); err == nil {
		for r := range m.routes {
			if p := netip.MustParsePrefix(r); p.Contains(a) && p.Bits() > best && m.link != nil {
				best, link = p.Bits(), tunnelLink
			}
		}
		for r, l := range m.other {
			if p := netip.MustParsePrefix(r); p.Contains(a) && p.Bits() > best {
				best, link = p.Bits(), l
			}
		}
	}
	return "   gateway: 192.168.1.1\n interface: " + link + "\n"
}

func (m *mac) openTunnel(int) (wire, error) {
	m.log = append(m.log, "open tunnel")
	m.link = &fakeWire{m: m}
	return m.link, nil
}
func (m *mac) linkExists(n string) bool {
	if m.link == nil && m.lingers > 0 {
		m.lingers--
		return n == tunnelLink
	}
	return n == tunnelLink && (m.link != nil || m.foreign)
}
func (m *mac) card(n string) (uplink, error)   { return uplink{index: 4, mtu: 1500, name: n}, nil }
func (m *mac) cardUp(int) bool                 { return !m.cardGone.Load() }
func (m *mac) nets() []policy.LocalNet         { return nil }
func (m *mac) account(n string) (uint32, bool) { return dnsUID, n == DNSAccount && !m.noAccount }
func (m *mac) admin() bool                     { return true }
func (m *mac) ask(ctx context.Context, s netip.Addr) bool {
	if m.silent[s] {
		<-ctx.Done()
		return false
	}
	return m.link != nil
}
func (m *mac) wakeTime() int64                                       { return m.wake }
func (m *mac) consoleUser() uint32                                   { return m.user }
func (m *mac) powerChanges(context.Context) <-chan struct{}          { return nil }
func (m *mac) routeChanges(context.Context) (<-chan struct{}, error) { return m.routeCh, nil }

// probe finds its way like a socket that is tied to a card: over the default route,
// which the kernel looks up by asking for the address 0.0.0.0 or ::.
func (m *mac) probe(_ int, v6 bool) error {
	none := "0.0.0.0"
	if v6 {
		none = "::"
	}
	if strings.Contains(m.lookup(none), tunnelLink) {
		return errors.New("network is unreachable")
	}
	if !m.leaky && strings.Contains(m.anchor, "block drop out quick all") {
		m.drops++
		return errors.New("no route to host")
	}
	return nil
}

type fakeWire struct {
	m        *mac
	endpoint netip.AddrPort
	own      []byte
	peers    [][]byte
	card     int
	dropped  int
}

func (w *fakeWire) index() int { return 30 }
func (w *fakeWire) configure(t *platform.Tunnel, card int) error {
	w.m.log = append(w.m.log, "configure tunnel")
	w.endpoint, w.card = t.Endpoint, card
	w.own, w.peers = publicKey(t.PrivateKey), [][]byte{t.PublicKey}
	return nil
}
func (w *fakeWire) moveTo(card int) error { w.card = card; return nil }
func (w *fakeWire) dropStaged() error     { w.dropped++; return nil }
func (w *fakeWire) stats() (wireStats, error) {
	return wireStats{own: w.own, peers: w.peers, endpoint: w.endpoint, rx: 7, tx: 9, handshake: time.Now()}, nil
}
func (w *fakeWire) close() error {
	w.m.log = append(w.m.log, "close tunnel")
	w.m.link, w.m.routes = nil, map[string]bool{} // the kernel takes the routes away
	return nil
}

// lateWire has no handshake until a moment, and counts who asks.
type lateWire struct {
	fakeWire
	from  time.Time
	asked int
}

func (w *lateWire) stats() (wireStats, error) {
	w.asked++
	s := wireStats{own: publicKey(testPlan().Tunnel.PrivateKey), peers: [][]byte{testPlan().Tunnel.PublicKey}}
	if !time.Now().Before(w.from) {
		s.handshake = w.from
	}
	return s, nil
}

func TestWaitingForAnExitIsQuiet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	dead := &lateWire{from: time.Now().Add(time.Hour)}
	if f := waitHandshake(ctx, dead, testPlan().Tunnel); f.ReasonCode != reasonNoHandshake {
		t.Errorf("%+v", f)
	}
	if dead.asked > 40 { // every 5 milliseconds would be 400
		t.Errorf("asked %d times in 2 seconds", dead.asked)
	}
	for _, after := range []time.Duration{0, 30 * time.Millisecond, 400 * time.Millisecond} {
		began := time.Now()
		if f := waitHandshake(context.Background(), &lateWire{from: began.Add(after)}, testPlan().Tunnel); f.Status != "pass" {
			t.Errorf("%v: %+v", after, f)
		}
		if late := time.Since(began) - after; late > after/4+150*time.Millisecond { // the rest is for a busy computer
			t.Errorf("a handshake after %v was seen %v later", after, late)
		}
	}
}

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
		m, j := newMac(), journal{}
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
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

func TestConnectAndRestore(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	j := journal{}
	v := connect(t, a, testPlan(), j)
	for name, f := range map[string]platform.Finding{"tunnel": v.Tunnel, "route": v.Route, "dns": v.DNS, "block": v.Block, "v4": v.EgressV4} {
		if f.Status != "pass" {
			t.Errorf("%s: %+v", name, f)
		}
	}
	guard := slices.IndexFunc(m.log, func(s string) bool { return strings.HasSuffix(s, "-f -") })
	if open := slices.Index(m.log, "open tunnel"); guard < 0 || open < guard {
		t.Errorf("the tunnel came before the guard: %v", m.log)
	}
	for _, c := range m.log {
		if strings.HasPrefix(c, "pfctl") && strings.Contains(c, " -f") && !strings.Contains(c, "-a "+anchor) {
			t.Errorf("this replaces the rules of the person: %s", c)
		}
		if strings.Contains(c, "delete") || strings.Contains(c, "change") {
			t.Errorf("this touches a route of somebody else: %s", c)
		}
	}

	// A new process knows nothing. The link died with the old one.
	m.link, m.routes = nil, map[string]bool{}
	next := newAdapter(Options{StateDir: a.dir}, m)
	states, _ := next.Inspect(context.Background(), nil)
	if len(states) != 2 {
		t.Errorf("found by marks alone: %+v", states)
	}
	m.log = nil
	if _, err := next.Restore(context.Background(), j.list(), false, j); err != nil {
		t.Fatal(err)
	}
	if m.anchor != "" || m.dns != "" || m.tokens != 0 || len(j) != 0 {
		t.Errorf("left: %q %q %d %v", m.anchor, m.dns, m.tokens, j)
	}
	if dns, fw := slices.Index(m.log, "scutil "), slices.Index(m.log, "pfctl -a "+anchor+" -F rules"); fw < dns {
		t.Error("the protection went first")
	}
	if err := next.RemoveOwned(context.Background()); err != nil {
		t.Error("running it twice is safe:", err)
	}
}

// A plan without anything takes the guard away. The tunnel has to go first, or
// the exit could reach this computer in between.
func TestNoTunnelWithoutAGuard(t *testing.T) {
	m, j, ctx := newMac(), journal{}, context.Background()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	connect(t, a, testPlan(), j)
	m.log = nil
	if err := a.Guard(ctx, platform.Plan{}, j); err != nil {
		t.Fatal(err)
	}
	stop, open := slices.Index(m.log, "close tunnel"), slices.Index(m.log, "pfctl -a "+anchor+" -F rules")
	if stop < 0 || open < stop || m.anchor != "" {
		t.Errorf("tunnel closed at %d, guard removed at %d: %v", stop, open, m.log)
	}
	if _, left := j[resLink]; left {
		t.Error("the journal still names the tunnel")
	}
}

// Every change is on record before it is made, whatever fails afterwards.
func TestRecordedBeforeItHappens(t *testing.T) {
	for failing, want := range map[string][]string{
		"-f -":            {resGuard},
		"ifconfig":        {resGuard, resLink, resDNS},
		"route -n add":    {resGuard, resLink, resDNS},
		"scutil ":         {resGuard, resLink, resDNS},
		"nothing at all!": {resGuard, resLink, resDNS},
	} {
		m, j, ctx := newMac(), journal{}, context.Background()
		m.failOn = failing
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		if err := a.Guard(ctx, testPlan(), j); err == nil {
			_ = a.Activate(ctx, testPlan(), j)
		}
		for _, id := range want {
			if _, ok := j[id]; !ok {
				t.Errorf("%q failed: %s is not in the journal: %v", failing, id, j)
			}
		}
	}
}

func TestVerifyLooksAtTraffic(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	m.leaky = true // the rules are listed, but packets pass
	if v := connect(t, a, testPlan(), journal{}); v.Block.ReasonCode != reasonGuardIneffect {
		t.Errorf("a guard that blocks nothing was believed: %+v", v.Block)
	}
	m.leaky = false
	m.anchor = strings.Replace(m.anchor, "block drop out quick all", "pass out quick all", 1)
	if v, _ := a.Verify(context.Background(), testPlan()); v.Block.ReasonCode != reasonGuardChanged {
		t.Errorf("%+v", v.Block)
	}
	if !a.repairGuard(context.Background(), false) || !strings.Contains(m.anchor, "block drop out quick all") {
		t.Error("the guard was not put back")
	}
	if a.repairGuard(context.Background(), false) {
		t.Error("an intact guard was written again")
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		mac  func(*mac)
		plan func(*platform.Plan)
		want string
	}{
		"strict":              {plan: func(p *platform.Plan) { p.Strict = true }, want: "PROFILE_UNSUPPORTED"},
		"hold, no account":    {mac: func(m *mac) { m.noAccount = true }, plan: func(p *platform.Plan) { p.Hold = true }, want: "PROFILE_UNSUPPORTED"},
		"no anchor":           {mac: func(m *mac) { m.mainRules = "pass all\n" }, want: "PROFILE_UNSUPPORTED"},
		"link name taken":     {mac: func(m *mac) { m.foreign = true }, want: "CONFLICT"},
		"hold, open loopback": {mac: func(m *mac) { m.skipLo = true }, plan: func(p *platform.Plan) { p.Hold = true; p.DNS.Servers = []netip.Addr{addr("127.0.0.1")} }, want: "PROFILE_UNSUPPORTED"},
	} {
		m := newMac()
		if c.mac != nil {
			c.mac(m)
		}
		p := testPlan()
		if c.plan != nil {
			c.plan(&p)
		}
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		if err := a.Prepare(ctx, p, nil); code(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
		if name == "link name taken" {
			continue // Guard does not need the link
		}
		if err := a.Guard(ctx, p, nil); code(err) != c.want || m.anchor != "" || m.tokens != 0 {
			t.Errorf("%s: refused with %v, but something changed", name, err)
		}
	}
}

// killedMac ends the service while pfctl switches PF on: it was done, and nobody
// is there any more to hear about it.
type killedMac struct{ *mac }

func (m killedMac) run(ctx context.Context, stdin, tool string, args ...string) (string, error) {
	out, err := m.mac.run(ctx, stdin, tool, args...)
	if strings.Contains(strings.Join(args, " "), "pfctl -E") {
		return "", context.Canceled
	}
	return out, err
}

// PF stays on until every reference is given back. One whose number is lost would
// keep it on until the next start of the computer, also after removal.
func TestAKillDoesNotLoseTheReference(t *testing.T) {
	ctx := context.Background()
	for name, next := range map[string]func(*Adapter, journal) error{
		"the next start gives up": func(a *Adapter, j journal) error {
			_, err := a.Restore(ctx, j.list(), false, j)
			return err
		},
		"the next start goes on": func(a *Adapter, j journal) error {
			return errors.Join(a.Guard(ctx, testPlan(), j), a.Guard(ctx, platform.Plan{}, j))
		},
		"it is removed": func(a *Adapter, _ journal) error { return a.RemoveOwned(ctx) },
	} {
		m, j, dir := newMac(), journal{}, t.TempDir()
		if newAdapter(Options{StateDir: dir}, killedMac{m}).Guard(ctx, testPlan(), j) == nil || m.tokens != 1 || m.anchor != "" {
			t.Fatalf("%s: it was not ended in between: %d references, %q", name, m.tokens, m.anchor)
		}
		a := newAdapter(Options{StateDir: dir}, m)
		if err := next(a, j); err != nil || m.tokens != 0 || a.read(tokenFile) != "" {
			t.Errorf("%s: %v, %d references are left, and the file says %q", name, err, m.tokens, a.read(tokenFile))
		}
	}
}

// A restart of the computer ends every reference, and the file still names one.
func TestAReferenceFromBeforeTheRestart(t *testing.T) {
	ctx := context.Background()
	restarted := func() (*mac, *Adapter, journal) {
		m, j, dir := newMac(), journal{}, t.TempDir()
		connect(t, newAdapter(Options{StateDir: dir}, m), testPlan(), j)
		m.anchor, m.dns, m.link, m.routes, m.tokens = "", "", nil, map[string]bool{}, 0
		return m, newAdapter(Options{StateDir: dir}, m), j
	}
	_, a, _ := restarted()
	if err := a.RemoveOwned(ctx); err != nil {
		t.Errorf("removal: %v", err)
	}
	_, a, j := restarted()
	if _, err := a.Restore(ctx, j.list(), false, j); err != nil || a.read(tokenFile) != "" {
		t.Errorf("the next start: %v, and the file says %q", err, a.read(tokenFile))
	}
	// Somebody else has PF on, and may turn it off at any time.
	m, a, j := restarted()
	if err := a.Guard(ctx, testPlan(), j); err != nil || m.tokens != 1 {
		t.Errorf("the guard has %d references of its own: %v", m.tokens, err)
	}
	for range 2 {
		if err := a.Guard(ctx, testPlan(), j); err != nil || m.tokens != 1 {
			t.Errorf("setting it again: %d references, %v", m.tokens, err)
		}
	}
}

func TestAnotherVPNKeepsItsRoutes(t *testing.T) {
	m := newMac()
	m.other["0.0.0.0/1"] = "utun3"
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	ctx, p := context.Background(), testPlan()
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.Activate(ctx, p, nil); code(err) != "CONFLICT" {
		t.Errorf("%v", err)
	}
	if m.other["0.0.0.0/1"] != "utun3" {
		t.Error("the other VPN lost its route")
	}
	if len(m.routes) > 0 {
		t.Errorf("and got %v on top of it", m.routes)
	}
}

// With 0.0.0.0/1 on a real macOS the check could send nothing after connecting, and
// the tunnel's own socket would have reached nothing on a Mac with one card.
func TestSocketsTiedToTheCardKeepTheirWay(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	if v := connect(t, a, testPlan(), journal{}); v.Block.Status != "pass" {
		t.Errorf("%+v", v.Block)
	}
	before := m.drops
	for _, v6 := range []bool{false, true} {
		_ = m.probe(4, v6)
	}
	if m.drops != before+2 {
		t.Errorf("the guard saw %d of 2 packets", m.drops-before)
	}
}

func TestForeignRulesStay(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	connect(t, a, testPlan(), journal{})
	const theirs = "pass in quick on en9 all no state"
	m.anchor += theirs + "\n"
	err := a.RemoveOwned(context.Background())
	if code(err) != "RESTORE_CONFLICT" || strings.TrimSpace(m.anchor) != theirs {
		t.Errorf("%v, anchor %q", err, m.anchor)
	}
	if m.link != nil || m.dns != "" {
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
		m := newMac()
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		connect(t, a, to(own), journal{})
		if c.fresh {
			a = newAdapter(Options{StateDir: t.TempDir()}, m)
			a.tunnel = m.link
		}
		m.link.endpoint = netip.AddrPortFrom(addr(c.on), 51820)
		if err := a.Guard(context.Background(), to(c.to), nil); err != nil {
			t.Fatal(err)
		}
		open := func(ip string) bool { return strings.Contains(m.anchor, ip) }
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
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	j := journal{}
	p := testPlan()
	connect(t, a, p, j)
	next := testPlan()
	next.Hold = true
	next.Tunnel.Endpoint = netip.MustParseAddrPort("203.0.113.8:51820")
	if err := a.Guard(context.Background(), next, j); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.anchor, "203.0.113.7") || !strings.Contains(m.anchor, "203.0.113.8") {
		t.Error("the old exit must work until the new one takes over")
	}
	if m.link.dropped != 1 {
		t.Error("packets of applications still wait inside the tunnel")
	}
	if err := a.Activate(context.Background(), next, j); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.anchor, "203.0.113.7") {
		t.Error("the old exit is still open")
	}
	if m.link.dropped != 1 {
		t.Error("the handshake with the new exit was thrown away")
	}
}

// Our anchor is there as soon as the service runs. It closes nothing, it does not
// switch PF on, and it is no guard.
func TestAnchorBeforeAnythingIsClosed(t *testing.T) {
	load := "pfctl -a " + anchor + " -f -"
	observe := func(m *mac) *Adapter {
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if _, err := a.Observe(ctx); err != nil {
			t.Fatal(err)
		}
		return a
	}
	m := newMac()
	a := observe(m)
	if !slices.Contains(m.log, load) || m.anchor != "" || m.tokens != 0 {
		t.Errorf("rules %q, %d references, %v", m.anchor, m.tokens, m.log)
	}
	if states, err := a.Inspect(context.Background(), nil); err != nil || len(states) != 0 {
		t.Errorf("an empty anchor counts as something of ours: %+v %v", states, err)
	}

	// The service comes back after a crash. The guard of the last run stays, also
	// when PF does not say what is in there.
	for _, failOn := range []string{"", "-s rules"} {
		m = newMac()
		m.anchor, m.failOn = "block drop out quick all\n", failOn
		observe(m)
		if m.anchor == "" || slices.Contains(m.log, load) {
			t.Errorf("the guard of the last run was replaced: %v", m.log)
		}
	}
}

// Every program that a check starts wakes the computer, and there is a check every
// minute for as long as the tunnel is up.
func TestACheckStartsFewPrograms(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	connect(t, a, testPlan(), journal{})
	from := len(m.log)
	if v, err := a.Verify(context.Background(), testPlan()); err != nil || v.Route.Status != "pass" {
		t.Fatalf("%+v %v", v.Route, err)
	}
	if n := len(m.log) - from; n > 16 {
		t.Errorf("%d programs: %v", n, m.log[from:])
	}
	// One route in the middle is gone. The kernel is asked, and that is a fault.
	delete(m.routes, "8.0.0.0/5")
	if v, _ := a.Verify(context.Background(), testPlan()); v.Route.ReasonCode != reasonRouteMissing {
		t.Errorf("a route is missing: %+v", v.Route)
	}
	// So is one that leads somewhere else.
	m.other["8.0.0.0/5"] = "utun3"
	if v, _ := a.Verify(context.Background(), testPlan()); v.Route.ReasonCode != reasonRouteMissing {
		t.Errorf("a route belongs to another VPN: %+v", v.Route)
	}
}

// The name service of macOS keeps connections that go around PF. They end once, when
// our anchor appears, and as gently as it goes.
func TestOldWaysEndOnce(t *testing.T) {
	for name, c := range map[string]struct {
		m         *mac
		signals   []string
		block     string
		dns, back string
	}{
		"nobody goes around":          {newMac(), nil, "pass ", "pass ", "pass "},
		"it lets go of them":          {&mac{ways: "-HUP"}, []string{"-HUP"}, "pass ", "pass ", "pass "},
		"it has to start again":       {&mac{ways: "-TERM"}, []string{"-HUP", "-TERM"}, "pass ", "pass ", "pass "},
		"macOS does not allow it":     {&mac{ways: "refused"}, []string{"-HUP"}, "unknown OLDER_CONNECTIONS_AROUND", "pass ", "pass "},
		"it holds on to them":         {&mac{ways: "nothing"}, []string{"-HUP", "-TERM"}, "unknown OLDER_CONNECTIONS_AROUND", "pass ", "pass "},
		"another program does soon":   {&mac{others: 2}, nil, "pass ", "pass ", "pass "},
		"another program does not":    {&mac{others: 1 << 30}, nil, "unknown OLDER_CONNECTIONS_AROUND", "pass ", "pass "},
		"only the other one does not": {&mac{others: 1 << 30, ways: "-HUP"}, []string{"-HUP"}, "unknown OLDER_CONNECTIONS_AROUND", "pass ", "pass "},
		"nobody can look":             {&mac{noList: true}, []string{"-TERM"}, "pass ", "pass ", "pass "},
		"names do not come back":      {&mac{ways: "-TERM", nameless: true}, []string{"-HUP", "-TERM"}, "pass ", "fail DNS_UNAVAILABLE", "pass "},
	} {
		m, base := c.m, newMac()
		m.mainRules, m.routes, m.other, m.routeCh = base.mainRules, base.routes, base.other, base.routeCh
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		a.patience = patience{settle: time.Millisecond, closing: 20 * time.Millisecond, names: 20 * time.Millisecond, pause: time.Millisecond}
		start := func() (signals []string) {
			from := len(m.log)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if _, err := a.Observe(ctx); err != nil {
				t.Fatal(err)
			}
			for _, l := range m.log[from:] {
				if s, ok := strings.CutPrefix(l, "killall "); ok {
					signals = append(signals, strings.TrimSuffix(s, " mDNSResponder"))
				}
			}
			return signals
		}
		if got := start(); !slices.Equal(got, c.signals) {
			t.Errorf("%s: sent %v, not %v", name, got, c.signals)
		}
		// Whoever asks while nothing is connected hears the same.
		said := map[string]string{}
		for _, it := range a.Capabilities(context.Background()).Items {
			if it.Supported && !it.Configured && it.ReasonCode != nil {
				said[it.Name] = *it.ReasonCode
			}
		}
		want := map[string]string{}
		if strings.HasPrefix(c.block, "unknown") {
			want["firewall-guard"] = "OLDER_CONNECTIONS_AROUND"
		}
		if strings.HasPrefix(c.dns, "fail") {
			want["dns"] = "NAME_SERVICE_SILENT"
		}
		if !maps.Equal(said, want) {
			t.Errorf("%s: before connecting it says %v", name, said)
		}
		v := connect(t, a, testPlan(), journal{})
		if got := v.Block.Status + " " + v.Block.ReasonCode; got != c.block {
			t.Errorf("%s: block is %s", name, got)
		}
		if got := v.DNS.Status + " " + v.DNS.ReasonCode; got != c.dns {
			t.Errorf("%s: names are %s", name, got)
		}
		m.ways, m.others, m.nameless = "", 0, false // the person has started the computer again, or it came back by itself
		if v, err := a.Verify(context.Background(), testPlan()); err != nil || v.Block.Status != "pass" || v.DNS.Status+" "+v.DNS.ReasonCode != c.back {
			t.Errorf("%s: it stays bad: %+v %+v %v", name, v.Block, v.DNS, err)
		}
		// Whatever comes later, the name service is left alone until the computer starts again.
		m.ways = "-TERM"
		if got := start(); len(got) != 0 {
			t.Errorf("%s: the next start of the service sent %v", name, got)
		}
		if v, _ := a.Verify(context.Background(), testPlan()); !m.noList && v.Block.ReasonCode != "OLDER_CONNECTIONS_AROUND" {
			t.Errorf("%s: the next start of the service does not see what is still open: %+v", name, v.Block)
		}
	}
}

// Without its card the tunnel sends nothing, so nothing is missing an answer.
func TestTheCardOfTheTunnelIsGone(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	connect(t, a, testPlan(), journal{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ev, err := a.Observe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	<-ev // where we are
	m.cardGone.Store(true)
	for range 2 { // it is news only once
		m.routeCh <- struct{}{}
	}
	select {
	case e := <-ev:
		if e.Kind != platform.EventTunnelLost {
			t.Errorf("%+v", e)
		}
	case <-time.After(settle):
		t.Error("the tunnel still counts as alive")
	}
	select {
	case e := <-ev:
		t.Errorf("a second event: %+v", e)
	case <-time.After(3 * settle):
	}
}

func TestObserve(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	ctx, cancel := context.WithCancel(context.Background())
	ev, err := a.Observe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first := <-ev
	if first.Kind != platform.EventNetworkChanged || !strings.HasPrefix(first.Network.ID, "net_") || first.Network.Label != "" {
		t.Errorf("%+v", first)
	}
	m.routeCh <- struct{}{} // nothing really changed
	select {
	case e := <-ev:
		t.Errorf("an event without a change: %+v", e)
	case <-time.After(3 * settle):
	}
	cancel()
	if _, open := <-ev; open {
		t.Error("the stream must end")
	}

	o := &observer{a: a, out: make(chan platform.Event, 4), done: make(chan struct{})}
	m.wake, m.user = 5, 502
	o.slow(context.Background())
	if e := <-o.out; e.Kind != platform.EventResume {
		t.Errorf("%+v", e)
	}
	if e := <-o.out; e.Kind != platform.EventUserSwitched {
		t.Errorf("%+v", e)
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
			m := newMac()
			a := newAdapter(Options{StateDir: t.TempDir()}, m)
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
		m := newMac()
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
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

// The kernel sends every listener a copy of the answer to any question.
func TestAnswersAreNoNews(t *testing.T) {
	msg := func(kind byte) []byte { return append([]byte{92, 0, 5, kind}, make([]byte, 88)...) }
	for kind, want := range map[byte]bool{1: true, 2: true, 3: true, 6: true, 0xc: true, 0xd: true, 0xe: true, 0x12: true,
		4: false, 0x14: false, 5: false, 7: false, 0xb: false} {
		if tellsChange(msg(kind)) != want {
			t.Errorf("message %#x: want %v", kind, want)
		}
	}
	if tellsChange(nil) || tellsChange([]byte{1, 0, 5}) {
		t.Error("half a message")
	}
}

func TestCounters(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	c, err := a.ReadCounters(context.Background())
	if err != nil || c.RxBytes != nil || c.HandshakeAge != nil {
		t.Errorf("without a tunnel there is nothing to count: %+v", c)
	}
	connect(t, a, testPlan(), journal{})
	started := 0
	m.drops = 5
	c, _ = a.ReadCounters(context.Background())
	if *c.FirewallDrops != 5 || *c.RxBytes != 7 || *c.TxBytes != 9 || !*c.InterfaceUp {
		t.Errorf("%+v", c)
	}
	if err := a.Guard(context.Background(), testPlan(), nil); err != nil {
		t.Fatal(err)
	}
	m.drops = 1 // PF starts again at zero with new rules
	if c, _ = a.ReadCounters(context.Background()); *c.FirewallDrops != 6 {
		t.Errorf("the count went backwards: %d", *c.FirewallDrops)
	}

	// The engine asks every 3 seconds for as long as the tunnel is up.
	started, m.drops = len(m.log), 4
	for range 5 {
		if c, _ = a.ReadCounters(context.Background()); *c.FirewallDrops != 6 || *c.RxBytes != 7 {
			t.Errorf("%+v", c)
		}
	}
	if len(m.log) != started {
		t.Errorf("reading the counters started %v", m.log[started:])
	}
	a.looked = a.looked.Add(-countEvery)
	if c, _ = a.ReadCounters(context.Background()); *c.FirewallDrops != 9 {
		t.Errorf("an old number stays: %d", *c.FirewallDrops)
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
		m := newMac()
		m.silent = map[netip.Addr]bool{c.silent: true}
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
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

// When the person's own rules skip loopback, nothing can keep applications away
// from the resolver of this Mac. Whoever plans a connection has to know that
// before, and not when the guard is refused.
func TestHoldNeedsLoopback(t *testing.T) {
	for name, skip := range map[string]bool{"looked at": false, "skipped": true} {
		m := newMac()
		m.skipLo = skip
		for _, c := range newAdapter(Options{StateDir: t.TempDir()}, m).Capabilities(context.Background()).Items {
			if want := !skip || c.Name != "hold-until-verified" && c.Name != "strict-killswitch"; c.Name != "strict-killswitch" && c.Supported != want {
				t.Errorf("loopback is %s: %s supported %v, missing %v", name, c.Name, c.Supported, c.Requirements)
			}
			if skip && c.Name == "hold-until-verified" && !slices.Equal(c.Requirements, []string{"pf-on-loopback"}) {
				t.Errorf("missing %v", c.Requirements)
			}
		}
	}
}

// The service can end at any moment of a change. The next one has to recognise
// the guard, or it holds everything until a person decides, and nobody has
// touched anything.
func TestAGuardSurvivesTheDeathOfItsProcess(t *testing.T) {
	ctx, guard := context.Background(), platform.Resource{ID: resGuard, Kind: kinds[resGuard]}
	load := "pfctl -a " + anchor + " -f -"
	for _, before := range []string{"nothing", "a guard", "the note of an earlier day"} {
		for _, dies := range []struct {
			at    string
			after bool
		}{{load, false}, {load, true}, {"pfctl -s states", true}, {"pfctl -a " + anchor + " -s rules", true}} {
			name := fmt.Sprintf("%s, then it ends at %q, done %v", before, dies.at, dies.after)
			dir, m := t.TempDir(), newMac()
			guardIs := func(want string) {
				t.Helper()
				if got := newAdapter(Options{StateDir: dir}, m).inspect(ctx, guard); got != want {
					t.Errorf("%s: %s, want %s", name, got, want)
				}
			}
			set := func(port uint16) (killed bool) {
				t.Helper()
				defer func() {
					m.diesAt = ""
					if r := recover(); r != nil {
						if _, killed = r.(died); !killed {
							panic(r)
						}
					}
				}()
				p := testPlan()
				p.Tunnel.Endpoint = netip.AddrPortFrom(p.Tunnel.Endpoint.Addr(), port)
				if err := newAdapter(Options{StateDir: dir}, m).Guard(ctx, p, nil); err != nil {
					t.Fatal(err)
				}
				return false
			}
			if before != "nothing" {
				set(1001)
				guardIs(owned)
			}
			if before == "the note of an earlier day" {
				m.anchor = "" // PF forgets everything when the computer starts again
			}
			was := m.anchor
			m.diesAt, m.diesAfter = dies.at, dies.after
			if !set(1002) {
				t.Fatalf("%s: it did not end there, so this proves nothing", name)
			}
			if (m.anchor == was) != (dies.at == load && !dies.after) {
				t.Fatalf("%s: the rules are %q", name, m.anchor)
			}
			want := owned
			if m.anchor == "" {
				want = gone
			}
			guardIs(want)
			ours := m.anchor
			m.anchor += "pass out quick all\n"
			guardIs(changed)
			m.anchor = ours
			set(1003)
			guardIs(owned)
			m.anchor += "pass out quick all label \"" + labelPrefix + "other\"\n"
			guardIs(changed)
		}
	}
}

// PF can refuse new rules. Then the old ones stay and hold, and nobody has
// changed them.
func TestRefusedRulesLeaveTheOldGuard(t *testing.T) {
	ctx, dir, m, p := context.Background(), t.TempDir(), newMac(), testPlan()
	a := newAdapter(Options{StateDir: dir}, m)
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(err)
	}
	was, next := m.anchor, testPlan()
	next.Tunnel.Endpoint = netip.AddrPortFrom(next.Tunnel.Endpoint.Addr(), 1002)
	m.failOn = "pfctl -a " + anchor + " -f -"
	if a.Guard(ctx, next, nil) == nil || m.anchor != was {
		t.Fatal("the new rules were not refused, so this proves nothing")
	}
	m.failOn = ""
	if v, _ := a.Verify(ctx, p); v.Block.Status != "pass" {
		t.Errorf("the block says %s %s", v.Block.Status, v.Block.ReasonCode)
	}
	if a.repairGuard(ctx, false) {
		t.Error("it says that another program changed the guard")
	}
	guardIs := func(when, want string) {
		t.Helper()
		if got := newAdapter(Options{StateDir: dir}, m).inspect(ctx, platform.Resource{ID: resGuard, Kind: kinds[resGuard]}); got != want {
			t.Errorf("%s it is %s, want %s", when, got, want)
		}
	}
	m.anchor += "pass out quick all label \"" + labelPrefix + "other\"\n"
	guardIs("after a change by somebody else", changed)
	m.anchor = was
	// A command that ran out of time may have done its work all the same.
	m.failOn, m.failLate = "pfctl -a "+anchor+" -f -", true
	if a.Guard(ctx, next, nil) == nil || m.anchor == was {
		t.Fatal("the new rules were not taken, so this proves nothing")
	}
	m.failOn = ""
	guardIs("after a command that did not say what it did", owned)
}

// A half finished change is no guard to rely on. The same service sees that and
// sets it again.
func TestAHalfLoadedGuardIsSetAgain(t *testing.T) {
	ctx, m, p := context.Background(), newMac(), testPlan()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(err)
	}
	m.failOn = " states" // older connections may still go on
	if a.Guard(ctx, p, nil) == nil {
		t.Fatal("it did not end there, so this proves nothing")
	}
	m.failOn = ""
	if v, _ := a.Verify(ctx, p); v.Block.ReasonCode != reasonGuardChanged {
		t.Errorf("the block says %s %s", v.Block.Status, v.Block.ReasonCode)
	}
	if !a.repairGuard(ctx, false) {
		t.Error("nobody finishes it")
	}
	if v, _ := a.Verify(ctx, p); v.Block.Status != "pass" {
		t.Errorf("the block says %s %s", v.Block.Status, v.Block.ReasonCode)
	}
}

// Another program that changes our rules again and again would cost everybody
// their connections with every look.
func TestTheGuardIsNotSetAgainForEver(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		plan func(*platform.Plan)
		want int
	}{
		"the person decides":   {func(*platform.Plan) {}, repairTries},
		"everything is closed": {func(p *platform.Plan) { p.Hold = true }, 20},
	} {
		m, p := newMac(), testPlan()
		c.plan(&p)
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		if err := a.Guard(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
		n := 0
		for range 20 {
			m.anchor = "pass quick all label \"" + labelPrefix + "other\"\n"
			if a.repairGuard(ctx, false) {
				n++
			}
		}
		if n != c.want {
			t.Errorf("%s: set again %d times, want %d", name, n, c.want)
		}
		if !a.repairGuard(ctx, true) {
			t.Errorf("%s: an exception that has ended stays open", name)
		}
	}
}

func TestTheTimeBetweenRepairsGrows(t *testing.T) {
	r, began := repairs{}, time.Now()
	var at []time.Duration
	for d := time.Duration(0); d < 4*time.Hour; d += slowCheck {
		if r.may(began.Add(d)) {
			at = append(at, d)
		}
	}
	want := []time.Duration{0, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, 64 * time.Minute, 128 * time.Minute, 192 * time.Minute}
	if !slices.Equal(at, want) {
		t.Errorf("set again after %v, want %v", at, want)
	}
	// It has stayed for long enough, so the next time is a mishap again.
	late := began.Add(6 * time.Hour)
	for i := range repairTries {
		if !r.may(late.Add(time.Duration(i) * slowCheck)) {
			t.Errorf("after a quiet time the repair %d has to wait", i+1)
		}
	}
	if r.may(late.Add(repairTries * slowCheck)) {
		t.Error("the fourth does not wait")
	}
}

// A full disk keeps the note about the rules from being written. The rules are
// loaded all the same, and a change by somebody else is still noticed.
func TestGuardWithoutItsNote(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	m := newMac()
	a := newAdapter(Options{StateDir: dir}, m)
	if err := os.MkdirAll(filepath.Join(dir, digestFile, "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if a.write(digestFile, "x") == nil {
		t.Fatal("the note can be written, so this proves nothing")
	}
	p := testPlan()
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatalf("the rules are loaded, and it says %v", err)
	}
	if v, _ := a.Verify(ctx, p); v.Block.Status != "pass" {
		t.Errorf("the block says %s %s", v.Block.Status, v.Block.ReasonCode)
	}
	m.anchor += "pass out quick all label \"" + labelPrefix + "other\"\n"
	if v, _ := a.Verify(ctx, p); v.Block.ReasonCode != reasonGuardChanged {
		t.Errorf("after a change by somebody else: %s %s", v.Block.Status, v.Block.ReasonCode)
	}
}

// macOS takes a closed link away a moment later. Whoever connects again at once
// must not be told that the name belongs to another program.
func TestConnectAgainAtOnce(t *testing.T) {
	m := newMac()
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	j := journal{}
	connect(t, a, testPlan(), j)
	m.lingers = 5
	if _, err := a.Restore(context.Background(), j.list(), false, j); err != nil {
		t.Fatal(err)
	}
	if len(j) != 0 || m.lingers != 0 {
		t.Errorf("it says that all is undone while the link is still there: %v, %d", j, m.lingers)
	}
	if v := connect(t, a, testPlan(), j); v.Tunnel.Status != "pass" {
		t.Errorf("connected again: %+v", v.Tunnel)
	}
}

// offMac is a Mac on which another program turned PF off, or loaded main rules
// that do not ask the anchors of Apple. macOS says nothing about either.
type offMac struct {
	*mac
	off bool
}

func (m *offMac) run(ctx context.Context, stdin, tool string, args ...string) (string, error) {
	cmd := strings.Join(args, " ")
	switch {
	case tool == pfctl && cmd == "-s info" && m.off:
		return "Status: Disabled\n", nil
	case strings.Contains(cmd, "pfctl -E"):
		m.off = false
	}
	return m.mac.run(ctx, stdin, tool, args...)
}

func (m *offMac) probe(i int, v6 bool) error {
	if m.off || mainEvaluates(m.mainRules) != nil {
		return nil // the packet leaves
	}
	return m.mac.probe(i, v6)
}

func TestGuardThatIsNotAsked(t *testing.T) {
	for name, c := range map[string]struct {
		spoil   func(m *offMac)
		repairs bool
	}{
		"PF was turned off":       {func(m *offMac) { m.off = true }, true},
		"other main rules loaded": {func(m *offMac) { m.mainRules = "pass all\n" }, false}, // they belong to somebody else
	} {
		t.Run(name, func(t *testing.T) {
			m := &offMac{mac: newMac()}
			a := newAdapter(Options{StateDir: t.TempDir()}, m)
			p := testPlan()
			p.Tunnel.Addresses = []netip.Prefix{netip.MustParsePrefix("10.9.0.2/32")}
			if v := connect(t, a, p, journal{}); v.Block.Status != "pass" || v.EgressV6.Status != "unsupported" {
				t.Fatalf("block %+v, IPv6 %+v", v.Block, v.EgressV6)
			}
			if a.repairGuard(context.Background(), false) {
				t.Error("it repairs what works")
			}
			c.spoil(m)
			// This exit does not carry IPv6. Only PF keeps it from leaving.
			if v, _ := a.Verify(context.Background(), p); v.Block.Status != "fail" || v.EgressV6.Status != "fail" || v.EgressV6.ReasonCode != v.Block.ReasonCode {
				t.Errorf("block %+v, IPv6 %+v", v.Block, v.EgressV6)
			}
			if got := a.repairGuard(context.Background(), false); got != c.repairs {
				t.Errorf("repaired %v", got)
			}
			if v, _ := a.Verify(context.Background(), p); (v.Block.Status == "pass") != c.repairs {
				t.Errorf("after the look block is %+v", v.Block)
			}
		})
	}
}

// An older connection of another program goes around PF in both families alike,
// and the check of the guard says so. The family that the exit does not carry is
// still closed for everything new. Without the guard it is not, and that has to
// be said.
func TestAnOlderConnectionDoesNotOpenTheOtherFamily(t *testing.T) {
	p := testPlan()
	p.Tunnel.Addresses, p.Tunnel.AllowedIPs = p.Tunnel.Addresses[:1], p.Tunnel.AllowedIPs[:1]
	m := newMac()
	m.others = 1 << 30 // another program keeps a connection past PF
	a := newAdapter(Options{StateDir: t.TempDir()}, m)
	a.patience = patience{settle: time.Millisecond, closing: 20 * time.Millisecond, names: 20 * time.Millisecond, pause: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := a.Observe(ctx); err != nil { // the start of the service looks for them
		t.Fatal(err)
	}
	cancel()
	v := connect(t, a, p, journal{})
	if got := v.Block.Status + " " + v.Block.ReasonCode; got != "unknown "+reasonOldWays {
		t.Errorf("guard: %s", got)
	}
	if got := v.EgressV6.Status + " " + v.EgressV6.ReasonCode; got != "unsupported "+reasonFamilyBlocked {
		t.Errorf("IPv6, which the exit does not carry: %s", got)
	}
	m.anchor = "" // somebody took the guard away
	v, err := a.Verify(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if v.Block.Status != "fail" || v.EgressV6.Status != "fail" {
		t.Errorf("without the guard: %+v, IPv6 %+v", v.Block, v.EgressV6)
	}
}
