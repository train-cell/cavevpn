package gatewayclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/gatewaydaemon"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const password = "only for this test"

// vault is a secret store in memory that shows what was kept.
type vault struct {
	mu     sync.Mutex
	m      map[string][]byte
	n      int
	locked bool
}

func (v *vault) State() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.locked {
		return "locked"
	}
	return "ready"
}
func (v *vault) Put(_ context.Context, kind string, b []byte) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.locked {
		return "", errors.New("locked")
	}
	v.n++
	ref := fmt.Sprintf("%s-%d", kind, v.n)
	v.m[ref] = bytes.Clone(b)
	return ref, nil
}
func (v *vault) Get(_ context.Context, ref string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if b, ok := v.m[ref]; ok && !v.locked {
		return bytes.Clone(b), nil
	}
	return nil, errors.New("not there")
}
func (v *vault) Delete(_ context.Context, ref string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, ref)
	return nil
}
func (v *vault) size() int { v.mu.Lock(); defer v.mu.Unlock(); return len(v.m) }

// engine is the host of the module.
type engine struct {
	dir    string
	mu     sync.Mutex
	snap   contracts.Snapshot
	events []string
	drafts map[string]string
	add    time.Duration

	rechecks int
}

var began = time.Now()

func (e *engine) Snapshot() contracts.Snapshot { e.mu.Lock(); defer e.mu.Unlock(); return e.snap }
func (e *engine) Publish(name string, _ any) {
	e.mu.Lock()
	e.events = append(e.events, name)
	e.mu.Unlock()
}
func (e *engine) Preferences() contracts.Preferences { return contracts.Preferences{} }
func (e *engine) Now() time.Time                     { e.mu.Lock(); defer e.mu.Unlock(); return time.Now().Add(e.add) }
func (e *engine) Mono() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return time.Since(began) + e.add
}
func (e *engine) Recheck()              { e.mu.Lock(); defer e.mu.Unlock(); e.rechecks++ }
func (e *engine) later(d time.Duration) { e.mu.Lock(); defer e.mu.Unlock(); e.add += d }
func (e *engine) says(state, desired, block string) contracts.Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.snap.State, e.snap.Desired, e.snap.Checks.Block = state, desired, block
	return e.snap
}
func (e *engine) DataDir() string { return e.dir }
func (e *engine) Draft(h, format string, consume bool) ([]byte, *agentapi.Error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, ok := e.drafts[h]
	if !ok || format != "gateway-invite" {
		return nil, agentapi.Fail("NOT_FOUND")
	}
	if consume {
		delete(e.drafts, h)
	}
	return []byte(s), nil
}
func (e *engine) RunOperation(string, func(context.Context, func(string)) *agentapi.Error) (contracts.Operation, *agentapi.Error) {
	panic("not used")
}

// inner is the gateway's side of the tunnel: WireGuard for real, and the
// daemon's datagram service behind it.
type inner struct {
	w     *wire
	d     *device.Device
	port  uint16
	at    netip.AddrPort
	reads chan pair
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	drop  int // answers to lose
}
type pair struct {
	b    []byte
	from netip.AddrPort
}

func (i *inner) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case p := <-i.reads:
		return copy(b, p.b), net.UDPAddrFromAddrPort(p.from), nil
	case <-i.done:
		return 0, nil, net.ErrClosed
	}
}
func (i *inner) WriteTo(b []byte, to net.Addr) (int, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.drop > 0 {
		i.drop--
		return len(b), nil
	}
	i.w.out <- datagram(i.at, netip.MustParseAddrPort(to.String()), b)
	return len(b), nil
}
func (i *inner) Close() error                     { i.once.Do(func() { close(i.done) }); return nil }
func (i *inner) LocalAddr() net.Addr              { return net.UDPAddrFromAddrPort(i.at) }
func (i *inner) SetDeadline(time.Time) error      { return nil }
func (i *inner) SetReadDeadline(time.Time) error  { return nil }
func (i *inner) SetWriteDeadline(time.Time) error { return nil }

func newInner(t testing.TB, private []byte, at netip.AddrPort) *inner {
	i := &inner{w: newWire(), at: at, reads: make(chan pair, 16), done: make(chan struct{})}
	i.d = device.NewDevice(i.w, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	if err := i.d.IpcSet("private_key=" + hex.EncodeToString(private) + "\nlisten_port=0\n"); err != nil {
		t.Fatal(err)
	}
	if err := i.d.Up(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(i.d.Close)
	s, err := i.d.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscan(regexp.MustCompile(`listen_port=(\d+)`).FindStringSubmatch(s)[1], &i.port); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			select {
			case p := <-i.w.in:
				if len(p) < 28 || p[9] != 17 {
					continue
				}
				from, _ := netip.AddrFromSlice(p[12:16])
				port := uint16(p[20])<<8 | uint16(p[21])
				if b, ok := payload(p, netip.AddrPortFrom(from, port), i.at); ok {
					i.reads <- pair{bytes.Clone(b), netip.AddrPortFrom(from, port)}
				}
			case <-i.done:
				return
			}
		}
	}()
	return i
}

