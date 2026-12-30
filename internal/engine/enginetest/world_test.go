package enginetest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/curve25519"

	lists "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/advice"
	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/dns/relay"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/pathsize"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/speed"
)

const (
	ann = "1000"
	bob = "1001"
)

// world is one computer with one agent. Time in it is not real.
type world struct {
	t       *testing.T
	dir     string
	os      *fakeOS
	dns     *fakeDNS
	secrets *fakeSecrets
	reg     *schema.Registry
	born    time.Time
	boot    string

	mu        sync.Mutex
	asleep    time.Duration // time the computer slept, which timers do not see
	address   map[bool]netip.Addr
	addrErr   error
	asked     int             // questions to the address service
	away      map[string]bool // accounts without a session on this computer
	unsaid    bool            // the system does not say who has one
	probeErr  error
	told      func(question string, v verdict) // hears every answer the agent gets
	heard     func(who, what string, b []byte) // hears everything the agent sends
	lookup    map[string][]netip.Addr
	handshake func(ctx context.Context, at netip.AddrPort) (time.Duration, error)
	model     func(ctx context.Context) (string, error) // on this computer
	managed   *contracts.Profile
	prompts   []string // what it was asked
	measured  []string
	download  func(s filters.Source, etag string) (*filters.List, error)
	lists     fs.FS // of the package, when a test has its own

	pages   int
	modules []agentapi.Module
	measure func(ctx context.Context, report func(speed.Progress)) (speed.Numbers, error)
	servers []speed.Server // that were asked to measure
	path    func(ctx context.Context, at netip.Addr, own []netip.Prefix) (pathsize.Result, error)
	archive engine.SpeedArchive
	tunnels agentapi.TunnelSource
	eng     *engine.Engine
	srv     *ipc.Server
	line    *pipes
	served  chan struct{}

	addrSlow map[bool]time.Duration // how much longer the answer for one family takes
}

// contract is read once. That takes longer than many a test.
var contract = sync.OnceValues(schema.Load)

// in runs a test inside a bubble with its own clock.
func in(t *testing.T, f func(w *world)) {
	t.Helper()
	dir := t.TempDir()
	reg, err := contract()
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		w := &world{t: t, dir: dir, os: newOS(""), dns: newDNS(), secrets: &fakeSecrets{m: map[string][]byte{}, state: "ready"}, reg: reg, born: time.Now(), boot: "boot-1",
			address: map[bool]netip.Addr{true: addr("198.51.100.7")}, lookup: map[string][]netip.Addr{}}
		defer func() {
			if w.eng != nil {
				w.stop()
			}
		}()
		f(w)
	})
}

func (w *world) mono() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Since(w.born) + w.asleep
}

