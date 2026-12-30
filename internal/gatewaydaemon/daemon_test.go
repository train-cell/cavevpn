package gatewaydaemon_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewaydaemon"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const password = "correct horse battery"

type clock struct {
	mu  sync.Mutex
	add time.Duration
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return time.Now().Add(c.add) }
func (c *clock) skip(d time.Duration) {
	c.mu.Lock()
	c.add += d
	c.mu.Unlock()
}

type gateway struct {
	patience time.Duration // for the first policy, zero for the usual time
	log      *slog.Logger  // where it writes, when a test wants to read that
	t        testing.TB
	h        *nettest.Helper
	dir      string
	clock    *clock
	base     string // http://localhost:port
	tls      string // address of the desktop channel
	sock     string
	self     string
	from     *source
	stop     func()
}

// source pretends that connections come from an address of the tunnel, which
// only a real tunnel can do otherwise.
type source struct {
	net.Listener
	mu   sync.Mutex
	addr netip.Addr
}

type sourced struct {
	net.Conn
	from net.Addr
}

func (c sourced) RemoteAddr() net.Addr { return c.from }
func (s *source) Accept() (net.Conn, error) {
	c, err := s.Listener.Accept()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return sourced{c, net.TCPAddrFromAddrPort(netip.AddrPortFrom(s.addr, 40000))}, nil
}
func (s *source) is(a netip.Addr) { s.mu.Lock(); s.addr = a; s.mu.Unlock() }

func start(t testing.TB) *gateway {
	t.Helper()
	g := &gateway{t: t, h: nettest.StartFor(t), dir: t.TempDir(), clock: &clock{}}
	g.run()
	t.Cleanup(func() { g.stop() })
	return g
}

func (g *gateway) run() {
	g.t.Helper()
	filters := g.t.TempDir()
	for _, c := range netstate.Categories {
		if err := os.WriteFile(filepath.Join(filters, netstate.ZoneFile(c)), []byte(netstate.FilterZone(c, []string{c + ".example.com"})), 0o600); err != nil {
			g.t.Fatal(err)
		}
	}
	d, err := gatewaydaemon.New(context.Background(), gatewaydaemon.Options{
		Dir: g.dir, Filters: filters, Version: "test", Host: nettest.Host(), Helper: g.h.Client, Now: g.clock.now, Patience: g.patience, Log: g.log,
		Panel: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "assets/a.js": {Data: []byte("1")}, "secret.key": {Data: []byte("no")}},
	})
	if err != nil {
		g.t.Fatal(err)
	}
	listen := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			g.t.Fatal(err)
		}
		return l
	}
	run, err := os.MkdirTemp("", "gd")
	if err != nil {
		g.t.Fatal(err)
	}
	g.t.Cleanup(func() { os.RemoveAll(run) })
	g.sock = filepath.Join(run, "c")
	console, err := net.Listen("unix", g.sock)
	if err != nil {
		g.t.Fatal(err)
	}
	browser, desktop := listen(), listen()
	g.from = &source{Listener: listen(), addr: netip.MustParseAddr("127.0.0.1")}
	g.base = fmt.Sprintf("http://localhost:%d", browser.Addr().(*net.TCPAddr).Port)
	g.tls, g.self = desktop.Addr().String(), "http://"+g.from.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- d.Run(ctx, gatewaydaemon.Listeners{Browser: []net.Listener{browser}, Desktop: []net.Listener{desktop}, Console: console, Self: []net.Listener{g.from}})
	}()
	g.stop = func() {
		cancel()
		if err := <-done; err != nil {
			g.t.Error(err)
		}
		g.stop = func() {}
	}
}

// screen is one browser window.
type screen struct {
	g    *gateway
	c    *http.Client
	base string
	csrf string
	head map[string]string
	n    int
}

func (g *gateway) screen() *screen {
	jar, _ := cookiejar.New(nil)
	// Go treats localhost like any other name for Secure cookies, browsers do
	// not. The jar therefore sees https.
	tr := &http.Transport{}
	g.t.Cleanup(tr.CloseIdleConnections)
	return &screen{g: g, base: g.base, c: &http.Client{Transport: secureJar{tr, jar}}}
}

func (g *gateway) console() *screen {
	return &screen{g: g, base: "http://console", c: &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", g.sock)
	}}}}
}

type secureJar struct {
	http.RoundTripper
	jar http.CookieJar
}

func (s secureJar) RoundTrip(r *http.Request) (*http.Response, error) {
	u := &url.URL{Scheme: "https", Host: r.URL.Host, Path: r.URL.Path}
	for _, c := range s.jar.Cookies(u) {
		r.AddCookie(c)
	}
	res, err := s.RoundTripper.RoundTrip(r)
	if err == nil {
		s.jar.SetCookies(u, res.Cookies())
	}
	return res, err
}

type answer struct {
	t      testing.TB
	status int
	body   []byte
	header http.Header
}

func (a answer) into(v any) answer {
	a.t.Helper()
	if err := json.Unmarshal(a.body, v); err != nil {
		a.t.Fatalf("%v: %s", err, a.body)
	}
	return a
}

func (a answer) is(status int, detail string) answer {
	a.t.Helper()
	var p struct {
		SafeParams struct{ Detail string }
	}
	if status >= 400 {
		_ = json.Unmarshal(a.body, &p)
	}
	if a.status != status || detail != "" && p.SafeParams.Detail != detail {
		a.t.Fatalf("got %d %s, want %d %s", a.status, a.body, status, detail)
	}
	return a
}

func (s *screen) do(method, path string, body any, head ...string) answer {
	s.g.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			s.g.t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	q, err := http.NewRequest(method, s.base+path, r)
	if err != nil {
		s.g.t.Fatal(err)
	}
	q.Header.Set("X-CSRF-Token", s.csrf)
	if method != http.MethodGet {
		if s.base == s.g.base {
			q.Header.Set("Origin", s.base)
		}
		q.Header.Set("Content-Type", "application/json")
		s.n++
		q.Header.Set("Idempotency-Key", fmt.Sprintf("test-%p-%d", s, s.n))
	}
	for i := 0; i+1 < len(head); i += 2 {
		if q.Header.Set(head[i], head[i+1]); head[i+1] == "" {
			q.Header.Del(head[i])
		}
		if head[i] == "Host" {
			q.Host = head[i+1]
		}
	}
	res, err := s.c.Do(q)
	if err != nil {
		s.g.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		s.g.t.Fatal(err)
	}
	if strings.HasPrefix(path, "/v1/") {
		conforms(s.g.t, method, path, res.StatusCode, b)
	}
	return answer{s.g.t, res.StatusCode, b, res.Header}
}

func (s *screen) session(a answer) *screen {
	s.g.t.Helper()
	var v struct{ CSRFToken string }
	a.is(201, "").into(&v)
	s.csrf = v.CSRFToken
	return s
}

