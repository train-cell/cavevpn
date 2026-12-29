package updates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// site is the server with the updates: a folder.
type site struct {
	folder string
	mu     sync.Mutex
	asked  []*http.Request
	slow   func()
}

func (s *site) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.asked = append(s.asked, r)
	slow := s.slow
	s.mu.Unlock()
	if slow != nil {
		slow()
	}
	body, err := os.ReadFile(filepath.Join(s.folder, filepath.FromSlash(r.URL.Path)))
	code := http.StatusOK
	if err != nil {
		code = http.StatusNotFound
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}

func (s *site) requests() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.asked) }

// lab is the computer with the installation.
type lab struct {
	agentapi.Host
	t       testing.TB
	site    *site
	private ed25519.PrivateKey
	data    string
	root    string
	mu      sync.Mutex
	state   string
	consent bool
	events  []contracts.UpdateStatus
	result  chan *agentapi.Error
	healthy error
	started int
	draft   []byte
}

func (l *lab) Snapshot() contracts.Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	return contracts.Snapshot{State: l.state}
}
func (l *lab) Preferences() contracts.Preferences {
	l.mu.Lock()
	defer l.mu.Unlock()
	return contracts.Preferences{UpdateChecks: l.consent}
}
func (l *lab) Now() time.Time      { return time.Now() }
func (l *lab) Mono() time.Duration { return 0 }
func (l *lab) DataDir() string     { return l.data }
func (l *lab) Publish(_ string, data any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, data.(contracts.UpdateStatus))
}
func (l *lab) Draft(handle, format string, _ bool) ([]byte, *agentapi.Error) {
	if handle != "picked" || format != ManifestFormat {
		return nil, agentapi.Fail("NOT_FOUND")
	}
	return l.draft, nil
}
func (l *lab) RunOperation(kind string, f func(context.Context, func(string)) *agentapi.Error) (contracts.Operation, *agentapi.Error) {
	go func() { l.result <- f(context.Background(), func(string) {}) }()
	return contracts.Operation{OperationID: "op-1", Type: kind, Result: "pending"}, nil
}

func newLab(t testing.TB) *lab {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{t: t, site: &site{folder: t.TempDir()}, private: private, data: t.TempDir(), root: t.TempDir(),
		state: "OFF", consent: true, result: make(chan *agentapi.Error, 4)}
	must(t, os.MkdirAll(filepath.Join(l.root, "versions", "1.0.0"), 0o755))
	must(t, os.WriteFile(filepath.Join(l.root, "versions", "1.0.0", "program"), []byte("1.0.0"), 0o755))
	err = point(filepath.Join(l.root, "current"), filepath.Join("versions", "1.0.0"))
	if err != nil && runtime.GOOS == "windows" {
		t.Skip("this account may not make links, the service may: ", err)
	}
	must(t, err)
	return l
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (l *lab) set(change func()) { l.mu.Lock(); defer l.mu.Unlock(); change() }

func (l *lab) restarts() int { l.mu.Lock(); defer l.mu.Unlock(); return l.started }

// running is what a start of the program would run now.
func (l *lab) running() string {
	raw, err := os.ReadFile(filepath.Join(l.root, "current", "program"))
	if err != nil {
		l.t.Fatalf("there is no version to start: %v", err)
	}
	return string(raw)
}

func (l *lab) part(restarts bool) Part {
	return Part{
		Version: l.running(), Root: l.root, Restarts: restarts, Interrupts: restarts,
		Check: func(_ context.Context, folder string) error {
			raw, err := os.ReadFile(filepath.Join(folder, "program"))
			if err != nil || bytes.Contains(raw, []byte("broken")) {
				return errors.New("does not start")
			}
			return nil
		},
		Activate: func(context.Context) error { l.mu.Lock(); defer l.mu.Unlock(); l.started++; return nil },
		Healthy:  func(context.Context) error { l.mu.Lock(); defer l.mu.Unlock(); return l.healthy },
	}
}

func (l *lab) options(channel string, part Part) Options {
	return Options{
		Parts:     map[string]Part{channel: part},
		PublicKey: base64.StdEncoding.EncodeToString(l.private.Public().(ed25519.PublicKey)),
		Source:    "https://updates.test/stable", client: &http.Client{Transport: l.site},
	}
}

func (l *lab) start(o Options) *Module {
	l.t.Helper()
	m := New(o)
	must(l.t, m.Start(context.Background(), l))
	return m
}

type entry struct {
	name string
	kind byte
	body string
	link string
}

func archive(entries ...entry) []byte {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	w := tar.NewWriter(z)
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		w.WriteHeader(&tar.Header{Name: e.name, Typeflag: kind, Mode: 0o755, Size: int64(len(e.body)), Linkname: e.link})
		io.WriteString(w, e.body)
	}
	w.Close()
	z.Close()
	return out.Bytes()
}