func (w *world) options() engine.Options {
	shipped := w.lists
	if shipped == nil {
		shipped = lists.Files
	}
	return engine.Options{
		Adapter: w.os, Secrets: w.secrets, Resolver: w.dns, Lists: shipped, Dir: w.dir, MaxPages: w.pages, Version: "0.0.0", Platform: "linux-x64", Boot: w.boot, Mono: w.mono,
		SignedIn: func(_ context.Context, uid string) (in, known bool) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return !w.unsaid && !w.away[uid], !w.unsaid
		},
		Users: []string{ann, bob}, Modules: w.modules, Tunnels: w.tunnels, Managed: w.managed,
		Download: func(_ context.Context, s filters.Source, etag string, _ time.Time) (*filters.List, error) {
			if w.download == nil {
				return nil, &filters.Error{Reason: filters.ReasonUnreachable}
			}
			return w.download(s, etag)
		},
		Address: func(ctx context.Context, _ string, v4 bool, names []netip.Addr) (netip.Addr, error) {
			w.mu.Lock()
			w.asked++
			a, err, slow := w.address[v4], w.addrErr, w.addrSlow[v4]
			w.mu.Unlock()
			select {
			case <-time.After(40*time.Millisecond + slow):
			case <-ctx.Done():
				return netip.Addr{}, ctx.Err()
			}
			if err == nil && !a.IsValid() {
				err = errors.New("no answer")
			}
			// While applications wait, so does the program of the system that looks up
			// names. Then only who asks the servers of the connection gets an answer.
			if w.os.holds() && !w.answersHeld(names) {
				err = errors.New("no such host")
			}
			w.tell(map[bool]string{true: "address", false: "address6"}[v4], aboutAddress(a, err))
			return a, err
		},
		Lookup: func(ctx context.Context, host string, names []netip.Addr) ([]netip.Addr, error) {
			if len(names) > 0 && !w.answersHeld(names) {
				<-ctx.Done() // nobody is there who could answer
				return nil, ctx.Err()
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			// The system asks like an application, so a guard that is closed stops it.
			// The servers behind a held tunnel answer only who asks them directly.
			if a := w.lookup[host]; a != nil && (w.os.now() != "closed" || w.answersHeld(names)) {
				return a, nil
			}
			return nil, errors.New("no such host")
		},
		Probe: func(context.Context, netip.Addr) error {
			w.mu.Lock()
			err := w.probeErr
			w.mu.Unlock()
			w.tell("names", aboutNames(err))
			return err
		},
		Handshake: func(ctx context.Context, _ exits.Spec, at netip.AddrPort) (time.Duration, error) {
			w.mu.Lock()
			w.measured = append(w.measured, at.String())
			f := w.handshake
			w.mu.Unlock()
			if f == nil {
				return 20 * time.Millisecond, nil
			}
			return f(ctx, at)
		},
		PathSize:     w.path,
		SpeedArchive: func() engine.SpeedArchive { return w.archive },
		Speed: func(ctx context.Context, s speed.Server, report func(speed.Progress)) (speed.Numbers, error) {
			w.mu.Lock()
			w.servers = append(w.servers, s)
			f := w.measure
			w.mu.Unlock()
			if f == nil {
				return speed.Numbers{}, speed.ErrServer
			}
			return f(ctx, report)
		},
		Complete: func(ctx context.Context, url, model string, q []advice.Message) (string, error) {
			w.mu.Lock()
			w.prompts = append(w.prompts, url+" "+model+"\n"+q[0].Content+"\n"+q[1].Content)
			f := w.model
			w.mu.Unlock()
			if f == nil {
				return "", advice.ErrUnreachable
			}
			return f(ctx)
		},
	}
}

func (w *world) tell(question string, v verdict) {
	w.mu.Lock()
	f := w.told
	w.mu.Unlock()
	if f != nil {
		f(question, v)
	}
}

func (w *world) start() {
	w.t.Helper()
	w.os.set(func(o *fakeOS) { o.newest = 0 })
	w.os.told, w.dns.told = w.tell, w.tell
	e, err := engine.Open(w.options())
	if err != nil {
		w.t.Fatal(err)
	}
	w.line = &pipes{in: make(chan net.Conn), done: make(chan struct{})}
	w.eng, w.srv, w.served = e, ipc.NewServer(w.line, e.Hub(), e), make(chan struct{})
	if err := w.srv.Listen(); err != nil {
		w.t.Fatal(err)
	}
	go func() { w.srv.Serve(); close(w.served) }()
	if err := e.Start(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) stop() {
	w.srv.Close()
	<-w.served
	if err := w.eng.Close(); err != nil {
		w.t.Error(err)
	}
	w.eng = nil
}

// crash ends the agent the way a killed process ends: nothing it would still
// have written gets to the disk. The files of this moment are what is left.
func (w *world) crash() {
	w.t.Helper()
	left := w.t.TempDir()
	err := filepath.WalkDir(w.dir, func(from string, d fs.DirEntry, err error) error {
		to := filepath.Join(left, strings.TrimPrefix(from, w.dir))
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return os.MkdirAll(to, 0o700)
		case strings.HasSuffix(from, "-shm"):
			// Memory that the programs with the database open share. It does not
			// outlive them, and Windows lets nobody else read it.
			return nil
		}
		b, err := os.ReadFile(from)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // it was about to take the place of another one, and has just done so
		}
		if err == nil {
			err = os.WriteFile(to, b, 0o600)
		}
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	w.stop()
	w.dir = left
	w.start()
}

func (w *world) restart() { w.t.Helper(); w.stop(); w.start() }

// reboot starts the computer again. A guard that was made to last comes back,
// everything else is gone.
func (w *world) reboot() {
	w.t.Helper()
	if w.eng != nil {
		w.stop()
	}
	w.os.set((*fakeOS).startAgain)
	w.boot = "boot-2"
	w.start()
}

// sleep is standby: the running time goes on, timers stand still.
func (w *world) sleep(d time.Duration) {
	w.mu.Lock()
	w.asleep += d
	w.mu.Unlock()
}

// pipes is a transport without an operating system.
type pipes struct {
	in   chan net.Conn
	done chan struct{}
	once sync.Once
}

type named struct {
	net.Conn
	who agentapi.Caller
}

func (p *pipes) Listen() (net.Listener, error) { return p, nil }
func (p *pipes) Peer(c net.Conn) (agentapi.Caller, error) {
	return c.(named).who, nil
}
func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.in:
		return c, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p *pipes) Close() error   { p.once.Do(func() { close(p.done) }); return nil }