// admit does what the kernel of a gateway does after the owner approved.
func (i *inner) admit(t testing.TB, key string, a netip.Addr) {
	t.Helper()
	raw, _ := base64.StdEncoding.DecodeString(key)
	if err := i.d.IpcSet("public_key=" + hex.EncodeToString(raw) + "\nallowed_ip=" + a.String() + "/32\n"); err != nil {
		t.Fatal(err)
	}
}

type world struct {
	t     testing.TB
	h     *nettest.Helper
	in    *inner
	m     *Module
	e     *engine
	v     *vault
	sock  string
	base  string
	tls   string
	stopM func()
}

func start(t testing.TB) *world {
	t.Helper()
	w := &world{t: t, h: nettest.StartFor(t), v: &vault{m: map[string][]byte{}}, e: &engine{dir: t.TempDir(), drafts: map[string]string{}}}
	host := nettest.Host()
	w.in = newInner(t, w.h.Kernel.Private(), netip.AddrPortFrom(host.Gateway4(), netstate.SelfPort))
	filters := t.TempDir()
	for _, c := range netstate.Categories {
		if err := os.WriteFile(filepath.Join(filters, netstate.ZoneFile(c)), []byte(netstate.FilterZone(c, []string{c + ".example.com"})), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := gatewaydaemon.New(t.Context(), gatewaydaemon.Options{Dir: t.TempDir(), Filters: filters, Version: "test", Host: host, Helper: w.h.Client, Panel: fstest.MapFS{}})
	if err != nil {
		t.Fatal(err)
	}
	listen := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	dir, err := os.MkdirTemp("", "gc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	w.sock = filepath.Join(dir, "c")
	console, err := net.Listen("unix", w.sock)
	if err != nil {
		t.Fatal(err)
	}
	browser, desktop := listen(), listen()
	w.base, w.tls = fmt.Sprintf("http://localhost:%d", browser.Addr().(*net.TCPAddr).Port), desktop.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- d.Run(ctx, gatewaydaemon.Listeners{Browser: []net.Listener{browser}, Desktop: []net.Listener{desktop}, Console: console, Inside: []net.PacketConn{w.in}})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	w.setup()
	w.boot()
	t.Cleanup(func() { w.stopM() })
	return w
}

// setup gives the gateway its password, as its owner does on the console.
func (w *world) setup() {
	w.t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", w.sock)
	}}}
	r, _ := http.NewRequest("POST", "http://console/v1/console/code", nil)
	r.Header.Set("Content-Type", "application/json")
	res, err := c.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	var v struct{ Code string }
	err = json.NewDecoder(res.Body).Decode(&v)
	res.Body.Close()
	c.CloseIdleConnections()
	if err != nil {
		w.t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"code": v.Code, "password": password})
	r, _ = http.NewRequest("POST", w.base+"/v1/setup", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", w.base)
	res, err = http.DefaultClient.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 201 {
		w.t.Fatal("setup: ", res.Status)
	}
}