// publish puts a version on the server. The change is applied before signing.
func (l *lab) publish(channel, version string, body []byte, change func(*Manifest)) Manifest {
	l.t.Helper()
	digest := sha256.Sum256(body)
	m := Manifest{
		Schema: 1, Channel: channel, Platform: platformOf(channel), Version: version, Released: time.Now(),
		Expires: time.Now().Add(30 * 24 * time.Hour), File: channel + "-" + version + ".tar.gz",
		Size: int64(len(body)), SHA256: hex.EncodeToString(digest[:]), Protocol: 1,
	}
	if change != nil {
		change(&m)
	}
	raw, err := Sign(m, l.private)
	must(l.t, err)
	folder := filepath.Join(l.site.folder, "stable", channel)
	must(l.t, os.MkdirAll(folder, 0o755))
	must(l.t, os.WriteFile(filepath.Join(folder, platformOf(channel)+".json"), raw, 0o644))
	must(l.t, os.WriteFile(filepath.Join(folder, m.File), body, 0o644))
	return m
}

func good(version string) []byte { return archive(entry{name: "program", body: version}) }

func (l *lab) ask(m *Module, command string, payload any) (contracts.UpdateStatus, *agentapi.Error) {
	l.t.Helper()
	raw, _ := json.Marshal(payload)
	out, fail := m.Handlers()[command](context.Background(), agentapi.Call{Command: command, Payload: raw})
	if fail != nil {
		return contracts.UpdateStatus{}, fail
	}
	s, _ := out.(contracts.UpdateStatus)
	// The answer comes after a second at the latest, also when the work goes on.
	// How long that takes is a matter of the computer and not of this test.
	for end := time.Now().Add(2 * time.Minute); (s.State == "checking" || s.State == "verifying") && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
		s = m.status(s.Channel)
	}
	return s, nil
}

func (l *lab) check(m *Module, channel string) contracts.UpdateStatus {
	l.t.Helper()
	s, fail := l.ask(m, "updates.check", map[string]any{"channel": channel})
	if fail != nil {
		l.t.Fatal(fail)
	}
	return s
}

func (l *lab) install(m *Module, channel, version string, agreed bool) *agentapi.Error {
	l.t.Helper()
	if _, fail := l.ask(m, "updates.install", map[string]any{
		"channel": channel, "version": version, "allowDisconnect": agreed,
	}); fail != nil {
		return fail
	}
	return <-l.result
}

func why(e *agentapi.Error) string {
	if e == nil {
		return ""
	}
	reason, _ := e.Params["reason"].(string)
	return e.Code + " " + reason
}

func reasonOf(s contracts.UpdateStatus) string {
	if s.ReasonCode == nil {
		return ""
	}
	return *s.ReasonCode
}