func (g *gateway) code() string {
	var c struct{ Purpose, Code string }
	g.console().do("POST", "/v1/console/code", nil).is(200, "").into(&c)
	return c.Code
}

// owner sets the gateway up and stays signed in.
func (g *gateway) owner() *screen {
	g.t.Helper()
	s := g.screen()
	return s.session(s.do("POST", "/v1/setup", map[string]string{"code": g.code(), "password": password, "label": "Σπίτι"}))
}

func (s *screen) again() *screen {
	return s.session(s.do("POST", "/v1/session", map[string]string{"password": password}))
}

func (s *screen) change(q map[string]any) string {
	s.g.t.Helper()
	var p struct{ Revision uint64 }
	s.do("GET", "/v1/policy", nil).is(200, "").into(&p)
	var v struct{ ChangeID string }
	s.do("POST", "/v1/changes/preview", q, "If-Match", fmt.Sprint(p.Revision)).is(201, "").into(&v)
	return v.ChangeID
}

func (s *screen) join(name string, key string) (id string, addr netip.Addr) {
	s.g.t.Helper()
	return s.joinTo(name, "home", key)
}

// must applies a change and keeps it.
func (s *screen) must(q map[string]any) {
	s.g.t.Helper()
	id := s.change(q)
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(200, "")
	s.do("POST", "/v1/changes/"+id+"/confirm", nil) // refused when it needed none
}

// group makes a group that goes through the house and returns its ID.
func (s *screen) group(name string) string {
	s.g.t.Helper()
	s.must(map[string]any{"kind": "group.create", "name": name, "profileId": "home"})
	var l struct{ Groups []struct{ ID, Name string } }
	s.do("GET", "/v1/groups", nil).is(200, "").into(&l)
	for _, g := range l.Groups {
		if g.Name == name {
			return g.ID
		}
	}
	s.g.t.Fatalf("no group %s in %+v", name, l.Groups)
	return ""
}

func (s *screen) joinTo(name, group, key string) (id string, addr netip.Addr) {
	s.g.t.Helper()
	var e struct {
		Device struct{ ID string }
		Invite string
	}
	s.do("POST", "/v1/enrollments", map[string]string{"name": name, "groupId": group}).is(201, "").into(&e)
	i, err := invite.Parse(e.Invite)
	if err != nil {
		s.g.t.Fatal(err)
	}
	s.do("POST", "/v1/enrollments/"+e.Device.ID+"/confirm", map[string]string{"publicKey": key, "fingerprint": netstate.KeyCode(key)}).is(200, "")
	s.g.from.is(i.Addresses[0])
	s.g.inside().do("POST", "/v1/self/confirm", map[string]string{"code": i.Code()}).is(200, "")
	return e.Device.ID, i.Addresses[0]
}

func (g *gateway) inside() *screen {
	return &screen{g: g, base: g.self, c: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}}
}

func TestFirstSetupHappensOnce(t *testing.T) {
	g := start(t)
	s := g.screen()
	var id struct{ State, Code string }
	s.do("GET", "/v1/identity", nil).is(200, "").into(&id)
	if id.State != "setup" || len(id.Code) < 24 {
		t.Fatalf("%+v", id)
	}
	s.do("POST", "/v1/setup", map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": password}).is(403, "code")
	c := g.code()
	s.do("POST", "/v1/setup", map[string]string{"code": c, "password": "short"}).is(422, "password-short")
	// People type codes in their own way.
	s.session(s.do("POST", "/v1/setup", map[string]string{"code": strings.ToLower(strings.ReplaceAll(c, "-", " ")), "password": password}))
	s.do("GET", "/v1/status", nil).is(200, "")
	g.screen().do("POST", "/v1/setup", map[string]string{"code": c, "password": password}).is(409, "setup-done")
	g.screen().do("POST", "/v1/session", map[string]string{"password": "wrong password here"}).is(403, "password")
	s.do("GET", "/v1/identity", nil).into(&id)
	if id.State != "ready" {
		t.Fatal(id.State)
	}
}

func TestSetupCodeRunsOut(t *testing.T) {
	g := start(t)
	c := g.code()
	for range 5 {
		g.screen().do("POST", "/v1/setup", map[string]string{"code": "AAAA-AAAA-AAAA-AAAA", "password": password}).is(403, "code")
	}
	g.screen().do("POST", "/v1/setup", map[string]string{"code": c, "password": password}).is(403, "code")
	c = g.code()
	g.clock.skip(16 * time.Minute)
	g.screen().do("POST", "/v1/setup", map[string]string{"code": c, "password": password}).is(403, "code")
}

func TestEverythingNeedsASession(t *testing.T) {
	g := start(t)
	g.owner()
	other := g.screen()
	specOnce.Do(loadSpec)
	if len(spec) < 40 {
		t.Fatalf("only %d routes described", len(spec))
	}
	open := []string{"GET /v1/identity", "POST /v1/setup", "POST /v1/recovery", "POST /v1/session"}
	for _, op := range spec {
		method, path := op.method, op.path
		r := method + " " + path
		if slices.Contains(open, r) {
			continue
		}
		if strings.HasPrefix(path, "/v1/self") {
			other.do(method, path, nil).is(404, "route")
			continue
		}
		if strings.HasPrefix(path, "/v1/console") {
			other.do(method, path, nil).is(404, "route")
			continue
		}
		a := other.do(method, strings.ReplaceAll(path, "{id}", "x-1"), nil)
		if a.status != 401 {
			t.Errorf("%s answers %d without a session", r, a.status)
		}
	}
}

// A browser sends a cookie to every port of localhost, so another program on
// the computer of the owner can get hold of it. It has to be worth nothing
// without the request token, which only the answer to a password carries.
func TestTheCookieAloneIsWorthNothing(t *testing.T) {
	g := start(t)
	s := g.owner()
	stolen := ""
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { stolen = r.Header.Get("Cookie") }))
	defer other.Close()
	q, _ := http.NewRequest("GET", strings.Replace(other.URL, "127.0.0.1", "localhost", 1)+"/v1/x", nil)
	if res, err := s.c.Do(q); err != nil { // the owner's browser opens a page of another port
		t.Fatal(err)
	} else {
		res.Body.Close()
	}
	if !strings.Contains(stolen, "cavevpn-session=") {
		t.Fatalf("the other port got %q, so this test shows nothing", stolen)
	}

	specOnce.Do(loadSpec)
	open := []string{"/v1/identity", "/v1/setup", "/v1/recovery"}
	thief, tried := g.screen(), 0
	for _, op := range spec {
		if slices.Contains(open, op.path) || op.method+op.path == "POST/v1/session" || strings.HasPrefix(op.path, "/v1/self") || strings.HasPrefix(op.path, "/v1/console") {
			continue
		}
		tried++
		for _, token := range []string{"", stolen, strings.TrimPrefix(stolen, "cavevpn-session=")} {
			thief.do(op.method, strings.ReplaceAll(op.path, "{id}", "x-1"), nil, "Cookie", stolen, "X-CSRF-Token", token).is(403, "request-token")
		}
	}
	if tried < 30 {
		t.Errorf("only %d routes were tried", tried)
	}
	// Not even the owner's own page is told the second secret again.
	if a := s.do("GET", "/v1/session", nil).is(200, ""); bytes.Contains(a.body, []byte("csrfToken")) || bytes.Contains(a.body, []byte(s.csrf)) {
		t.Errorf("%s", a.body)
	}
	// What was refused keeps nobody signed in.
	for range 4 {
		g.clock.skip(4 * time.Minute)
		thief.do("GET", "/v1/status", nil, "Cookie", stolen)
	}
	s.do("GET", "/v1/status", nil).is(401, "sign-in")
}