// boot starts the module like the engine does, also a second time.
func (w *world) boot() {
	w.t.Helper()
	w.m = New(w.v)
	w.m.admin.dial = func(ctx context.Context, target, _ string) (net.Conn, error) {
		if target != "" {
			return nil, sshError{"PERMISSION_DENIED", "SSH_LOGIN_REFUSED"}
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", w.tls)
	}
	if err := w.m.Start(context.Background(), w.e); err != nil {
		w.t.Fatal(err)
	}
	w.stopM = func() { _ = w.m.Stop() }
}

func (w *world) call(uid, name string, q any, into any) *agentapi.Error {
	w.t.Helper()
	raw, err := json.Marshal(q)
	if err != nil {
		w.t.Fatal(err)
	}
	v, aerr := w.m.Handlers()[name](w.t.Context(), agentapi.Call{Caller: agentapi.Caller{UID: uid}, Command: name, Payload: raw})
	if aerr != nil {
		return aerr
	}
	b, err := json.Marshal(v)
	if err != nil {
		w.t.Fatal(err)
	}
	reg, err := schema.Load()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := reg.Commands[name].Response.ValidateJSON(b); err != nil {
		w.t.Errorf("%s does not match its contract: %v\n%s", name, err, b)
	}
	if into != nil {
		if err := json.Unmarshal(b, into); err != nil {
			w.t.Fatal(err)
		}
	}
	return nil
}

// ok also does what the app tells a person whose gateway is silent: it tries
// again. A busy machine loses a datagram now and then, and WireGuard waits
// longer for the next one than a question lasts.
func (w *world) ok(name string, q, into any) {
	w.t.Helper()
	err := w.call("501", name, q, into)
	for range 2 {
		if err == nil || err.Params["reason"] != "GATEWAY_SILENT" {
			break
		}
		w.t.Logf("%s: no answer, once more", name)
		err = w.call("501", name, q, into)
	}
	if err != nil {
		w.t.Fatalf("%s: %s %v %v", name, err.Code, err.Params, err.Cause)
	}
}

func (w *world) refused(name string, q any, code, reason string) {
	w.t.Helper()
	err := w.call("501", name, q, nil)
	if err == nil || err.Code != code || reason != "" && err.Params["reason"] != reason {
		w.t.Fatalf("%s: got %+v, want %s %s", name, err, code, reason)
	}
}

type obj = map[string]any

type reply struct {
	Status int
	Body   map[string]any
}

var wishes int

func (w *world) ask(session, method, path string, body any) reply {
	w.t.Helper()
	q := obj{"sessionId": session, "method": method, "path": path}
	if body != nil {
		q["body"] = body
	}
	if method != "GET" {
		wishes++
		q["idempotencyKey"] = fmt.Sprintf("wish-%08d", wishes)
	}
	var r reply
	w.until("gatewayAdmin.request", q, &r) // checking a password takes its time on a busy computer
	return r
}

// panel is the owner in front of the gateway's own panel.
type panel struct {
	w      *world
	cookie *http.Cookie
	csrf   string
}

func (w *world) owner() *panel {
	p := &panel{w: w}
	p.do("POST", "/v1/session", obj{"password": password})
	return p
}

func (p *panel) do(method, path string, body any) map[string]any {
	p.w.t.Helper()
	raw, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, p.w.base+path, bytes.NewReader(raw))
	wishes++
	r.Header = http.Header{"Content-Type": {"application/json"}, "Origin": {p.w.base}, "X-Csrf-Token": {p.csrf}, "Idempotency-Key": {fmt.Sprintf("wish-%08d", wishes)}}
	if p.cookie != nil {
		r.AddCookie(p.cookie)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		p.w.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode >= 300 {
		p.w.t.Fatalf("%s %s: %s %v", method, path, res.Status, out)
	}
	for _, c := range res.Cookies() {
		p.cookie = c
	}
	if s, ok := out["csrfToken"].(string); ok {
		p.csrf = s
	}
	return out
}

// invite points the invitation at the test's own WireGuard port.
func (p *panel) invite(name string) (id, text string) {
	p.w.t.Helper()
	return p.ask(obj{"name": name, "groupId": "home"})
}

func (p *panel) ask(wish obj) (id, text string) {
	p.w.t.Helper()
	e := p.do("POST", "/v1/enrollments", wish)
	i, err := invite.Parse(e["invite"].(string))
	if err != nil {
		p.w.t.Fatal(err)
	}
	i.Endpoints = []netip.AddrPort{netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), p.w.in.port)}
	// Encode refuses a loopback address on purpose, so the test asks the module
	// to dial it instead of the address of the house.
	real := i.Endpoints[0]
	p.w.m.knock = func(ctx context.Context, private []byte, i invite.Invite, _ int, code string) (invite.Answer, int, error) {
		i.Endpoints = []netip.AddrPort{real}
		return knock(ctx, private, i, 0, code)
	}
	return e["device"].(map[string]any)["id"].(string), e["invite"].(string)
}

func (p *panel) approve(id string, b contracts.GatewayBinding) {
	p.w.t.Helper()
	p.do("POST", "/v1/enrollments/"+id+"/confirm", obj{"publicKey": b.DevicePublicKey, "fingerprint": b.DeviceFingerprint})
	p.w.in.admit(p.w.t, b.DevicePublicKey, netip.MustParseAddr(b.PeerAddresses[0]))
}

func (w *world) join() (contracts.GatewayBinding, *panel) {
	w.t.Helper()
	p := w.owner()
	id, text := p.invite("Laptop")
	var b contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": text, "label": "Σπίτι"}, &b)
	p.approve(id, b)
	w.ok("gateway.confirm", obj{"gatewayId": b.GatewayID, "gatewayFingerprint": b.GatewayFingerprint}, &b)
	return b, p
}