func (l *lab) installed() []string {
	entries, err := os.ReadDir(filepath.Join(l.root, "versions"))
	must(l.t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestE10_07ManifestsThatMustNotPass(t *testing.T) {
	stranger := newLab(t)
	for name, c := range map[string]struct {
		version string
		change  func(*Manifest)
		file    func(l *lab, raw []byte) []byte
		want    string
	}{
		"signed by somebody else": {version: "1.1.0", want: BadSignature, file: func(_ *lab, raw []byte) []byte {
			var e envelope
			json.Unmarshal(raw, &e)
			inner, _ := base64.StdEncoding.DecodeString(e.Manifest)
			var m Manifest
			json.Unmarshal(inner, &m)
			raw, _ = Sign(m, stranger.private)
			return raw
		}},
		"changed after signing": {version: "1.1.0", want: BadSignature, file: func(_ *lab, raw []byte) []byte {
			var e envelope
			json.Unmarshal(raw, &e)
			inner, _ := base64.StdEncoding.DecodeString(e.Manifest)
			e.Manifest = base64.StdEncoding.EncodeToString(bytes.Replace(inner, []byte("1.1.0"), []byte("1.2.0"), 1))
			raw, _ = json.Marshal(e)
			return raw
		}},
		"signature made for something else": {version: "1.1.0", want: BadSignature, file: func(l *lab, raw []byte) []byte {
			var e envelope
			json.Unmarshal(raw, &e)
			inner, _ := base64.StdEncoding.DecodeString(e.Manifest)
			e.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(l.private, inner))
			raw, _ = json.Marshal(e)
			return raw
		}},
		"no signature": {version: "1.1.0", want: BadSignature, file: func(*lab, []byte) []byte { return []byte(`{"manifest":"e30="}`) }},
		"not json":     {version: "1.1.0", want: BadManifest, file: func(*lab, []byte) []byte { return []byte("<html>") }},
		"endless": {version: "1.1.0", want: BadManifest, file: func(_ *lab, raw []byte) []byte {
			return append(raw, bytes.Repeat([]byte(" "), mostManifest)...)
		}},
		"older":           {version: "0.9.9", want: Older},
		"pre-release":     {version: "1.0.0-rc.1", want: Older},
		"other part":      {version: "1.1.0", want: WrongTarget, change: func(m *Manifest) { m.Channel = "app" }},
		"other system":    {version: "1.1.0", want: WrongTarget, change: func(m *Manifest) { m.Platform = "windows-arm" }},
		"any system":      {version: "1.1.0", want: WrongTarget, change: func(m *Manifest) { m.Platform = "any" }},
		"expired":         {version: "1.1.0", want: Expired, change: func(m *Manifest) { m.Expires = time.Now().Add(-time.Second) }},
		"without an end":  {version: "1.1.0", want: Expired, change: func(m *Manifest) { m.Expires = time.Time{} }},
		"other protocol":  {version: "1.1.0", want: Incompatible, change: func(m *Manifest) { m.Protocol = 2 }},
		"newer form":      {version: "1.1.0", want: Incompatible, change: func(m *Manifest) { m.Schema = 2 }},
		"skips a step":    {version: "3.0.0", want: Incompatible, change: func(m *Manifest) { m.UpgradeFrom = "2.0.0" }},
		"path as version": {version: "../../etc", want: BadManifest},
		"path as file":    {version: "1.1.0", want: BadManifest, change: func(m *Manifest) { m.File = "../../secret" }},
		"far too large":   {version: "1.1.0", want: BadManifest, change: func(m *Manifest) { m.Size = 1 << 40 }},
		"broken checksum": {version: "1.1.0", want: BadManifest, change: func(m *Manifest) { m.SHA256 = "abc" }},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			at := c.version
			if strings.Contains(at, "/") {
				at = "1.1.0"
			}
			l.publish("service", at, good("1.1.0"), func(m *Manifest) {
				m.Version = c.version
				if c.change != nil {
					c.change(m)
				}
			})
			if c.file != nil {
				path := filepath.Join(l.site.folder, "stable", "service", Platform()+".json")
				raw, err := os.ReadFile(path)
				must(t, err)
				must(t, os.WriteFile(path, c.file(l, raw), 0o644))
			}
			m := l.start(l.options("service", l.part(true)))
			defer m.Stop()
			s := l.check(m, "service")
			if reasonOf(s) != c.want || s.State != "rejected" || s.AvailableVersion != nil {
				t.Fatalf("got %s %s, want %s", s.State, reasonOf(s), c.want)
			}
			if fail := l.install(m, "service", c.version, true); fail == nil {
				t.Fatal("it could be installed all the same")
			}
			if l.running() != "1.0.0" || len(l.installed()) != 1 {
				t.Fatalf("the installation changed: %s, %v", l.running(), l.installed())
			}
		})
	}
}

func TestAnOldManifestCannotBeReplayed(t *testing.T) {
	l := newLab(t)
	m := l.start(l.options("service", l.part(true)))
	l.publish("service", "1.2.0", good("1.2.0"), nil)
	if s := l.check(m, "service"); s.State != "available" || *s.AvailableVersion != "1.2.0" || !*s.SignatureOk || !s.RequiresDisconnect {
		t.Fatalf("a good version was not offered: %+v", s)
	}
	m.Stop()
	// After a restart too, somebody serves an older one, correctly signed.
	l.publish("service", "1.1.0", good("1.1.0"), nil)
	m = l.start(l.options("service", l.part(true)))
	defer m.Stop()
	if s := m.status("service"); s.State != "available" {
		t.Fatalf("the offer did not survive the restart: %+v", s)
	}
	if s := l.check(m, "service"); reasonOf(s) != Older {
		t.Fatalf("got %+v", s)
	}
}

func TestWithoutKeyOrConsentNothingIsAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.publish("service", "1.1.0", good("1.1.0"), nil)
		for name, change := range map[string]func(*Options){
			KeyMissing:      func(o *Options) { o.PublicKey = "bm90IGEga2V5" },
			ConsentRequired: func(*Options) { l.consent = false },
			NotManagedHere:  func(o *Options) { o.Parts = map[string]Part{"service": {Version: "1.0.0"}} },
		} {
			o := l.options("service", l.part(true))
			change(&o)
			m := l.start(o)
			time.Sleep(72 * time.Hour)
			if s := l.check(m, "service"); s.State != "disabled" || reasonOf(s) != name || s.CurrentVersion != "1.0.0" {
				t.Errorf("%s: %+v", name, s)
			}
			for command, payload := range map[string]any{
				"updates.verify":  map[string]any{"channel": "service"},
				"updates.install": map[string]any{"channel": "service", "version": "1.1.0", "allowDisconnect": true},
			} {
				if _, fail := l.ask(m, command, payload); why(fail) != "UPDATE_REJECTED "+name {
					t.Errorf("%s with %s: %v", command, name, why(fail))
				}
			}
			m.Stop()
			l.set(func() { l.consent = true })
		}
		if n := l.site.requests(); n != 0 {
			t.Fatalf("%d requests were sent", n)
		}
	})
}