func (p *pipes) Addr() net.Addr { return &net.UnixAddr{Name: "test", Net: "unix"} }

// app is one connected desktop app. It checks every answer and every event
// against the contract, so each test is a contract test as well.
type app struct {
	w   *world
	who string
	c   *ipc.Client
	mu  sync.Mutex
	evs []contracts.StreamEvent
	now string // the state it was told last, once it watches
	key int
	rev *int64 // instead of the current revision
}

func (w *world) app(uid string) *app {
	w.t.Helper()
	here, there := net.Pipe()
	w.line.in <- named{there, agentapi.Caller{UID: uid, PID: 1, Root: uid == "0"}}
	return w.talk(here, uid)
}

func (w *world) talk(c net.Conn, who string) *app {
	a := &app{w: w, who: who, c: ipc.NewClient(c)}
	w.t.Cleanup(func() { a.c.Close() })
	go func() {
		last := int64(0)
		for ev := range a.c.Events {
			if d := w.reg.Events[ev.Event]; d == nil {
				w.t.Errorf("undeclared event %s", ev.Event)
			} else if err := d.Data.ValidateJSON(ev.Data); err != nil {
				w.t.Errorf("event %s: %v in %s", ev.Event, err, ev.Data)
			}
			if ev.Sequence <= last {
				w.t.Errorf("event %d after %d", ev.Sequence, last)
			}
			last = ev.Sequence
			a.hears("event "+ev.Event, ev.Data)
			var s contracts.Snapshot
			if ev.Event == "connection.state" {
				_ = json.Unmarshal(ev.Data, &s)
			}
			a.mu.Lock()
			if s.State != "" {
				a.now = say(s)
			}
			a.evs = append(a.evs, ev)
			a.mu.Unlock()
		}
	}()
	return a
}

func (a *app) send(cmd string, payload any, key string, base *int64) contracts.ResponseFrame {
	a.w.t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		a.w.t.Fatal(err)
	}
	f, err := a.c.Do(context.Background(), contracts.Envelope{Command: cmd, Payload: b, IdempotencyKey: key, ExpectedRevision: base})
	if err != nil {
		a.w.t.Fatalf("%s: %v", cmd, err)
	}
	a.hears("answer "+cmd, f.Result)
	if f.Error == nil {
		if err := a.w.reg.Commands[cmd].Response.ValidateJSON(f.Result); err != nil {
			a.w.t.Errorf("answer to %s: %v in %s", cmd, err, f.Result)
		}
	} else if b, _ := json.Marshal(f.Error); true {
		a.hears("error of "+cmd, b)
		if err := a.w.reg.Files["error.schema.json"].ValidateJSON(b); err != nil {
			a.w.t.Errorf("error of %s: %v in %s", cmd, err, b)
		}
	}
	return f
}

func (a *app) hears(what string, b []byte) {
	a.w.mu.Lock()
	f := a.w.heard
	a.w.mu.Unlock()
	if f != nil {
		f(a.who, what, b)
	}
}

// try sends a request the way the app does.
func (a *app) try(cmd string, payload any) contracts.ResponseFrame {
	a.w.t.Helper()
	if a.w.reg.Commands[cmd].Kind == "read" {
		return a.send(cmd, payload, "", nil)
	}
	base := a.rev
	if base == nil {
		r := a.send("core.snapshot", map[string]any{}, "", nil).Revision
		base = &r
	}
	a.key++
	return a.send(cmd, payload, fmt.Sprintf("key-%p-%06d", a, a.key), base)
}

// ask expects that it works.
func (a *app) ask(cmd string, payload any) map[string]any {
	a.w.t.Helper()
	f := a.try(cmd, payload)
	if f.Error != nil {
		b, _ := json.Marshal(f.Error)
		a.w.t.Fatalf("%s: %s", cmd, b)
	}
	var m map[string]any
	if err := json.Unmarshal(f.Result, &m); err != nil {
		a.w.t.Fatal(err)
	}
	return m
}