func TestJoiningNeedsBothSides(t *testing.T) {
	w := start(t)
	p := w.owner()
	id, text := p.invite("Laptop")

	var seen struct {
		Binding *contracts.GatewayBinding
		Offer   *struct{ GatewayID, GatewayFingerprint, Label string }
	}
	w.ok("gateway.inspect", obj{}, &seen)
	if seen.Binding != nil || seen.Offer != nil {
		t.Fatalf("a new computer knows a gateway: %+v", seen)
	}
	w.ok("gateway.inspect", obj{"invite": text}, &seen)
	if seen.Offer == nil || seen.Binding != nil {
		t.Fatalf("%+v", seen)
	}
	w.refused("gateway.inspect", obj{"invite": text[:len(text)-3]}, "INVALID_REQUEST", "INVITE_UNREADABLE")

	w.e.drafts["file-1"] = text
	var b contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": "file-1", "label": "Σπίτι"}, &b)
	if b.Status != "pending" || b.GatewayFingerprint != seen.Offer.GatewayFingerprint || len(w.e.drafts) != 0 {
		t.Fatalf("%+v, files left: %d", b, len(w.e.drafts))
	}
	var twice contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": text, "label": "Σπίτι"}, &twice)
	if twice.DevicePublicKey != b.DevicePublicKey || w.v.size() != 2 {
		t.Fatal("asking twice made a second key")
	}

	confirm := obj{"gatewayId": b.GatewayID, "gatewayFingerprint": b.GatewayFingerprint}
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); err == nil || err.Params["reason"] != "GATEWAY_PENDING" {
		t.Fatalf("an unfinished membership gives a tunnel: %v", err)
	}
	w.refused("gateway.confirm", obj{"gatewayId": b.GatewayID, "gatewayFingerprint": "AAAA-AAAA-AAAA-AAAA-AAAA-AAAA"}, "PERMISSION_DENIED", "GATEWAY_CODE_DIFFERS")
	quick := w.m.knock
	w.m.knock = func(ctx context.Context, k []byte, i invite.Invite, n int, c string) (invite.Answer, int, error) {
		ctx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
		defer cancel()
		return quick(ctx, k, i, n, c)
	}
	w.refused("gateway.confirm", confirm, "TIMEOUT", "GATEWAY_SILENT") // the owner did not approve yet
	w.m.knock = quick

	p.approve(id, b)
	w.in.mu.Lock()
	w.in.drop = 1 // the first answer gets lost, and asking again must be harmless
	w.in.mu.Unlock()
	if err := w.call("501", "gateway.confirm", confirm, &b); err != nil {
		t.Fatalf("one lost answer was too much: %+v", err)
	}
	if b.Status != "active" || b.ExpiresAt != nil || b.Group == nil {
		t.Fatalf("%+v", b)
	}
	w.ok("gateway.confirm", confirm, &b)

	spec, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY")
	if err != nil {
		t.Fatal(err)
	}
	own, _ := w.v.Get(t.Context(), spec.PrivateKeyRef)
	if len(own) != 32 || base64.StdEncoding.EncodeToString(spec.PublicKey) == b.DevicePublicKey || len(spec.Addresses) != 2 || len(spec.AllowedIPs) != 2 || len(spec.DNS) == 0 {
		t.Fatalf("%+v", spec)
	}
	if _, err := w.m.Tunnel(t.Context(), "gw-other", "HOME_GATEWAY"); err == nil || err.Code != "NOT_FOUND" {
		t.Fatalf("%v", err)
	}
	if !slices.Contains(w.e.events, "exits.changed") {
		t.Error("no window heard about it")
	}

	// It survives a restart, and nothing private is on disk.
	w.stopM()
	w.boot()
	w.ok("gateway.inspect", obj{}, &seen)
	if seen.Binding == nil || seen.Binding.Status != "active" {
		t.Fatalf("%+v", seen.Binding)
	}
	raw, _ := os.ReadFile(w.m.path())
	for _, secret := range []string{base64.StdEncoding.EncodeToString(own), hex.EncodeToString(own), "192.168.", "51820"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the file on disk holds %q", secret[:4])
		}
	}
}

func TestNobodyIsToldAboutAnotherPath(t *testing.T) {
	w := start(t)
	b, p := w.join()
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "GATEWAY_EXIT"); err == nil || err.Params["reason"] != "GATEWAY_OTHER_ROUTE" {
		t.Fatalf("the gateway sends this computer out at home, and the app would say otherwise: %v", err)
	}
	// The owner moves the group behind an exit. The next connection learns it.
	if _, err := w.h.Engine.SaveExit(saveExit()); err != nil {
		t.Fatal(err)
	}
	change := func(q obj) {
		t.Helper()
		pol := p.do("GET", "/v1/policy", nil)
		raw, _ := json.Marshal(q)
		r, _ := http.NewRequest("POST", w.base+"/v1/changes/preview", bytes.NewReader(raw))
		r.Header = http.Header{"Content-Type": {"application/json"}, "Origin": {w.base}, "X-Csrf-Token": {p.csrf}, "If-Match": {fmt.Sprint(pol["revision"])}}
		r.AddCookie(p.cookie)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var v struct{ ChangeID string }
		if err := json.NewDecoder(res.Body).Decode(&v); err != nil || v.ChangeID == "" {
			t.Fatal(res.Status, err)
		}
		if s := p.do("POST", "/v1/changes/"+v.ChangeID+"/apply", nil); s["stage"] == "waiting" {
			http.DefaultClient.CloseIdleConnections()
			p.do("POST", "/v1/changes/"+v.ChangeID+"/confirm", nil)
		}
	}
	change(obj{"kind": "profile.create", "name": "Away", "mode": "GATEWAY_EXIT", "exitId": "ex-one", "filters": []string{}})
	away := ""
	for _, x := range p.do("GET", "/v1/profiles", nil)["profiles"].([]any) {
		if x := x.(map[string]any); x["name"] == "Away" {
			away = x["id"].(string)
		}
	}
	change(obj{"kind": "group.profile", "groupId": "home", "profileId": away})
	w.e.later(time.Minute)
	// That minute is only told to the module. WireGuard has its own clock, and
	// drops a handshake that comes within 20 ms of the last one with that key.
	time.Sleep(60 * time.Millisecond)
	spec, err := w.m.Tunnel(t.Context(), b.GatewayID, "GATEWAY_EXIT")
	if err != nil {
		t.Fatal(err)
	}
	if spec.ExpectedV4 != netip.MustParseAddr("203.0.113.9") {
		t.Errorf("the declared address of the exit is missing: %+v", spec)
	}
	// The app names what combined protection lacks, so it has to know what the
	// gateway filters. None is an answer too.
	if spec.Filters == nil || len(spec.Filters) != 0 {
		t.Errorf("the gateway filters nothing here, and the app knows %#v", spec.Filters)
	}
	change(obj{"kind": "profile.update", "profileId": away, "filters": []string{"ads", "malware"}})
	w.e.later(time.Minute)
	time.Sleep(60 * time.Millisecond)
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); err == nil { // it asks again before it refuses
		t.Error("the old path is offered again")
	}
	if spec, err = w.m.Tunnel(t.Context(), b.GatewayID, "GATEWAY_EXIT"); err != nil {
		t.Fatal(err)
	}
	slices.Sort(spec.Filters)
	if !slices.Equal(spec.Filters, []string{"ads", "malware"}) {
		t.Errorf("the gateway filters ads and malware, and the app knows %#v", spec.Filters)
	}
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); err == nil {
		t.Error("the old path is still offered")
	}
}