func TestWithConsentItLooksOnceADayAndSaysNothingAboutItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.consent = false })
		l.publish("service", "1.1.0", good("1.1.0"), nil)
		m := l.start(l.options("service", l.part(true)))
		defer m.Stop()
		time.Sleep(time.Hour)
		l.set(func() { l.consent = true })
		m.Observe("preferences.changed", nil)
		time.Sleep(10*24*time.Hour + time.Hour)
		if n := l.site.requests(); n < 9 || n > 11 {
			t.Fatalf("%d requests in ten days", n)
		}
		for _, r := range l.site.asked {
			if r.URL.String() != "https://updates.test/stable/service/"+Platform()+".json" {
				t.Fatalf("it asked for %s", r.URL)
			}
			for name, values := range r.Header {
				known := map[string]string{"User-Agent": "cavevpn", "Accept-Encoding": "identity"}
				if known[name] != strings.Join(values, ",") {
					t.Fatalf("it sent %s: %v", name, values)
				}
			}
		}
		if s := m.status("service"); s.State != "available" || l.running() != "1.0.0" || len(l.installed()) != 1 {
			t.Fatalf("it did more than look: %+v", s)
		}
	})
}

func TestE10_07AnActiveConnectionIsNeverEndedWithoutAnAnswer(t *testing.T) {
	l := newLab(t)
	l.publish("service", "1.1.0", good("1.1.0"), nil)
	m := l.start(l.options("service", l.part(true)))
	defer m.Stop()
	l.check(m, "service")
	for _, state := range []string{"EXIT_ACTIVE", "HOME_ACTIVE", "BLOCKED", "LOCAL_FILTERS", "PAUSED", "CONNECTING"} {
		l.set(func() { l.state = state })
		if fail := l.install(m, "service", "1.1.0", false); why(fail) != "BUSY "+Active || fail.NextAction != "choose-time" {
			t.Fatalf("%s: %v", state, why(fail))
		}
	}
	// The person connects while the package is on its way.
	l.set(func() { l.state = "OFF" })
	l.site.slow = func() { l.mu.Lock(); l.state = "EXIT_ACTIVE"; l.mu.Unlock() }
	if fail := l.install(m, "service", "1.1.0", false); why(fail) != "BUSY "+Active {
		t.Fatalf("got %v", why(fail))
	}
	if l.running() != "1.0.0" || l.restarts() != 0 {
		t.Fatal("the running version was touched")
	}
	if s := m.status("service"); s.State != "ready" {
		t.Fatalf("the checked version does not wait: %+v", s)
	}
	if fail := l.install(m, "service", "1.1.0", true); fail != nil {
		t.Fatal(why(fail))
	}
	if l.running() != "1.1.0" || l.restarts() != 1 {
		t.Fatalf("after the answer: %s, %d restarts", l.running(), l.restarts())
	}
	if s := m.status("service"); s.State != "installing" {
		t.Fatalf("the new version counts as proven: %+v", s)
	}
}

func TestPackagesThatMustNotPass(t *testing.T) {
	for name, c := range map[string]struct {
		body   []byte
		change func(*Manifest)
		want   string
	}{
		"checksum":         {good("1.1.0"), func(m *Manifest) { m.SHA256 = strings.Repeat("0", 64) }, Damaged},
		"longer":           {good("1.1.0"), func(m *Manifest) { m.Size -= 5 }, Damaged},
		"shorter":          {good("1.1.0"), func(m *Manifest) { m.Size += 5 }, Damaged},
		"no archive":       {[]byte("hello"), nil, Unsafe},
		"empty":            {archive(), nil, Unsafe},
		"leaves its box":   {archive(entry{name: "../outside", body: "x"}), nil, Unsafe},
		"absolute":         {archive(entry{name: "/tmp/outside", body: "x"}), nil, Unsafe},
		"drive letter":     {archive(entry{name: "C:evil", body: "x"}), nil, Unsafe},
		"link":             {archive(entry{name: "a", kind: tar.TypeSymlink, link: "/etc"}, entry{name: "a/b", body: "x"}), nil, Unsafe},
		"hard link":        {archive(entry{name: "a", kind: tar.TypeLink, link: "/etc/passwd"}), nil, Unsafe},
		"device":           {archive(entry{name: "a", kind: tar.TypeChar}), nil, Unsafe},
		"twice":            {archive(entry{name: "a", body: "x"}, entry{name: "a", body: "y"}), nil, Unsafe},
		"cut off":          {good("1.1.0")[:60], nil, Unsafe},
		"names its origin": {archive(entry{name: "program", body: "1.1.0"}, entry{name: originFile, body: "x"}), nil, Unsafe},
		"does not start":   {good("broken"), nil, CheckFailed},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.publish("service", "1.1.0", c.body, c.change)
			m := l.start(l.options("service", l.part(true)))
			defer m.Stop()
			l.check(m, "service")
			if fail := l.install(m, "service", "1.1.0", false); why(fail) != "UPDATE_REJECTED "+c.want {
				t.Fatalf("got %v, want %s", why(fail), c.want)
			}
			if l.running() != "1.0.0" || !slices.Equal(l.installed(), []string{"1.0.0"}) || l.restarts() != 0 {
				t.Fatalf("left behind: %v, running %s", l.installed(), l.running())
			}
			if s := m.status("service"); reasonOf(s) != c.want {
				t.Fatalf("status %+v", s)
			}
		})
	}
}