func TestOtherWebsitesAndNamesAreRefused(t *testing.T) {
	g := start(t)
	s := g.owner()
	s.do("GET", "/v1/status", nil, "Host", "evil.example").is(403, "host")
	s.do("GET", "/v1/status", nil, "Host", "127.0.0.1:7879").is(403, "host")
	s.do("GET", "/v1/status", nil, "Origin", "https://evil.example").is(403, "origin")
	s.do("GET", "/v1/status", nil, "Sec-Fetch-Site", "cross-site").is(403, "origin")
	s.do("POST", "/v1/backups", nil, "Origin", "http://localhost:1").is(403, "origin")
	s.do("POST", "/v1/backups", nil, "Origin", "").is(403, "origin")
	s.do("POST", "/v1/backups", nil, "X-CSRF-Token", "").is(403, "request-token")
	s.do("POST", "/v1/backups", "{}", "Content-Type", "text/plain").is(422, "content-type")
	s.do("POST", "/v1/enrollments", strings.Repeat("x", 70<<10)).is(422, "too-large")
	s.do("POST", "/v1/enrollments", `{"name":"A","groupId":"home","admin":true}`).is(422, "body")
	s.do("GET", "/v1/nothing", nil).is(404, "route")
	a := s.do("GET", "/", nil).is(200, "")
	if csp := a.header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") || strings.Contains(csp, "http") {
		t.Error(csp)
	}
	s.do("GET", "/secret.key", nil).is(404, "file")
	s.do("GET", "/../gateway.db", nil).is(404, "")
}

func TestSessionsEnd(t *testing.T) {
	g := start(t)
	s := g.owner()
	id := s.change(map[string]any{"kind": "block.add", "domain": "x.example.com"})
	for range 3 { // reading in the background is no activity
		g.clock.skip(4 * time.Minute)
		s.do("GET", "/v1/status?background=1", nil).is(200, "")
	}
	g.clock.skip(4 * time.Minute)
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(401, "sign-in")
	s.again()
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(409, "preview-expired")
	id = s.change(map[string]any{"kind": "block.add", "domain": "x.example.com"})
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(200, "")
	// Critical actions ask for the password after a while, in the same session.
	g.clock.skip(6 * time.Minute)
	s.do("POST", "/v1/backups", nil).is(403, "password-again")
	old := s.csrf
	s.session(s.do("POST", "/v1/session/password", map[string]string{"password": password}))
	if s.csrf == old {
		t.Error("the session token was not replaced")
	}
	s.do("POST", "/v1/backups", nil).is(200, "")
	s.do("DELETE", "/v1/session", nil).is(200, "")
	s.do("GET", "/v1/status", nil).is(401, "sign-in")
}

func TestPreviewSurvivesGivingThePasswordAgain(t *testing.T) {
	g := start(t)
	s := g.owner()
	id := s.change(map[string]any{"kind": "exception.add", "domain": "x.example.com", "category": "ads", "minutes": 5})
	g.clock.skip(6 * time.Minute) // past the window for critical actions
	id = s.change(map[string]any{"kind": "exception.add", "domain": "x.example.com", "category": "ads", "minutes": 5})
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(403, "password-again")
	s.session(s.do("POST", "/v1/session/password", map[string]string{"password": password}))
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(200, "")
}

func TestGuessesAtTheSameMomentCountOneByOne(t *testing.T) {
	g := start(t)
	g.owner()
	var mu sync.Mutex
	var wg sync.WaitGroup
	got := map[int]int{}
	for range 30 {
		s := g.screen()
		wg.Go(func() {
			a := s.do("POST", "/v1/session", map[string]string{"password": "not the password"})
			mu.Lock()
			defer mu.Unlock()
			got[a.status]++
		})
	}
	wg.Wait()
	if got[403] < 1 || got[403] > 5 || got[403]+got[429] != 30 {
		t.Fatalf("answers to 30 guesses at once: %v", got)
	}
}

func TestGuessingGetsSlow(t *testing.T) {
	g := start(t)
	g.owner()
	for range 5 {
		g.screen().do("POST", "/v1/session", map[string]string{"password": "not the password"}).is(403, "password")
	}
	a := g.screen().do("POST", "/v1/session", map[string]string{"password": password}).is(429, "too-many-attempts")
	if a.header.Get("Retry-After") == "" {
		t.Error("nobody says how long")
	}
	// The console still helps, and ends every session.
	c := g.code()
	s := g.screen()
	s.session(s.do("POST", "/v1/recovery", map[string]string{"code": c, "password": "another long password"}))
	s.do("GET", "/v1/status", nil).is(200, "")
}

func TestRecoverySignsEverybodyOut(t *testing.T) {
	g := start(t)
	s := g.owner()
	g.code()
	s.do("GET", "/v1/status", nil).is(401, "sign-in")
}

func TestDeviceJoinsAndLeaves(t *testing.T) {
	g := start(t)
	s := g.owner()
	id, addr := s.join("Laptop", nettest.Key(10))
	g.h.Kernel.Traffic(id, 100, 50)
	var list struct {
		Devices []struct {
			ID, Status         string
			Connected, InForce *bool
		}
	}
	s.do("GET", "/v1/devices", nil).is(200, "").into(&list)
	if d := list.Devices[0]; d.Status != "active" || d.Connected == nil || !*d.Connected || !*d.InForce {
		t.Fatalf("%+v", d)
	}
	var me struct{ Device, Gate, Mode, Status string }
	g.from.is(addr)
	g.inside().do("GET", "/v1/self/health", nil).is(200, "").into(&me)
	if me.Device != "Laptop" || me.Gate != "open" || me.Mode != "HOME_GATEWAY" {
		t.Fatalf("%+v", me)
	}
	s.do("POST", "/v1/devices/"+id+"/revoke", nil).is(200, "")
	g.inside().do("GET", "/v1/self/health", nil).is(404, "device")
	if g.h.Kernel.Has(id) {
		t.Fatal("still in the kernel")
	}
	s.do("POST", "/v1/devices/"+id+"/revoke", nil).is(200, "") // again is no error
}