func TestAdminChannel(t *testing.T) {
	w := start(t)
	b, _ := w.join()
	open := obj{"gatewayId": b.GatewayID, "fingerprint": b.GatewayFingerprint}
	w.refused("gatewayAdmin.open", obj{"gatewayId": b.GatewayID, "fingerprint": "AAAA-AAAA-AAAA-AAAA-AAAA-AAAA"}, "PERMISSION_DENIED", "GATEWAY_CODE_DIFFERS")
	w.refused("gatewayAdmin.open", obj{"gatewayId": b.GatewayID, "fingerprint": b.GatewayFingerprint, "sshTarget": "-oProxyCommand=x"}, "INVALID_REQUEST", "SSH_TARGET")
	w.refused("gatewayAdmin.open", obj{"gatewayId": b.GatewayID, "fingerprint": b.GatewayFingerprint, "sshTarget": "me@gateway"}, "PERMISSION_DENIED", "SSH_LOGIN_REFUSED")
	var s struct{ SessionID, ExpiresAt string }
	w.ok("gatewayAdmin.open", open, &s)

	if r := w.ask(s.SessionID, "GET", "/v1/devices", nil); r.Status != 401 {
		t.Fatalf("without a password: %+v", r)
	}
	if r := w.ask(s.SessionID, "POST", "/v1/session", obj{"password": "wrong password"}); r.Status != 401 && r.Status != 403 {
		t.Fatalf("%+v", r)
	}
	r := w.ask(s.SessionID, "POST", "/v1/session", obj{"password": password})
	if r.Status != 201 {
		t.Fatalf("%+v", r)
	}
	if _, told := r.Body["csrfToken"]; told {
		t.Error("the request token left the module")
	}
	r = w.ask(s.SessionID, "GET", "/v1/devices", obj{"background": true})
	if r.Status != 200 || len(r.Body["devices"].([]any)) != 1 {
		t.Fatalf("%+v", r)
	}
	id := r.Body["devices"].([]any)[0].(map[string]any)["id"].(string)

	read := obj{"sessionId": s.SessionID, "method": "GET", "path": "/v1/status"}
	if err := w.call("502", "gatewayAdmin.request", read, nil); err == nil || err.Params["reason"] != "ADMIN_SESSION_OVER" {
		t.Fatalf("another user of this computer uses the session: %v", err)
	}
	for _, bad := range []obj{
		{"method": "POST", "path": "/v1/console/code"}, {"method": "POST", "path": "/v1/console/restore"}, {"method": "POST", "path": "/v1/setup"},
		{"method": "POST", "path": "/v1/recovery"}, {"method": "POST", "path": "/v1/backups"}, {"method": "GET", "path": "/v1/events"}, {"method": "DELETE", "path": "/v1/status"},
	} {
		bad["sessionId"], bad["idempotencyKey"] = s.SessionID, "wish-00000000"
		w.refused("gatewayAdmin.request", bad, "PERMISSION_DENIED", "ADMIN_CALL")
	}
	w.refused("gatewayAdmin.request", obj{"sessionId": s.SessionID, "method": "POST", "path": "/v1/devices/" + id + "/revoke"}, "INVALID_REQUEST", "WISH_KEY_MISSING")

	if r := w.ask(s.SessionID, "POST", "/v1/devices/"+id+"/revoke", nil); r.Status != 200 {
		t.Fatalf("%+v", r)
	}
	var seen struct{ Binding *contracts.GatewayBinding }
	w.ok("gateway.inspect", obj{}, &seen)
	if seen.Binding.Status != "revoked" {
		t.Errorf("the computer ended its own access and still says %s", seen.Binding.Status)
	}
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); err == nil || err.Params["reason"] != "GATEWAY_ENDED" {
		t.Errorf("%v", err)
	}
	w.ok("gatewayAdmin.close", obj{"sessionId": s.SessionID}, nil)
	w.refused("gatewayAdmin.request", read, "NOT_FOUND", "ADMIN_SESSION_OVER")

	// Somebody else answers on the port.
	w.ok("gatewayAdmin.open", open, &s)
	other := start(t)
	w.m.admin.dial = other.m.admin.dial
	w.refused("gatewayAdmin.open", open, "EXIT_MISMATCH", "GATEWAY_KEY_DIFFERS")
}

func TestLeaving(t *testing.T) {
	w := start(t)
	b, _ := w.join()
	w.e.mu.Lock()
	w.e.snap.Desired, w.e.snap.Revision = "HOME_GATEWAY", 7
	w.e.mu.Unlock()
	leave := obj{"gatewayId": b.GatewayID}
	w.refused("gateway.leave", leave, "CONFLICT", "GATEWAY_IN_USE")
	w.e.mu.Lock()
	w.e.snap.Desired = "OFF"
	w.e.mu.Unlock()
	w.ok("gateway.leave", leave, nil)
	if n := w.v.size(); n != 0 {
		t.Errorf("%d secrets stayed behind", n)
	}
	if _, err := os.Stat(w.m.path()); !os.IsNotExist(err) {
		t.Error("the file stayed behind")
	}
	w.refused("gateway.leave", leave, "NOT_FOUND", "")
}