// Between the check of an offer and its download the person can pick another
// signed file. What was agreed to is installed, and the other one waits.
func TestAnotherOfferDoesNotChangeWhatIsInstalled(t *testing.T) {
	l := newLab(t)
	l.publish("atlas", "1.2.0", good("1.2.0"), nil)
	path := filepath.Join(l.site.folder, "stable", "atlas", platformOf("atlas")+".json")
	l.draft, _ = os.ReadFile(path)
	l.publish("atlas", "1.1.0", good("1.1.0"), nil)
	o := l.options("atlas", l.part(false))
	var m *Module
	o.step = func(place string) {
		if place != "chosen" {
			return
		}
		if s, fail := l.ask(m, "updates.verify", map[string]any{"channel": "atlas", "packageHandle": "picked"}); fail != nil || *s.AvailableVersion != "1.2.0" {
			t.Errorf("the other offer did not arrive: %+v %v", s, fail)
		}
	}
	m = l.start(o)
	l.check(m, "atlas")
	if fail := l.install(m, "atlas", "1.1.0", false); fail != nil {
		t.Fatal(why(fail))
	}
	if l.running() != "1.1.0" || slices.Contains(l.installed(), "1.2.0") {
		t.Fatalf("running %s, installed %v", l.running(), l.installed())
	}
	m.Stop()
	for range 2 { // now, and after a restart
		if s := m.status("atlas"); s.AvailableVersion == nil || *s.AvailableVersion != "1.2.0" {
			t.Fatalf("the newer offer is gone: %+v", s)
		}
		m = l.start(l.options("atlas", l.part(false)))
		m.Stop()
	}
}

// A folder that has the right name counts only if it came from the package
// that is on offer.
func TestAFolderFromAnotherPackageIsNotUsed(t *testing.T) {
	for name, origin := range map[string]string{"no origin": "", "another origin": strings.Repeat("0", 64)} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			folder := filepath.Join(l.root, "versions", "1.1.0")
			l.publish("service", "1.1.0", good("1.1.0"), nil)
			m := l.start(l.options("service", l.part(true)))
			defer m.Stop()
			must(t, os.Mkdir(folder, 0o755))
			must(t, os.WriteFile(filepath.Join(folder, "program"), []byte("something else"), 0o755))
			if origin != "" {
				must(t, os.WriteFile(filepath.Join(folder, originFile), []byte(origin), 0o644))
			}
			if s := l.check(m, "service"); s.State != "available" {
				t.Fatalf("it counts as checked: %+v", s)
			}
			if fail := l.install(m, "service", "1.1.0", false); fail != nil || l.running() != "1.1.0" {
				t.Fatalf("running %q, %v", l.running(), why(fail))
			}
		})
	}
}

func TestAPreparedVersionIsDownloadedOnce(t *testing.T) {
	l := newLab(t)
	l.publish("service", "1.1.0", good("1.1.0"), nil)
	m := l.start(l.options("service", l.part(true)))
	defer m.Stop()
	l.check(m, "service")
	if s, fail := l.ask(m, "updates.verify", map[string]any{"channel": "service"}); fail != nil || s.State != "ready" {
		t.Fatalf("%+v %v", s, why(fail))
	}
	before := l.site.requests()
	if fail := l.install(m, "service", "1.1.0", false); fail != nil || l.running() != "1.1.0" || l.site.requests() != before {
		t.Fatalf("running %s, %d more requests, %v", l.running(), l.site.requests()-before, why(fail))
	}
}