func TestSelfServiceShowsNothingElse(t *testing.T) {
	g := start(t)
	s := g.owner()
	_, addr := s.join("Laptop", nettest.Key(10))
	in := g.inside()
	in.do("GET", "/v1/devices", nil).is(404, "route")
	in.do("GET", "/v1/status", nil).is(404, "route")
	in.do("GET", "/v1/self/health", nil, "Host", "cavevpn.example").is(403, "host")
	in.do("GET", "/v1/self/health", nil, "X-Forwarded-For", "10.83.100.33").is(200, "")
	g.from.is(netip.MustParseAddr("192.168.1.4"))
	in.do("GET", "/v1/self/health", nil).is(403, "")
	g.from.is(addr)
	page := in.do("GET", "/", nil).is(200, "")
	style := regexp.MustCompile(`(?s)<style>(.*)</style>`).FindSubmatch(page.body)
	sum := sha256.Sum256(style[1])
	if want := base64.StdEncoding.EncodeToString(sum[:]); !strings.Contains(page.header.Get("Content-Security-Policy"), want) {
		t.Error("a browser would refuse the style of the page")
	}
}

func TestPhoneConfirmsOnThePage(t *testing.T) {
	g := start(t)
	s := g.owner()
	var e struct {
		Device struct{ ID string }
		Invite string
	}
	s.do("POST", "/v1/enrollments", map[string]string{"name": "Phone", "groupId": "home"}).is(201, "").into(&e)
	i, _ := invite.Parse(e.Invite)
	key := nettest.Key(10)
	s.do("POST", "/v1/enrollments/"+e.Device.ID+"/confirm", map[string]string{"publicKey": key, "fingerprint": netstate.KeyCode(key)}).is(200, "")
	g.from.is(i.Addresses[0])
	in := g.inside()
	if page := in.do("GET", "/", nil).is(200, ""); !bytes.Contains(page.body, []byte(i.Code())) {
		t.Fatalf("no code to compare: %s", page.body)
	}
	in.do("POST", "/", "code=0000", "Content-Type", "application/x-www-form-urlencoded").is(403, "code-differs")
	in.do("POST", "/", "code="+url.QueryEscape(i.Code()), "Content-Type", "application/x-www-form-urlencoded").is(200, "")
	if g.h.Kernel.Path(e.Device.ID) != "HOME_GATEWAY" {
		t.Fatal("not active")
	}
}

func TestChangeIsConfirmedOnANewConnection(t *testing.T) {
	g := start(t)
	s := g.owner()
	s.join("Laptop", nettest.Key(10))
	id := s.change(map[string]any{"kind": "profile.create", "name": "Names", "mode": "DNS_ONLY", "filters": []string{"ads"}})
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(200, "")
	var p struct{ Profiles []struct{ ID, Mode string } }
	s.do("GET", "/v1/profiles", nil).into(&p)
	id = s.change(map[string]any{"kind": "group.profile", "groupId": "home", "profileId": p.Profiles[1].ID})
	// Another tab has a connection from before.
	tab := g.screen().again()
	tab.do("GET", "/v1/status", nil).is(200, "")
	var st struct {
		Stage       string
		RemainingMs int64
	}
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(200, "").into(&st)
	if st.Stage != "waiting" || st.RemainingMs <= 0 {
		t.Fatalf("%+v", st)
	}
	s.do("POST", "/v1/changes/"+id+"/confirm", nil).is(200, "").into(&st)
	if st.Stage != "confirmed" {
		t.Fatalf("%+v", st)
	}
}

func TestRepeatedRequestRunsOnce(t *testing.T) {
	g := start(t)
	s := g.owner()
	body := map[string]string{"name": "Laptop", "groupId": "home"}
	a := s.do("POST", "/v1/enrollments", body, "Idempotency-Key", "same-key-1").is(201, "")
	b := s.do("POST", "/v1/enrollments", body, "Idempotency-Key", "same-key-1").is(201, "")
	if !bytes.Equal(a.body, b.body) || b.header.Get("Idempotent-Replay") != "true" {
		t.Fatal("ran twice")
	}
	body["name"] = "Other"
	s.do("POST", "/v1/enrollments", body, "Idempotency-Key", "same-key-1").is(409, "idempotency-key")
	s.do("POST", "/v1/enrollments", body, "Idempotency-Key", "").is(422, "idempotency-key")
	// A refused request may be repeated with its key.
	body["groupId"] = "nowhere"
	s.do("POST", "/v1/enrollments", body, "Idempotency-Key", "same-key-2").is(404, "group")
	s.do("POST", "/v1/enrollments", body, "Idempotency-Key", "same-key-2").is(404, "group")
}

func TestTwoAdministratorsAtOnce(t *testing.T) {
	g := start(t)
	a := g.owner()
	b := g.screen().again()
	x := a.change(map[string]any{"kind": "block.add", "domain": "a.example.com"})
	y := b.change(map[string]any{"kind": "block.add", "domain": "b.example.com"})
	b.do("POST", "/v1/changes/"+x+"/apply", nil).is(409, "preview-expired")
	a.do("POST", "/v1/changes/"+x+"/apply", nil).is(200, "")
	var p struct {
		ReasonCode string
		NextAction string
	}
	b.do("POST", "/v1/changes/"+y+"/apply", nil).is(409, "").into(&p)
	if p.ReasonCode != "STALE_REVISION" || p.NextAction != "reload" {
		t.Fatalf("%+v", p)
	}
	b.do("POST", "/v1/changes/preview", map[string]any{"kind": "block.add", "domain": "b.example.com"}).is(422, "if-match")
}

func TestStatusIsHonestWithoutTheHelper(t *testing.T) {
	g := start(t)
	s := g.owner()
	id, _ := s.join("Laptop", nettest.Key(10))
	var st struct {
		State      string
		ObservedAt *time.Time
		TunnelUp   *bool
		Devices    struct{ Connected *int }
		Profiles   []struct{ Gate string }
	}
	s.do("GET", "/v1/status", nil).is(200, "").into(&st)
	if st.State != "ready" || st.TunnelUp == nil || !*st.TunnelUp {
		t.Fatalf("%+v", st)
	}
	g.h.Stop()
	st.ObservedAt, st.TunnelUp, st.Devices.Connected = nil, nil, nil
	s.do("GET", "/v1/status", nil).is(200, "").into(&st)
	if st.State != "unknown" || st.ObservedAt != nil || st.TunnelUp != nil || st.Devices.Connected != nil || st.Profiles[0].Gate != "unknown" {
		t.Fatalf("%+v", st)
	}
	// A revocation is stored, and the caller learns that it is not in force yet.
	s.do("POST", "/v1/devices/"+id+"/revoke", nil).is(503, "")
}