func TestLockedStoreAndLateConfirmation(t *testing.T) {
	w := start(t)
	p := w.owner()
	_, text := p.invite("Laptop")
	w.v.locked = true
	w.refused("gateway.enroll", obj{"invite": text, "label": "x"}, "PERMISSION_DENIED", "SECRET_STORE_LOCKED")
	w.v.locked = false
	var b contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": text, "label": "x"}, &b)
	w.e.later(24 * time.Hour)
	w.refused("gateway.confirm", obj{"gatewayId": b.GatewayID, "gatewayFingerprint": b.GatewayFingerprint}, "CONFLICT", "INVITE_EXPIRED")
	w.refused("gateway.inspect", obj{"invite": text}, "CONFLICT", "INVITE_EXPIRED")
}

func (w *world) look() inspected {
	w.t.Helper()
	var i inspected
	w.ok("gateway.inspect", obj{}, &i)
	return i
}

// renew brings a second key to the point where only this computer has to say yes.
func (w *world) renew(p *panel) contracts.GatewayBinding {
	w.t.Helper()
	list := p.do("GET", "/v1/devices", nil)["devices"].([]any)
	id, text := p.ask(obj{"replaces": list[0].(map[string]any)["id"]})
	var next contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": text, "label": "Σπίτι"}, &next)
	p.approve(id, next)
	return next
}

func TestANewKeyTakesOverOnlyWhenItWorks(t *testing.T) {
	w := start(t)
	first, p := w.join()
	_, text := p.invite("Another")
	w.ok("gateway.inspect", obj{"invite": text}, nil)

	next := w.renew(p)
	i := w.look()
	if i.Binding.Status != active || i.Binding.DevicePublicKey != first.DevicePublicKey || i.Next == nil || i.Next.DevicePublicKey != next.DevicePublicKey || next.DevicePublicKey == first.DevicePublicKey {
		t.Fatalf("%+v", i)
	}
	spec, err := w.m.Tunnel(t.Context(), first.GatewayID, "HOME_GATEWAY")
	if err != nil {
		t.Fatal("the old key does not work while the new one waits:", err)
	}
	yes := obj{"gatewayId": first.GatewayID, "gatewayFingerprint": first.GatewayFingerprint}
	w.e.says("HOME_ACTIVE", "HOME_GATEWAY", "pass")
	w.refused("gateway.confirm", yes, "CONFLICT", "GATEWAY_IN_USE")
	w.e.says("OFF", "OFF", "unknown")

	var got contracts.GatewayBinding
	w.ok("gateway.confirm", yes, &got)
	if i := w.look(); i.Next != nil || got.DevicePublicKey != next.DevicePublicKey || i.Binding.DevicePublicKey != next.DevicePublicKey || i.Binding.Status != active {
		t.Fatalf("%+v %+v", got, i)
	}
	if n := w.v.size(); n != 2 {
		t.Errorf("%d secrets are stored for one gateway", n)
	}
	if now, err := w.m.Tunnel(t.Context(), first.GatewayID, "HOME_GATEWAY"); err != nil || now.PrivateKeyRef == spec.PrivateKeyRef {
		t.Fatalf("the tunnel uses the old key: %v", err)
	}
	if list := p.do("GET", "/v1/devices", nil)["devices"].([]any); len(list) != 2 { // this computer and the open invitation
		t.Errorf("the gateway lists %d devices", len(list))
	}
}

// The answer of the gateway is lost after it took the new key. The old one is
// gone there, so losing the new one here would lock this computer out.
func TestALostAnswerDoesNotLoseTheNewKey(t *testing.T) {
	w := start(t)
	first, p := w.join()
	next := w.renew(p)
	yes := obj{"gatewayId": first.GatewayID, "gatewayFingerprint": first.GatewayFingerprint}
	real := w.m.knock
	w.m.knock = func(ctx context.Context, private []byte, i invite.Invite, n int, code string) (invite.Answer, int, error) {
		if _, _, err := real(ctx, private, i, n, code); err != nil {
			t.Error(err)
		}
		return invite.Answer{}, 0, context.DeadlineExceeded
	}
	w.refused("gateway.confirm", yes, "TIMEOUT", "GATEWAY_SILENT")
	w.e.later(time.Hour)
	w.stopM()
	w.boot()
	w.m.knock = real
	if i := w.look(); i.Next == nil || i.Next.DevicePublicKey != next.DevicePublicKey {
		t.Fatalf("the new key is gone: %+v", i)
	}
	var got contracts.GatewayBinding
	w.ok("gateway.confirm", yes, &got)
	if got.Status != active || got.DevicePublicKey != next.DevicePublicKey {
		t.Fatalf("%+v", got)
	}
}