// Next to an unknown version every old and still signed one looks new.
func TestABuildWithoutAVersionTakesNoUpdates(t *testing.T) {
	for _, version := range []string{"0.0.0-dev", "0.0.0", "", "unknown"} {
		t.Run(version, func(t *testing.T) {
			l := newLab(t)
			l.publish("service", "1.1.0", good("1.1.0"), nil)
			l.draft, _ = os.ReadFile(filepath.Join(l.site.folder, "stable", "service", Platform()+".json"))
			part := l.part(true)
			part.Version = version
			m := l.start(l.options("service", part))
			defer m.Stop()
			if s := l.check(m, "service"); s.State != "disabled" || reasonOf(s) != VersionUnknown || s.AvailableVersion != nil {
				t.Fatalf("%+v", s)
			}
			if _, fail := l.ask(m, "updates.verify", map[string]any{"channel": "service", "packageHandle": "picked"}); why(fail) != "UPDATE_REJECTED "+VersionUnknown {
				t.Fatalf("a picked file: %v", why(fail))
			}
			if fail := l.install(m, "service", "1.1.0", false); why(fail) != "UPDATE_REJECTED "+VersionUnknown {
				t.Fatalf("installing: %v", why(fail))
			}
			if l.site.requests() != 0 || l.running() != "1.0.0" {
				t.Fatalf("%d requests, running %s", l.site.requests(), l.running())
			}
		})
	}
}

// endless answers a download with bytes that never stop.
type endless struct {
	http.RoundTripper
	sent atomic.Int64
}

func (e *endless) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Path, ".tar.gz") {
		return e.RoundTripper.RoundTrip(r)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(e), Request: r}, nil
}

func (e *endless) Read(p []byte) (int, error) {
	if e.sent.Add(int64(len(p))) > 64<<20 {
		return 0, io.EOF // enough to see it, and no full disk
	}
	return len(p), nil
}

func TestADownloadStopsAtTheSignedSize(t *testing.T) {
	l := newLab(t)
	l.publish("service", "1.1.0", good("1.1.0"), nil)
	o := l.options("service", l.part(true))
	server := &endless{RoundTripper: l.site}
	o.client = &http.Client{Transport: server}
	m := l.start(o)
	defer m.Stop()
	l.check(m, "service")
	if fail := l.install(m, "service", "1.1.0", false); why(fail) != "UPDATE_REJECTED "+Damaged {
		t.Fatalf("got %v", why(fail))
	}
	if n := server.sent.Load(); n > 1<<20 {
		t.Fatalf("read %d bytes of a package with a few hundred", n)
	}
}

// A small package can hold a huge file of zeros. The limit counts what the
// names announce, so nothing of the file that goes beyond it is written.
func TestAPackageCannotFillTheDisk(t *testing.T) {
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	w := tar.NewWriter(z)
	must(t, w.WriteHeader(&tar.Header{Name: "small", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}))
	must(t, errors.Join(func() error { _, err := w.Write([]byte("x")); return err }(), w.Flush()))
	must(t, w.WriteHeader(&tar.Header{Name: "huge", Typeflag: tar.TypeReg, Mode: 0o644, Size: mostUnpacked}))
	must(t, z.Close())
	folder := t.TempDir()
	file := filepath.Join(folder, "package")
	must(t, os.WriteFile(file, packed.Bytes(), 0o600))
	if err := unpack(file, filepath.Join(folder, "out")); !errors.Is(err, errUnsafe) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, "out", "small")); err != nil {
		t.Fatalf("the test does not reach the second file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, "out", "huge")); err == nil {
		t.Fatal("it started to write the huge file")
	}
}

func TestDataIsInstalledWithoutARestartAndOldVersionsGo(t *testing.T) {
	l := newLab(t)
	m := l.start(l.options("atlas", l.part(false)))
	defer m.Stop()
	l.set(func() { l.state = "EXIT_ACTIVE" }) // Data does not disturb a connection.
	for _, v := range []string{"1.1.0", "1.2.0"} {
		l.publish("atlas", v, good(v), nil)
		if s := l.check(m, "atlas"); s.State != "available" || s.RequiresDisconnect {
			t.Fatalf("%+v", s)
		}
		if s, fail := l.ask(m, "updates.verify", map[string]any{"channel": "atlas"}); fail != nil || s.State != "ready" || l.running() == v {
			t.Fatalf("verify: %+v %v", s, fail)
		}
		if fail := l.install(m, "atlas", v, false); fail != nil {
			t.Fatal(why(fail))
		}
		if s := m.status("atlas"); s.State != "idle" || s.CurrentVersion != v || l.running() != v {
			t.Fatalf("%+v, running %s", s, l.running())
		}
	}
	if got := l.installed(); !slices.Equal(got, []string{"1.1.0", "1.2.0"}) {
		t.Fatalf("installed %v", got)
	}

	// The next one does not work with this installation.
	l.publish("atlas", "1.3.0", good("1.3.0"), nil)
	l.check(m, "atlas")
	l.set(func() { l.healthy = errors.New("no") })
	if fail := l.install(m, "atlas", "1.3.0", false); why(fail) != "UPDATE_REJECTED "+HealthFailed {
		t.Fatal(why(fail))
	}
	if s := m.status("atlas"); s.State != "rolled-back" || s.CurrentVersion != "1.2.0" || l.running() != "1.2.0" {
		t.Fatalf("%+v, running %s", s, l.running())
	}
	l.set(func() { l.healthy = nil })
	if s := l.check(m, "atlas"); s.AvailableVersion != nil || s.State != "rolled-back" {
		t.Fatalf("the failed version is offered again: %+v", s)
	}
	l.publish("atlas", "1.3.1", good("1.3.1"), nil)
	if s := l.check(m, "atlas"); s.State != "available" {
		t.Fatalf("a repaired version is not offered: %+v", s)
	}
}