// Right after the first start the store is empty, because the helper has not
// said yet what is in force. Nobody may hear "this does not exist" then.
func TestQuestionsBeforeTheFirstPolicy(t *testing.T) {
	early := func(t *testing.T, patience time.Duration) (*gateway, *screen, string) {
		g := &gateway{t: t, h: nettest.StartFor(t), dir: t.TempDir(), clock: &clock{}, patience: patience}
		run, err := os.MkdirTemp("", "gh")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(run) })
		path := filepath.Join(run, "h")
		real := g.h.Client
		g.h.Client = nethelper.NewClient(path) // nobody listens there yet
		g.run()
		g.h.Client = real
		t.Cleanup(func() { g.stop() })
		return g, g.owner(), path
	}
	explain := map[string]string{"domain": "ads.example.com", "profileId": "home"}
	t.Run("they wait for the helper", func(t *testing.T) {
		g, s, path := early(t, time.Minute)
		got := make(chan answer, 1)
		go func() { got <- s.do("POST", "/v1/filters/explain", explain) }()
		select {
		case r := <-got:
			r.is(200, "") // says what came instead
			t.Fatal("answered without a policy")
		case <-time.After(300 * time.Millisecond):
		}
		if _, err := g.h.Serve(path, 901); err != nil {
			t.Fatal(err)
		}
		(<-got).is(200, "")
	})
	t.Run("without the helper they can be asked again", func(t *testing.T) {
		_, s, _ := early(t, 300*time.Millisecond)
		for _, x := range []struct {
			method, path string
			body         any
		}{{"GET", "/v1/policy", nil}, {"POST", "/v1/filters/explain", explain}, {"GET", "/v1/profiles", nil}, {"GET", "/v1/groups", nil}, {"POST", "/v1/backups", nil}, {"POST", "/v1/enrollments", map[string]string{"name": "Phone", "groupId": "home"}}} {
			var p struct {
				ReasonCode string
				Retryable  bool
			}
			s.do(x.method, x.path, x.body).is(503, "").into(&p)
			if p.ReasonCode != "AGENT_UNREACHABLE" || !p.Retryable {
				t.Errorf("%s: %+v", x.path, p)
			}
		}
		s.do("POST", "/v1/changes/preview", map[string]any{"kind": "block.add", "domain": "b.example.com"}, "If-Match", "1").is(503, "")
		var st struct{ State string }
		s.do("GET", "/v1/status", nil).is(200, "").into(&st)
		if st.State != "unknown" {
			t.Errorf("state %q", st.State)
		}
	})
}

func TestExplainFollowsTheOrderOfTheResolver(t *testing.T) {
	g := start(t)
	s := g.owner()
	ask := func(domain string) (e struct {
		Blocked, CanExcept           bool
		Category, Match, ExceptionID string
	}) {
		s.do("POST", "/v1/filters/explain", map[string]string{"domain": domain, "profileId": "home"}).is(200, "").into(&e)
		return e
	}
	if e := ask("cdn.ads.example.com"); !e.Blocked || e.Category != "ads" || e.Match != "ads.example.com" || !e.CanExcept {
		t.Fatalf("%+v", e)
	}
	if e := ask("malware.example.com"); !e.Blocked || e.CanExcept {
		t.Fatalf("%+v", e)
	}
	if e := ask("example.com"); e.Blocked || e.Category != "" {
		t.Fatalf("%+v", e)
	}
	id := s.change(map[string]any{"kind": "exception.add", "domain": "ads.example.com", "category": "ads", "minutes": 10})
	s.do("POST", "/v1/changes/"+id+"/apply", nil).is(200, "")
	if e := ask("cdn.ads.example.com"); e.Blocked || e.ExceptionID == "" {
		t.Fatalf("%+v", e)
	}
	g.clock.skip(11 * time.Minute)
	if e := ask("cdn.ads.example.com"); !e.Blocked {
		t.Fatalf("%+v", e)
	}
}

// The password changes the token of a session, but the screen behind it is the
// same one. Its stream has to go on, and it has to end at once when the
// sign-in is really over.
func TestStreamBelongsToTheSignIn(t *testing.T) {
	g := start(t)
	s := g.owner()
	q, _ := http.NewRequest("GET", g.base+"/v1/events", nil)
	q.Header.Set("X-CSRF-Token", s.csrf)
	res, err := s.c.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		for r := bufio.NewScanner(res.Body); r.Scan(); {
			if strings.HasPrefix(r.Text(), "event: ") || strings.HasPrefix(r.Text(), "data: {\"") {
				lines <- r.Text()
			}
		}
	}()
	// Other news may come in between, for example that the helper has answered.
	next := func(want string) {
		t.Helper()
		for limit := time.After(30 * time.Second); ; {
			select {
			case got, open := <-lines:
				switch {
				case strings.Contains(got, want):
					return
				case !open || strings.Contains(got, "signed-out"):
					t.Fatalf("the stream ended before %q", want)
				}
			case <-limit:
				t.Fatalf("no %q", want)
			}
		}
	}
	news := func(on bool) {
		t.Helper()
		s.do("PUT", "/v1/settings", map[string]any{"historyEnabled": on}).is(200, "")
		next("settings")
	}
	next("event: hello")
	s.session(s.do("POST", "/v1/session/password", map[string]string{"password": password}))
	news(true)
	const other = "a different long password"
	var v struct{ CSRFToken string }
	s.do("PUT", "/v1/session/password", map[string]string{"current": password, "next": other}).is(200, "").into(&v)
	s.csrf = v.CSRFToken
	news(false)
	g.code() // whoever stands at the console takes over
	next("event: signed-out")
	for limit := time.After(30 * time.Second); ; {
		select {
		case more, open := <-lines:
			if !open {
				return
			}
			if strings.HasPrefix(more, "event: ") {
				t.Fatalf("the stream goes on after the end with %q", more)
			}
		case <-limit:
			t.Fatal("the stream stays open after the end")
		}
	}
}

func TestEventsContinueWhereTheyStopped(t *testing.T) {
	g := start(t)
	s := g.owner()
	open := func(last string) (*bufio.Reader, func()) {
		q, _ := http.NewRequest("GET", g.base+"/v1/events", nil)
		q.Header.Set("X-CSRF-Token", s.csrf)
		if last != "" {
			q.Header.Set("Last-Event-ID", last)
		}
		res, err := s.c.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			t.Fatal(res.Status)
		}
		return bufio.NewReader(res.Body), func() { res.Body.Close() }
	}
	read := func(r *bufio.Reader, want string) (id string) {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := strings.CutPrefix(line, "id: "); ok {
				id = strings.TrimSpace(v)
			}
			if strings.Contains(line, want) {
				return id
			}
		}
	}
	r, stop := open("")
	last := read(r, "event: hello")
	s.do("POST", "/v1/enrollments", map[string]string{"name": "A", "groupId": "home"}).is(201, "")
	last = read(r, `"topic":"devices"`)
	stop()
	s.do("PUT", "/v1/settings", map[string]any{"label": "Νέο"}).is(200, "") // nobody listens now
	r, stop = open(last)
	read(r, `"topic":"settings"`)
	stop()
	r, stop = open("ev-other.7")
	read(r, `"topic":"reset"`)
	stop()
	var n struct {
		Events []struct{ Topic string }
		Last   string
	}
	s.do("GET", "/v1/events/next?after="+last, nil).is(200, "").into(&n)
	if !slices.ContainsFunc(n.Events, func(e struct{ Topic string }) bool { return e.Topic == "settings" }) {
		t.Fatalf("%+v", n)
	}
	s.do("GET", "/v1/events/next", nil).is(200, "").into(&n)
	if len(n.Events) != 0 || n.Last == "" {
		t.Fatalf("%+v", n)
	}
}