func TestANewKeyThatNobodyUsedGoesAway(t *testing.T) {
	w := start(t)
	first, p := w.join()
	w.renew(p)
	w.e.later(time.Hour)
	if i := w.look(); i.Next != nil || i.Binding.DevicePublicKey != first.DevicePublicKey || i.Binding.Status != active {
		t.Fatalf("%+v", i)
	}
	w.ok("gateway.leave", obj{"gatewayId": first.GatewayID}, nil)
	if n := w.v.size(); n != 0 {
		t.Errorf("%d secrets stayed behind", n)
	}
	if files, _ := filepath.Glob(filepath.Join(w.e.dir, "*")); len(files) != 0 {
		t.Errorf("files stayed behind: %v", files)
	}
}

// Another gateway cannot slip in as a new key.
func TestAnotherGatewayIsNoNewKey(t *testing.T) {
	w := start(t)
	first, p := w.join()
	_, text := p.invite("Laptop")
	i, err := invite.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	i.ChannelKey = invite.ChannelKey([]byte("somebody else"))
	other, err := i.Encode()
	if err != nil {
		t.Fatal(err)
	}
	w.refused("gateway.enroll", obj{"invite": other, "label": "x"}, "CONFLICT", "GATEWAY_JOINED")
	if i := w.look(); i.Next != nil || i.Binding.DevicePublicKey != first.DevicePublicKey {
		t.Fatalf("%+v", i)
	}
}

// A guest sees when its access ends, and is told that it has ended.
func TestAGuestKnowsItsEnd(t *testing.T) {
	w := start(t)
	p := w.owner()
	id, text := p.ask(obj{"name": "Laptop", "groupId": "home", "stayMinutes": 120})
	var b contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": text, "label": "x"}, &b)
	p.approve(id, b)
	w.ok("gateway.confirm", obj{"gatewayId": b.GatewayID, "gatewayFingerprint": b.GatewayFingerprint}, &b)
	look := func() contracts.GatewayBinding {
		t.Helper()
		var i inspected
		w.ok("gateway.inspect", obj{}, &i)
		return *i.Binding
	}
	w.stopM()
	w.boot() // it is still known after a restart
	b = look()
	end, err := time.Parse(time.RFC3339, *b.ExpiresAt)
	if left := time.Until(end); b.Status != active || err != nil || left < 118*time.Minute || left > 120*time.Minute {
		t.Fatalf("%s until %v, %v", b.Status, *b.ExpiresAt, err)
	}
	w.e.later(2 * time.Hour)
	if b = look(); b.Status != expired {
		t.Fatalf("the access is over and the app says %s", b.Status)
	}
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); err == nil || err.Params["reason"] != "GATEWAY_ENDED" {
		t.Fatalf("%v", err)
	}
}

// The owner of the gateway may move a computer while it is connected.
func TestFollowingTheGateway(t *testing.T) {
	w := start(t)
	b, _ := w.join()
	type answer struct {
		a   invite.Answer
		err error
	}
	asked, say := make(chan invite.Invite), make(chan answer)
	w.m.through = func(ctx context.Context, i invite.Invite) (invite.Answer, error) {
		select {
		case asked <- i:
			x := <-say
			return x.a, x.err
		case <-ctx.Done():
			return invite.Answer{}, errSilent
		}
	}
	w.m.knock = func(context.Context, []byte, invite.Invite, int, string) (invite.Answer, int, error) {
		t.Error("a second tunnel took the session of the running one")
		return invite.Answer{}, 0, errSilent
	}
	see := func(state, desired string) { w.m.Observe("connection.state", w.e.says(state, desired, "pass")) }
	spec, terr := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY")
	if terr != nil || spec.Filters == nil {
		t.Fatalf("after joining the filters of the gateway are not known: %+v %v", spec, terr)
	}
	home := invite.Answer{SchemaVersion: 1, Status: "active", Mode: "HOME_GATEWAY", Group: "Παιδιά", Filters: spec.Filters}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 3000 { // 30 seconds
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(what)
	}
	group := func() string {
		if g := w.m.current(); g != nil {
			return g.Group
		}
		return ""
	}
	rechecks := func() int { w.e.mu.Lock(); defer w.e.mu.Unlock(); return w.e.rechecks }
	poke := func() { w.m.wake <- struct{}{} }

	see("CHECKING", "HOME_GATEWAY")
	see("EXIT_ACTIVE", "DIRECT")
	see("HOME_ACTIVE", "HOME_GATEWAY")
	see("HOME_ACTIVE", "HOME_GATEWAY") // published again for another reason
	if i := <-asked; i.GatewayID != b.GatewayID {
		t.Fatal("somebody else was asked")
	}
	say <- answer{a: home}
	wait("the new group is not on the screen", func() bool { return group() == "Παιδιά" })
	if rechecks() != 0 {
		t.Fatal("a new name of the group disturbed the connection")
	}

	poke()
	<-asked
	say <- answer{err: errSilent}
	poke()
	<-asked
	if rechecks() != 0 {
		t.Fatal("silence is the business of the health checks")
	}
	moved := home
	moved.Mode = "GATEWAY_EXIT"
	say <- answer{a: moved}
	wait("the engine was not told about the other path", func() bool { return rechecks() == 1 })
	if _, err := w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); err == nil || err.Params["reason"] != "GATEWAY_OTHER_ROUTE" {
		t.Fatalf("%v", err)
	}
	poke() // it is said again while the app still calls the old path active
	<-asked
	say <- answer{a: moved}
	wait("one lost call was the end of it", func() bool { return rechecks() == 2 })

	poke() // back at home, but the owner has switched every filter off
	<-asked
	moved = home
	moved.Filters = []string{}
	say <- answer{a: moved}
	wait("the engine was not told about the filters", func() bool { return rechecks() == 3 })
	if spec, terr = w.m.Tunnel(t.Context(), b.GatewayID, "HOME_GATEWAY"); terr != nil || spec.Filters == nil || len(spec.Filters) != 0 {
		t.Fatalf("%+v %v", spec, terr)
	}

	see("OFF", "OFF")
	wait("it still asks after the end", func() bool { w.m.mu.Lock(); defer w.m.mu.Unlock(); return !w.m.following })
}