func TestANewServiceProvesItselfOrTheOldOneReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		step := func(v string) *Module {
			m := l.start(l.options("service", l.part(true)))
			l.publish("service", v, good(v), nil)
			l.check(m, "service")
			if fail := l.install(m, "service", v, false); fail != nil {
				t.Fatal(why(fail))
			}
			m.Stop() // The service manager restarts it.
			if Guard(l.data, "service", l.part(true)) {
				t.Fatal("the first start was already refused")
			}
			return l.start(l.options("service", l.part(true)))
		}
		m := step("1.1.0")
		time.Sleep(5 * time.Second)
		if s := m.status("service"); s.State != "installing" {
			t.Fatalf("proven after five seconds: %+v", s)
		}
		time.Sleep(time.Minute)
		if s := m.status("service"); s.State != "idle" || s.CurrentVersion != "1.1.0" {
			t.Fatalf("%+v", s)
		}
		m.Stop()

		// This one starts but does not work.
		l.set(func() { l.healthy = errors.New("no socket") })
		before := l.restarts()
		m = step("1.2.0")
		time.Sleep(3 * time.Minute)
		if l.running() != "1.1.0" || l.restarts() != before+2 {
			t.Fatalf("running %s after %d restarts", l.running(), l.restarts()-before)
		}
		m.Stop()
		m = l.start(l.options("service", l.part(true)))
		if s := m.status("service"); s.State != "rolled-back" || reasonOf(s) != HealthFailed || s.CurrentVersion != "1.1.0" {
			t.Fatalf("%+v", s)
		}
		m.Stop()

		// This one dies before it can judge itself.
		l.set(func() { l.healthy = nil })
		step("1.3.0").Stop()
		starts := 1
		for !Guard(l.data, "service", l.part(true)) {
			if starts++; starts > 10 {
				t.Fatal("it would start for ever")
			}
		}
		if l.running() != "1.1.0" || starts != mostStarts {
			t.Fatalf("running %s after %d starts", l.running(), starts)
		}
		if Guard(l.data, "service", l.part(true)) {
			t.Fatal("the old version is on trial now")
		}
	})
}

func TestAPickedManifestIsCheckedWithoutTheNetwork(t *testing.T) {
	l := newLab(t)
	l.set(func() { l.consent = false })
	l.publish("service", "1.1.0", good("1.1.0"), nil)
	path := filepath.Join(l.site.folder, "stable", "service", Platform()+".json")
	l.draft, _ = os.ReadFile(path)
	m := l.start(l.options("service", l.part(true)))
	defer m.Stop()
	verify := func() (contracts.UpdateStatus, *agentapi.Error) {
		return l.ask(m, "updates.verify", map[string]any{"channel": "service", "packageHandle": "picked"})
	}
	if s, fail := verify(); fail != nil || !*s.SignatureOk || *s.AvailableVersion != "1.1.0" {
		t.Fatalf("%+v %v", s, fail)
	}
	l.draft = bytes.Replace(l.draft, []byte(`"signature":"`), []byte(`"signature":"AAAA`), 1)
	if _, fail := verify(); why(fail) != "UPDATE_REJECTED "+BadSignature {
		t.Fatal(why(fail))
	}
	if l.site.requests() != 0 {
		t.Fatal("the network was used")
	}
}

func TestTheClientStaysOnTLSAndOutOfTheHomeNetwork(t *testing.T) {
	for text, want := range map[string]bool{
		"93.184.216.34": true, "2606:2800:220:1::1": true, "127.0.0.1": false, "::1": false, "192.168.1.1": false,
		"10.1.2.3": false, "172.16.0.1": false, "169.254.169.254": false, "fe80::1": false, "fd00::1": false,
		"100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false,
	} {
		if public(netip.MustParseAddr(text)) != want {
			t.Errorf("%s: %v", text, !want)
		}
	}
	reached := 0
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached++ }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	defer secure.Close()
	try := func(allowed func(netip.Addr) bool) error {
		client := newClient(allowed)
		client.Transport.(*http.Transport).TLSClientConfig.RootCAs = secure.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
		response, err := client.Get(secure.URL)
		if err == nil {
			response.Body.Close()
		}
		return err
	}
	if err := try(func(netip.Addr) bool { return true }); err == nil || !strings.Contains(err.Error(), "redirect refused") || reached != 0 {
		t.Fatalf("it followed a redirect without TLS: %v", err)
	}
	if err := try(public); err == nil || !strings.Contains(err.Error(), "address refused") {
		t.Fatalf("it talked to this computer: %v", err)
	}
}