// refused expects an error code, and a detail when one is given.
func (a *app) refused(cmd string, payload any, code string, detail ...string) *contracts.ApiError {
	a.w.t.Helper()
	f := a.try(cmd, payload)
	if f.Error == nil || f.Error.ReasonCode != code {
		b, _ := json.Marshal(f)
		a.w.t.Fatalf("%s should fail with %s: %s", cmd, code, b)
	}
	b, _ := json.Marshal(f.Error.SafeParams)
	for _, d := range detail {
		if !strings.Contains(string(b), d) {
			a.w.t.Fatalf("%s: %s does not say %s", cmd, b, d)
		}
	}
	return f.Error
}

func (a *app) snap() contracts.Snapshot {
	a.w.t.Helper()
	var s contracts.Snapshot
	f := a.send("core.snapshot", map[string]any{}, "", nil)
	if err := json.Unmarshal(f.Result, &s); err != nil {
		a.w.t.Fatal(err)
	}
	return s
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

// told is the state the app shows, from the events it got.
func (a *app) told() string { a.mu.Lock(); defer a.mu.Unlock(); return a.now }

func (a *app) watch(visible bool) {
	a.w.t.Helper()
	f := a.send("core.snapshot", map[string]any{"subscribe": true, "visible": visible}, "", nil)
	var s contracts.Snapshot
	if err := json.Unmarshal(f.Result, &s); err != nil {
		a.w.t.Fatal(err)
	}
	a.mu.Lock()
	a.now = orElse(a.now, say(s))
	a.mu.Unlock()
}

func say(s contracts.Snapshot) string {
	r := s.State
	if s.ReasonCode != nil {
		r += " " + *s.ReasonCode
	}
	return r
}

// until waits for a state, as "STATE" or "STATE REASON".
func (a *app) until(want string) contracts.Snapshot {
	a.w.t.Helper()
	return a.within(2*time.Minute, want)
}

func (a *app) within(d time.Duration, want string) contracts.Snapshot {
	a.w.t.Helper()
	for end, n := time.Now().Add(d), time.Duration(0); ; n, _ = n+1, nap(n) {
		s := a.snap()
		if say(s) == want {
			return s
		}
		if time.Now().After(end) {
			b, _ := json.MarshalIndent(s, "", " ")
			a.w.t.Fatalf("%s instead of %s\n%s\ncalls %v\nflow %q", say(s), want, b, tail(a.w.os.calls, 30), a.w.os.flows())
		}
	}
}

// nap waits a little longer every time.
func nap(n time.Duration) error {
	time.Sleep(min(5+n*n/4, 250) * time.Millisecond)
	return nil
}

func tail[T any](s []T, n int) []T { return s[max(0, len(s)-n):] }

// states lists what the app was told, without repetitions.
func (a *app) states() []string {
	synctest.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, ev := range a.evs {
		if ev.Event == "connection.state" {
			var s contracts.Snapshot
			_ = json.Unmarshal(ev.Data, &s)
			if x := say(s); len(out) == 0 || out[len(out)-1] != x {
				out = append(out, x)
			}
		}
	}
	return out
}

func (a *app) events(name string) (out []json.RawMessage) {
	synctest.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ev := range a.evs {
		if ev.Event == name {
			out = append(out, ev.Data)
		}
	}
	return out
}

// op waits for the end of an operation.
func (a *app) op(started map[string]any) contracts.Operation {
	a.w.t.Helper()
	id, _ := started["operationId"].(string)
	if id == "" { // some commands answer with the operation itself
		if o, ok := started["operation"].(map[string]any); ok {
			id, _ = o["operationId"].(string)
		}
	}
	for end, n := time.Now().Add(5*time.Minute), time.Duration(0); ; n, _ = n+1, nap(n) {
		b, _ := json.Marshal(a.ask("operations.get", map[string]any{"operationId": id}))
		var o contracts.Operation
		_ = json.Unmarshal(b, &o)
		if o.Result != "pending" {
			return o
		}
		if time.Now().After(end) {
			a.w.t.Fatalf("operation does not end: %s", b)
		}
	}
}

func into(t *testing.T, from, to any) {
	t.Helper()
	b, err := json.Marshal(from)
	if err == nil {
		err = json.Unmarshal(b, to)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func key() (private, public string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	p, err := curve25519.X25519(b, curve25519.Basepoint)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b), base64.StdEncoding.EncodeToString(p)
}

func wg(endpoint, more string) string { return wgWith(endpoint, "10.7.0.1", more) }

func wgNames(endpoint, names string) string { return wgWith(endpoint, names, "") }

func wgWith(endpoint, names, more string) string {
	private, _ := key()
	_, server := key()
	return "[Interface]\nPrivateKey = " + private + "\nAddress = 10.7.0.2/32\nDNS = " + names + "\n" + more + "[Peer]\nPublicKey = " + server + "\nEndpoint = " + endpoint + "\nAllowedIPs = 0.0.0.0/0\nPersistentKeepalive = 25\n"
}

func (a *app) addExit(label, endpoint string) string {
	a.w.t.Helper()
	return a.addExitWith(label, wg(endpoint, ""))
}

func (a *app) addExitWith(label, config string) string {
	a.w.t.Helper()
	time.Sleep(time.Second) // the oldest one is the first choice
	d := a.ask("exits.inspect", map[string]any{"format": "wireguard", "content": config})
	x := a.ask("exits.save", map[string]any{"handle": d["handle"], "label": label, "locationId": nil, "locationKind": "unknown", "costNote": nil})
	return x["exitId"].(string)
}

type set map[string]any

func (a *app) addProfile(id string, change set) string {
	a.w.t.Helper()
	p := profile(id, change)
	a.ask("profiles.save", set{"profile": p})
	return id
}

func profile(id string, change set) set {
	p := set{"profileId": id, "displayName": "Profile " + id, "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": "manual", "preferredExitId": nil, "allowedExitIds": []string{},
		"lanAccess": false, "preset": "none", "revision": 0, "autoConnect": set{"onLogin": false, "onUntrustedWifi": false, "trustedNetworkIds": []string{}, "onlyOnAcPower": false}}
	for k, v := range change {
		p[k] = v
	}
	return p
}

// ready is a started agent with an app, one exit and one profile.
func (w *world) ready(change set) (*app, string) {
	w.t.Helper()
	w.start()
	a := w.app(ann)
	a.watch(true)
	x := a.addExit("Athens", "203.0.113.1:51820")
	a.addProfile("p1", change)
	return a, x
}

// holds reports whether only the agent may use the tunnel.
func (o *fakeOS) holds() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.c.Guard != nil && o.c.Guard.Hold
}

// answersHeld reports whether these name servers can be reached while
// applications wait: they have to be those of the held tunnel.
func (w *world) answersHeld(names []netip.Addr) bool {
	w.os.mu.Lock()
	defer w.os.mu.Unlock()
	return w.os.c.Guard != nil && w.os.c.Guard.Hold && len(names) > 0 && slices.Contains(w.os.c.DNS, names[0].String())
}

func (a *app) connect(profileID string) contracts.Operation {
	a.w.t.Helper()
	return a.op(a.ask("connection.connect", set{"profileId": profileID}))
}

func (a *app) wantOp(o contracts.Operation, result, reason string) {
	a.w.t.Helper()
	got := ""
	if o.ReasonCode != nil {
		got = *o.ReasonCode
	}
	if o.Result != result || got != reason {
		a.w.t.Fatalf("operation %s ended with %q %q instead of %q %q", o.Type, o.Result, got, result, reason)
	}
}

// fakeDNS stands in for the resolver. Its decisions are the real ones.
type fakeDNS struct {
	mu       sync.Mutex
	running  bool
	provider string
	policy   *dns.Policy
	fresh    int
	startErr error
	checkErr error
	rulesErr error
	portErr  error
	reserved bool // the port is ours
	program  resolver.Program
	changed  chan struct{}
	told     func(question string, v verdict)
}

func newDNS() *fakeDNS {
	return &fakeDNS{changed: make(chan struct{}, 1), program: resolver.Program{State: resolver.ProgramReady, Bundled: true, Version: "1.26.3"}}
}

func (d *fakeDNS) set(f func(d *fakeDNS)) { d.mu.Lock(); f(d); d.mu.Unlock() }

func (d *fakeDNS) Start(_ context.Context, p resolver.Provider, fresh bool) error {
	time.Sleep(15 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.startErr != nil {
		return d.startErr
	}
	if fresh || !d.running {
		d.fresh++
	}
	d.running, d.provider = true, p.ID
	return nil
}

func (d *fakeDNS) SetRules(_ context.Context, l map[string]*dns.Index, ex []dns.Exception) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rulesErr != nil {
		return d.rulesErr
	}
	d.policy = dns.NewPolicy(l, ex)
	return nil
}

func (d *fakeDNS) Check(context.Context) error {
	d.mu.Lock()
	err := d.checkErr
	if !d.running {
		err = resolver.ErrNotRunning
	}
	d.mu.Unlock()
	if d.told != nil {
		d.told("names", aboutNames(err))
	}
	return err
}
func (d *fakeDNS) CheckFilter(context.Context) error { return nil }
func (d *fakeDNS) Totals(context.Context) (relay.Totals, bool) {
	return relay.Totals{Queries: 10, Blocked: map[string]uint64{"ads": 2, "malware": 1}}, true
}
func (d *fakeDNS) Reserve() ([]netip.AddrPort, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.portErr != nil {
		return nil, d.portErr
	}
	d.reserved = true
	return []netip.AddrPort{netip.MustParseAddrPort("127.0.0.53:53")}, nil
}
func (d *fakeDNS) Running() bool             { d.mu.Lock(); defer d.mu.Unlock(); return d.running }
func (d *fakeDNS) Program() resolver.Program { d.mu.Lock(); defer d.mu.Unlock(); return d.program }
func (d *fakeDNS) Changed() <-chan struct{}  { return d.changed }
func (d *fakeDNS) Stop()                     { d.mu.Lock(); d.running, d.reserved = false, false; d.mu.Unlock() }

// dnsNow is a copy of what the resolver does at one moment.
type dnsNow struct {
	provider string
	fresh    int
	reserved bool
}

func (d *fakeDNS) now() dnsNow {
	d.mu.Lock()
	defer d.mu.Unlock()
	return dnsNow{d.provider, d.fresh, d.reserved}
}

func (d *fakeDNS) blocks(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.policy.Decide(dns.AppendKey(nil, name), time.Now()).Blocked
}

// fakeSecrets keeps values in memory.
type fakeSecrets struct {
	mu    sync.Mutex
	m     map[string][]byte
	n     int
	state string
	fail  error
	slow  time.Duration // a store that asks somebody first
}

func (s *fakeSecrets) State() string { s.mu.Lock(); defer s.mu.Unlock(); return s.state }
func (s *fakeSecrets) Put(_ context.Context, kind string, b []byte) (string, error) {
	s.mu.Lock()
	slow := s.slow
	s.mu.Unlock()
	time.Sleep(slow)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != "ready" || s.fail != nil {
		return "", errors.Join(errors.New("the store does not work"), s.fail)
	}
	s.n++
	ref := kind + "-" + strconv.Itoa(s.n)
	s.m[ref] = slices.Clone(b)
	return ref, nil
}
func (s *fakeSecrets) Get(_ context.Context, ref string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[ref]
	if !ok || s.state != "ready" {
		return nil, errors.New("no such secret")
	}
	return slices.Clone(b), nil
}
func (s *fakeSecrets) Delete(_ context.Context, ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, ref)
	return nil
}
func (s *fakeSecrets) List(context.Context) (out []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for r := range s.m {
		out = append(out, r)
	}
	return out, nil
}
func (s *fakeSecrets) len() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.m) }

// limitDisk leaves only a little room for the database.
func (w *world) limitDisk() *app {
	w.t.Helper()
	w.stop()
	st, err := os.Stat(w.file(engine.DatabaseFile))
	if err != nil {
		w.t.Fatal(err)
	}
	w.pages = int(st.Size()/4096) + 6
	w.start()
	return w.app(ann)
}

func (w *world) dirs(name string) (out []string) {
	es, _ := os.ReadDir(w.file(name))
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// sample is an event of the kind the contract gives as an example.
func (w *world) sample(event string) []byte {
	w.t.Helper()
	b, err := os.ReadFile("../../../packages/contracts/v1/commands.json")
	var all struct {
		Events []struct {
			Name    string          `json:"event"`
			Example json.RawMessage `json:"example"`
		} `json:"events"`
	}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	for _, ev := range all.Events {
		if ev.Name == event {
			return ev.Example
		}
	}
	w.t.Fatal("no example of " + event)
	return nil
}

func (w *world) file(name string) string { return filepath.Join(w.dir, name) }