func TestStrictGuardGetsNoHole(t *testing.T) {
	w := start(t)
	p := w.owner()
	id, text := p.invite("Laptop")
	var b contracts.GatewayBinding
	w.ok("gateway.enroll", obj{"invite": text, "label": "x"}, &b)
	p.approve(id, b)
	real, sent := w.m.knock, 0
	w.m.knock = func(ctx context.Context, k []byte, i invite.Invite, n int, c string) (invite.Answer, int, error) {
		sent++
		return real(ctx, k, i, n, c)
	}
	q := obj{"gatewayId": b.GatewayID, "gatewayFingerprint": b.GatewayFingerprint}
	for _, s := range [][3]string{{"BLOCKED", "DIRECT", "pass"}, {"EXIT_ACTIVE", "DIRECT", "pass"}, {"DEGRADED", "DIRECT", "pass"}, {"CONNECTING", "DIRECT", "unknown"}, {"RECOVERING", "DIRECT", "unknown"}} {
		w.e.says(s[0], s[1], s[2])
		w.refused("gateway.confirm", q, "CONFLICT", "GATEWAY_GUARD_ACTIVE")
	}
	if sent != 0 {
		t.Fatalf("%d packets were tried", sent)
	}
	w.e.says("EXIT_ACTIVE", "DIRECT", "unsupported") // a tunnel without a strict guard lets it through
	w.ok("gateway.confirm", q, &b)
}

func TestTargets(t *testing.T) {
	for in, want := range map[string]string{
		"gw": "-- gw", "me@gw.lan": "-l me -W 127.0.0.1:7443 -- gw.lan", "me@192.168.1.5:2222": "-l me -p 2222 -W 127.0.0.1:7443 -- 192.168.1.5",
		"me@[fd00::5]:22": "-l me -p 22 -W 127.0.0.1:7443 -- fd00::5", "fd00::5": "-- fd00::5",
	} {
		a, ok := sshArgs(in)
		if !ok || !strings.HasSuffix(strings.Join(a, " "), want) {
			t.Errorf("%s: %v %v", in, a, ok)
		}
	}
	for _, bad := range []string{"-oProxyCommand=x", "a@-x", "a b", "a@b;c", "me@", "@gw", "x@y@z", "gw:0", "gw:99999", "-l@gw", "gw/..", "fe80::1%eth0", "$(id)", "gw\n-v"} {
		if _, ok := sshArgs(bad); ok {
			t.Errorf("%q is accepted", bad)
		}
	}
	for said, want := range map[string]string{
		"@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @": "SSH_HOST_CHANGED", "Host key verification failed.": "SSH_HOST_UNKNOWN", "me@gw: Permission denied (publickey).": "SSH_LOGIN_REFUSED",
		"Bad owner or permissions on /srv/me/.ssh/config": "SSH_SETTINGS", "/srv/me/.ssh/config: terminating, 1 bad configuration options": "SSH_SETTINGS",
		"@ WARNING: UNPROTECTED PRIVATE KEY FILE! @\nme@gw: Permission denied (publickey).":   "SSH_SETTINGS",
		"channel 0: open failed: connect failed: Connection refused\nstdio forwarding failed": "GATEWAY_NOT_RUNNING", "ssh: connect to host gw port 22: No route to host": "SSH_UNREACHABLE",
	} {
		if got := sshReason(said); got.reason != want {
			t.Errorf("%q: %s", said, got.reason)
		}
	}
}

func TestDatagrams(t *testing.T) {
	a, b := netip.MustParseAddrPort("10.80.1.32:50000"), netip.MustParseAddrPort("10.80.1.1:7880")
	p := datagram(a, b, []byte("hello"))
	if got, ok := payload(p, a, b); !ok || string(got) != "hello" {
		t.Fatalf("%q %v", got, ok)
	}
	if sum(p[:20], 0) != 0xffff {
		t.Error("the checksum of the header is wrong")
	}
	for name, f := range map[string]func([]byte){
		"another sender": func(p []byte) { p[15]++ }, "another port": func(p []byte) { p[21]++ }, "a piece": func(p []byte) { p[6] |= 0x20 },
		"too long": func(p []byte) { p[25] = 200 }, "TCP": func(p []byte) { p[9] = 6 }, "a long header": func(p []byte) { p[0] = 0x46 },
	} {
		q := bytes.Clone(p)
		f(q)
		if _, ok := payload(q, a, b); ok {
			t.Errorf("%s is accepted", name)
		}
	}
	for n := range p {
		payload(p[:n], a, b) // must not read past the end
	}
}