func TestBackupComesBackWithoutSecrets(t *testing.T) {
	g := start(t)
	s := g.owner()
	kept, _ := s.join("Kept", nettest.Key(10))
	lost, _ := s.join("Lost", nettest.Key(11))
	raw := s.do("POST", "/v1/backups", nil).is(200, "").body
	key, err := os.ReadFile(filepath.Join(g.dir, "channel.key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"PRIVATE", "argon2", password, string(key[40:80]), s.csrf} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Errorf("the backup contains %q", secret)
		}
	}
	s.do("POST", "/v1/devices/"+lost+"/revoke", nil).is(200, "")
	added, _ := s.join("Added later", nettest.Key(12))
	c := g.console()
	c.do("POST", "/v1/console/restore", strings.Replace(string(raw), "Kept", "Keep", 1)).is(422, "backup")
	var r struct {
		SameGateway bool
		Preview     struct{ ChangeID string }
	}
	c.do("POST", "/v1/console/restore", string(raw)).is(200, "").into(&r)
	if !r.SameGateway {
		t.Error("not recognised")
	}
	if !g.h.Kernel.Has(kept) || g.h.Kernel.Has(lost) || g.h.Kernel.Has(added) {
		t.Fatalf("kept %v, revoked %v, unknown to the backup %v", g.h.Kernel.Has(kept), g.h.Kernel.Has(lost), g.h.Kernel.Has(added))
	}
	s.do("GET", "/v1/status", nil).is(401, "sign-in")
	c.do("POST", "/v1/changes/"+r.Preview.ChangeID+"/apply", nil).is(200, "")
}