// Every place where an installation can be interrupted, in order.
var places = []string{"download-open", "downloaded", "unpacked", "checked", "staged", "noted", "switched", "activated", "committed"}

func TestE13_02AStopAtAnyPointLeavesAWorkingVersion(t *testing.T) {
	if os.Getenv("CAVEVPN_STOP_AT") != "" {
		interrupted(t)
		return
	}
	for _, channel := range []string{"service", "atlas"} {
		for _, place := range places {
			if channel == "service" && place == "committed" {
				continue // That happens after its restart.
			}
			t.Run(channel+"/"+place, func(t *testing.T) {
				t.Parallel()
				l := newLab(t)
				restarts := channel == "service"
				l.publish(channel, "1.1.0", good("1.1.0"), nil)
				// Another process does the installation and is gone from one
				// moment to the next.
				child := exec.Command(os.Args[0], "-test.run=^TestE13_02AStopAtAnyPointLeavesAWorkingVersion$")
				child.Env = append(os.Environ(), "CAVEVPN_STOP_AT="+place, "CAVEVPN_CHANNEL="+channel, "CAVEVPN_SITE="+l.site.folder,
					"CAVEVPN_DATA="+l.data, "CAVEVPN_ROOT="+l.root,
					"CAVEVPN_PUBLIC="+base64.StdEncoding.EncodeToString(l.private.Public().(ed25519.PublicKey)))
				out, err := child.CombinedOutput()
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 77 {
					t.Fatalf("the other process did not stop there: %v\n%s", err, out)
				}

				v := l.running()
				moved := slices.Index(places, place) >= slices.Index(places, "switched")
				if (v == "1.1.0") != moved {
					t.Fatalf("running %s", v)
				}
				if Guard(l.data, channel, l.part(restarts)) {
					t.Fatal("a healthy version was sent back")
				}
				m := l.start(l.options(channel, l.part(restarts)))
				defer m.Stop()
				if !moved {
					// Nothing happened. Trying again works.
					if s := m.status(channel); s.CurrentVersion != "1.0.0" || s.AvailableVersion == nil || s.State == "installing" {
						t.Fatalf("%+v", s)
					}
					if fail := l.install(m, channel, "1.1.0", false); fail != nil || l.running() != "1.1.0" {
						t.Fatalf("the second try failed: %v", why(fail))
					}
				}
				for _, name := range l.installed() {
					if strings.HasPrefix(name, stagingPrefix) {
						t.Fatalf("unfinished work was left: %v", l.installed())
					}
				}
				if !slices.Contains(l.installed(), "1.0.0") {
					t.Fatal("there is no way back")
				}
			})
		}
	}
}

func interrupted(t *testing.T) {
	key, _ := base64.StdEncoding.DecodeString(os.Getenv("CAVEVPN_PUBLIC"))
	l := &lab{t: t, site: &site{folder: os.Getenv("CAVEVPN_SITE")}, data: os.Getenv("CAVEVPN_DATA"),
		root: os.Getenv("CAVEVPN_ROOT"), state: "OFF", consent: true, result: make(chan *agentapi.Error, 1)}
	channel := os.Getenv("CAVEVPN_CHANNEL")
	m := New(Options{
		Parts:     map[string]Part{channel: l.part(channel == "service")},
		PublicKey: base64.StdEncoding.EncodeToString(key), Source: "https://updates.test/stable",
		client: &http.Client{Transport: l.site},
		step: func(name string) {
			if name == os.Getenv("CAVEVPN_STOP_AT") {
				os.Exit(77) // no deferred function runs, like a power cut
			}
		},
	})
	must(t, m.Start(context.Background(), l))
	l.check(m, channel)
	t.Fatalf("it went on to the end: %v", why(l.install(m, channel, "1.1.0", false)))
}

func TestVersionsAreOrderedLikeTheirNumbers(t *testing.T) {
	order := []string{"0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-rc.2", "1.0.0-rc.11", "1.0.0", "1.0.10", "1.2.0", "10.0.0"}
	for i := range order {
		for j := range order {
			if newer(order[i], order[j]) != (i > j) {
				t.Errorf("%s and %s", order[i], order[j])
			}
		}
	}
	for _, bad := range []string{"", "1", "1.2", "01.2.3", "1.2.3.4", "1.2.-3", "v1.2.3", "1.2.3-", "1.2.3-a/b", "1.2.99999999999"} {
		if _, ok := parseVersion(bad); ok {
			t.Errorf("%q passes as a version", bad)
		}
	}
}