// The hash of a backup shows damage and no forgery. Whoever can write to the
// file can add a device, so one that the gateway does not know is named and
// gets in only when the owner says so.
func TestBackupNamesDevicesNobodyKnows(t *testing.T) {
	g := start(t)
	s := g.owner()
	mine, _ := s.join("Laptop", nettest.Key(10))
	b, err := gatewaystore.DecodeBackup(s.do("POST", "/v1/backups", nil).is(200, "").body)
	if err != nil {
		t.Fatal(err)
	}
	forged := func(id string, key byte) string {
		x, d := b, b.Devices[0]
		d.ID, d.PublicKey, d.AddressIndex = id, nettest.Key(key), d.AddressIndex+1 // the name stays the same
		x.Devices = append(slices.Clone(b.Devices), d)
		raw, err := x.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	const id = "dv-aaaaaaaaaaaa"
	c := g.console()
	file := forged(id, 99)
	var found struct {
		SameGateway bool
		Devices     int
		Doubts      []doubt
	}
	list := func() string {
		var v struct{ Devices json.RawMessage }
		s.do("GET", "/v1/devices", nil).is(200, "").into(&v)
		return string(v.Devices)
	}
	before := list()
	c.do("POST", "/v1/console/restore/check", file).is(200, "").into(&found)
	if !found.SameGateway || found.Devices != 2 || len(found.Doubts) != 1 || found.Doubts[0].File.ID != id || found.Doubts[0].File.Name != "Laptop" || found.Doubts[0].Now != nil || found.Doubts[0].Code != netstate.KeyCode(nettest.Key(99)) {
		t.Fatalf("%+v", found)
	}
	if after := list(); before != after {
		t.Errorf("looking at a backup changed something\n%s\n%s", before, after)
	}

	restore := func(query, file string, wantExpired int, wantIn bool) {
		t.Helper()
		var r struct{ Expired int }
		c.do("POST", "/v1/console/restore"+query, file).is(200, "").into(&r)
		if r.Expired != wantExpired || g.h.Kernel.Has(id) != wantIn || !g.h.Kernel.Has(mine) {
			t.Fatalf("%d expired, the unknown one is in the tunnel: %v, the known one: %v", r.Expired, g.h.Kernel.Has(id), g.h.Kernel.Has(mine))
		}
	}
	restore("", file, 1, false)
	restore("?device=dv-another", file, 1, false) // a yes for one is none for the others
	restore("?device="+id, file, 0, true)
	// Revoked is revoked. Not even a yes brings that key back.
	s.again().do("POST", "/v1/devices/"+id+"/revoke", nil).is(200, "")
	c.do("POST", "/v1/console/restore/check", file).is(200, "").into(&found)
	if len(found.Doubts) != 0 {
		t.Errorf("asks about a revoked device: %+v", found.Doubts)
	}
	restore("?device="+id, file, 1, false)
}

type doubt struct {
	Code string
	File struct{ ID, Name, Group, Address string }
	Now  *struct{ ID, Name, Group, Address string }
}

// A known key says who somebody is. What that device is called and where it
// belongs still comes from the file, and whoever can write to it could give a
// guest the place of the owner.
func TestBackupCannotMoveKnownDevicesUnseen(t *testing.T) {
	g := start(t)
	s := g.owner()
	guests := s.group("Guests")
	guest, _ := s.joinTo("Guest phone", guests, nettest.Key(10))
	owner, _ := s.join("Owner laptop", nettest.Key(11))
	file := s.do("POST", "/v1/backups", nil).is(200, "").body
	c := g.console()
	type finding struct {
		Doubts  []doubt
		Renamed []struct{ Kind, Now, File string }
	}
	check := func(file []byte) (f finding) {
		t.Helper()
		c.do("POST", "/v1/console/restore/check", string(file)).is(200, "").into(&f)
		return f
	}
	type row struct{ ID, Name, GroupID, Status, Code string }
	device := func(code string) row {
		t.Helper()
		var v struct{ Devices []row }
		s.do("GET", "/v1/devices", nil).is(200, "").into(&v)
		i := slices.IndexFunc(v.Devices, func(d row) bool { return d.Code == code })
		if i < 0 {
			return row{}
		}
		return v.Devices[i]
	}
	restore := func(query string, file []byte, wantExpired int) {
		t.Helper()
		var r struct{ Expired int }
		c.do("POST", "/v1/console/restore"+query, string(file)).is(200, "").into(&r)
		if r.Expired != wantExpired {
			t.Fatalf("%d came back as expired, not %d", r.Expired, wantExpired)
		}
		s = s.again()
	}
	changed := func(f func(*gatewaystore.Backup)) []byte {
		t.Helper()
		b, err := gatewaystore.DecodeBackup(file)
		if err != nil {
			t.Fatal(err)
		}
		f(&b)
		raw, err := b.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	guestCode, ownerCode := netstate.KeyCode(nettest.Key(10)), netstate.KeyCode(nettest.Key(11))

	if f := check(file); len(f.Doubts) != 0 || len(f.Renamed) != 0 {
		t.Fatalf("a backup of right now raises questions: %+v", f)
	}
	at := func(b *gatewaystore.Backup, id string) *gatewaystore.BackupDevice {
		return &b.Devices[slices.IndexFunc(b.Devices, func(d gatewaystore.BackupDevice) bool { return d.ID == id })]
	}
	for name, forge := range map[string]func(*gatewaystore.Backup){
		"the keys changed places": func(b *gatewaystore.Backup) {
			at(b, guest).PublicKey, at(b, owner).PublicKey = at(b, owner).PublicKey, at(b, guest).PublicKey
		},
		"the groups changed places": func(b *gatewaystore.Backup) {
			at(b, guest).GroupID, at(b, owner).GroupID = at(b, owner).GroupID, at(b, guest).GroupID
		},
		"the names changed places": func(b *gatewaystore.Backup) {
			at(b, guest).Name, at(b, owner).Name = at(b, owner).Name, at(b, guest).Name
		},
		"the addresses changed places": func(b *gatewaystore.Backup) {
			at(b, guest).AddressIndex, at(b, owner).AddressIndex = at(b, owner).AddressIndex, at(b, guest).AddressIndex
		},
		"the entries changed places": func(b *gatewaystore.Backup) {
			x, y := at(b, guest), at(b, owner)
			x.ID, y.ID = y.ID, x.ID
		},
	} {
		if f := check(changed(forge)); len(f.Doubts) != 2 || f.Doubts[0].Now == nil || f.Doubts[1].Now == nil {
			t.Errorf("%s, and the check says %+v", name, f)
		}
	}

	forged := changed(func(b *gatewaystore.Backup) {
		at(b, guest).PublicKey, at(b, owner).PublicKey = at(b, owner).PublicKey, at(b, guest).PublicKey
		for i := range b.Groups { // and the names of the groups hide it
			switch b.Groups[i].ID {
			case guests:
				b.Groups[i].Name = "Home"
			case "home":
				b.Groups[i].Name = "Guests"
			}
		}
	})
	f := check(forged)
	i := slices.IndexFunc(f.Doubts, func(d doubt) bool { return d.Code == guestCode })
	if i < 0 || f.Doubts[i].Now == nil || f.Doubts[i].Now.Group != "Guests" || f.Doubts[i].File.Group == "Guests" || f.Doubts[i].File.Name != "Owner laptop" || len(f.Renamed) != 2 {
		t.Fatalf("the owner is not told that the guest would get another place: %+v", f)
	}
	restore("", forged, 2)
	if d := device(guestCode); d.Status == "active" {
		t.Fatalf("the guest got the place of the owner and nobody was asked: %+v", d)
	}

	// An honest old backup: since then one device got another name and group.
	restore("?device="+guest+"&device="+owner, file, 0)
	s.do("PUT", "/v1/devices/"+guest, map[string]string{"name": "Anna's phone"}).is(200, "")
	s.must(map[string]any{"kind": "device.group", "deviceId": guest, "groupId": "home"})
	if f := check(file); len(f.Doubts) != 1 || f.Doubts[0].Now == nil || f.Doubts[0].Now.Name != "Anna's phone" || f.Doubts[0].File.Name != "Guest phone" || f.Doubts[0].File.Group != "Guests" {
		t.Fatalf("%+v", f)
	}
	restore("?device="+guest, file, 0)
	if d := device(guestCode); d.Status != "active" || d.Name != "Guest phone" || d.GroupID != guests {
		t.Fatalf("the owner said yes, and the old name and group are not back: %+v", d)
	}
	if d := device(ownerCode); d.Status != "active" || d.GroupID != "home" {
		t.Fatalf("a device nobody touched lost something: %+v", d)
	}
}

func TestDesktopChannelHasItsOwnKeyAndNoBrowsers(t *testing.T) {
	g := start(t)
	peer := func() string {
		c, err := tls.Dial("tcp", g.tls, &tls.Config{InsecureSkipVerify: true}) // the key is compared below
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return invite.ChannelKey(c.ConnectionState().PeerCertificates[0].RawSubjectPublicKeyInfo)
	}
	before := peer()
	jar, _ := cookiejar.New(nil)
	s := &screen{g: g, base: "https://" + g.tls, c: &http.Client{Jar: jar, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}}
	s.do("GET", "/v1/identity", nil).is(200, "")
	s.do("GET", "/v1/identity", nil, "Origin", "https://"+g.tls).is(403, "origin")
	s.do("GET", "/", nil).is(404, "route")
	s.do("POST", "/v1/console/code", nil).is(404, "route")
	g.owner()
	s.again().do("GET", "/v1/status", nil).is(200, "")
	g.stop()
	g.run()
	if after := peer(); after != before {
		t.Fatal("the key changed with a restart")
	}
}

func TestRestartForgetsNothing(t *testing.T) {
	g := start(t)
	s := g.owner()
	id, _ := s.join("Laptop", nettest.Key(10))
	c := s.change(map[string]any{"kind": "block.add", "domain": "x.example.com"})
	s.do("POST", "/v1/changes/"+c+"/apply", nil).is(200, "")
	g.stop()
	g.run()
	s = g.screen().again()
	var st struct {
		State, Label string
		Devices      struct{ Active int }
	}
	s.do("GET", "/v1/status", nil).is(200, "").into(&st)
	if st.Devices.Active != 1 || st.Label != "Σπίτι" {
		t.Fatalf("%+v", st)
	}
	for end := time.Now().Add(30 * time.Second); st.State != "ready"; s.do("GET", "/v1/status", nil).into(&st) {
		if time.Now().After(end) {
			t.Fatalf("%+v", st)
		}
	}
	var p struct{ Blocked []string }
	s.do("GET", "/v1/policy", nil).into(&p)
	if len(p.Blocked) != 1 || !g.h.Kernel.Has(id) {
		t.Fatal("lost")
	}
}

func TestInvitationsEndByThemselves(t *testing.T) {
	g := start(t)
	s := g.owner()
	var e struct{ Device struct{ ID string } }
	s.do("POST", "/v1/enrollments", map[string]string{"name": "Late", "groupId": "home"}).is(201, "").into(&e)
	key := nettest.Key(10)
	g.clock.skip(299 * time.Second)
	s.do("POST", "/v1/enrollments/"+e.Device.ID+"/confirm", map[string]string{"publicKey": key, "fingerprint": netstate.KeyCode(key)}).is(200, "")
	for end := time.Now().Add(30 * time.Second); g.h.Kernel.Has(e.Device.ID); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("nobody ended it")
		}
	}
}

func TestSecretsStayOutOfTheFiles(t *testing.T) {
	g := start(t)
	s := g.owner()
	s.join("Laptop", nettest.Key(10))
	g.stop()
	_ = filepath.WalkDir(g.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		i, _ := d.Info()
		if i.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s can be read by others: %v", d.Name(), i.Mode())
		}
		b, _ := os.ReadFile(p)
		for _, x := range []string{password, s.csrf} {
			if bytes.Contains(b, []byte(x)) {
				t.Errorf("%s contains a secret", d.Name())
			}
		}
		return nil
	})
}

func TestAuditAndHistoryAreTheOwnersChoice(t *testing.T) {
	g := start(t)
	s := g.owner()
	s.do("GET", "/v1/metrics/summary?window=24h", nil).is(409, "history-off")
	s.do("PUT", "/v1/settings", map[string]any{"historyEnabled": true}).is(200, "")
	s.do("GET", "/v1/metrics/summary?window=24h", nil).is(200, "")
	var a struct{ Events []gatewaystore.Event }
	s.do("GET", "/v1/audit", nil).is(200, "").into(&a)
	if len(a.Events) < 3 {
		t.Fatalf("%+v", a)
	}
	s.do("DELETE", "/v1/audit", nil).is(200, "")
	s.do("GET", "/v1/audit", nil).into(&a)
	if len(a.Events) != 1 {
		t.Fatalf("%+v", a)
	}
	s.do("PUT", "/v1/settings", map[string]any{"historyEnabled": false, "auditEnabled": false}).is(200, "")
	// Off and deleted are two decisions.
	kept := func(want bool) {
		t.Helper()
		var st struct{ HistoryKept bool }
		s.do("GET", "/v1/settings", nil).is(200, "").into(&st)
		if _, err := os.Stat(filepath.Join(g.dir, "history.db")); st.HistoryKept != want || (err == nil) != want {
			t.Fatalf("kept %v, file %v, want %v", st.HistoryKept, err == nil, want)
		}
	}
	kept(true)
	s.do("DELETE", "/v1/metrics/history", nil).is(200, "")
	kept(false)
}

// The remaining routes, so that each one has answered at least once and was
// checked against the description.
func TestEveryRouteAnswersAsDescribed(t *testing.T) {
	g := start(t)
	if _, err := g.h.Root.SaveExit(context.Background(), nethelper.ExitSaveArgs{Exit: nettest.Exit("ex-1"), PrivateKey: make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}
	s := g.owner()
	id, _ := s.join("Laptop", nettest.Key(10))
	var p struct{ ChangeID string }
	run := func(q map[string]any) {
		p.ChangeID = s.change(q)
		var st struct{ Stage string }
		s.do("POST", "/v1/changes/"+p.ChangeID+"/apply", nil).is(200, "").into(&st)
		if st.Stage == "waiting" {
			s.do("POST", "/v1/changes/"+p.ChangeID+"/confirm", nil).is(200, "")
		}
	}
	run(map[string]any{"kind": "profile.create", "name": "Away", "mode": "GATEWAY_EXIT", "exitId": "ex-1", "filters": netstate.Categories, "combined": true})
	var l struct{ Profiles []struct{ ID string } }
	s.do("GET", "/v1/profiles", nil).is(200, "").into(&l)
	run(map[string]any{"kind": "rule.add", "groupId": "home", "destination": "192.168.1.40", "service": map[string]any{"protocol": "tcp", "port": 8009}, "reason": "Casting", "minutes": 60})
	run(map[string]any{"kind": "exception.add", "domain": "shop.example.com", "category": "ads", "minutes": 30})
	run(map[string]any{"kind": "group.create", "name": "Τηλεόραση", "profileId": l.Profiles[1].ID})
	for _, path := range []string{"session", "status", "capabilities", "devices", "groups", "profiles", "exits", "policy", "filters", "resolvers", "changes/current", "changes/" + p.ChangeID, "metrics/summary", "audit", "settings"} {
		s.do("GET", "/v1/"+path, nil).is(200, "")
	}
	p.ChangeID = s.change(map[string]any{"kind": "resolver.set", "resolverId": "mullvad-dns"})
	s.do("POST", "/v1/changes/"+p.ChangeID+"/apply", nil).is(200, "")
	var back struct{ Stage string }
	s.do("POST", "/v1/changes/"+p.ChangeID+"/rollback", nil).is(200, "").into(&back)
	if back.Stage != "rolled-back" {
		t.Fatal(back.Stage)
	}
	s.do("POST", "/v1/changes/"+p.ChangeID+"/confirm", nil).is(409, "change-over")
	s.do("PUT", "/v1/groups/home", map[string]string{"name": "Σπίτι"}).is(200, "")
	s.do("POST", "/v1/groups/home/reopen", nil).is(404, "group")
	s.do("POST", "/v1/profiles/"+l.Profiles[1].ID+"/check", nil).is(200, "")
	s.do("PUT", "/v1/devices/"+id, map[string]string{"name": "Work laptop"}).is(200, "")
	s.do("DELETE", "/v1/devices/"+id, nil).is(409, "device-in-use")
	next := nettest.Key(12)
	s.do("POST", "/v1/devices/"+id+"/rotate-key", map[string]string{"publicKey": next, "fingerprint": netstate.KeyCode(next)}).is(200, "")
	var e struct{ Device struct{ ID string } }
	s.do("POST", "/v1/enrollments", map[string]any{"name": "Phone", "groupId": "home", "stayMinutes": 60}).is(201, "").into(&e)
	s.do("GET", "/v1/enrollments/"+e.Device.ID, nil).is(200, "")
	s.do("DELETE", "/v1/enrollments/"+e.Device.ID, nil).is(200, "")
	s.do("POST", "/v1/devices/"+id+"/revoke", nil).is(200, "")
	s.do("DELETE", "/v1/devices/"+id, nil).is(200, "")
	s.do("DELETE", "/v1/metrics/history", nil).is(200, "")
	p.ChangeID = s.change(map[string]any{"kind": "block.add", "domain": "x.example.com"})
	s.do("POST", "/v1/changes/"+p.ChangeID+"/rollback", nil).is(409, "change-over")
	s.session(answer{t, 201, s.do("PUT", "/v1/session/password", map[string]string{"current": password, "next": "a different long one"}).is(200, "").body, nil})
	s.do("GET", "/v1/status", nil).is(200, "")
	s.do("DELETE", "/v1/session", nil).is(200, "")
}
