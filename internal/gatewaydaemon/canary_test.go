package gatewaydaemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/train-cell/cavevpn/internal/canary"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Made-up things of the people behind a gateway. Each of them is only here.
const (
	deviceName = "Quokka laptop"
	groupName  = "Numbat room"
	freedName  = "bilby.exception.example"
	askedName  = "potoroo.visited.example"
	lanDevice  = "192.168.77.171"
	whoAmI     = "ip.antechinus.example"
	exitSeen   = "198.51.100.171"
	faultText  = "dial udp 203.0.113.172 on iface-bettong"
)

type printed struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (p *printed) Write(b []byte) (int, error) { p.mu.Lock(); defer p.mu.Unlock(); return p.b.Write(b) }
func (p *printed) all() []byte                 { p.mu.Lock(); defer p.mu.Unlock(); return bytes.Clone(p.b.Bytes()) }

// everywhere does what an owner and a device can do, with made-up names, and
// looks for them in all that the gateway leaves, answers and prints. The kernel
// is a pretended one, so what WireGuard, nftables and Unbound keep is not here.
func everywhere(t *testing.T, plant func(g *gateway, logs *slog.Logger)) *canary.Search {
	t.Helper()
	logs := &printed{}
	g := &gateway{t: t, h: nettest.StartFor(t), dir: t.TempDir(), clock: &clock{}, log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	g.run()
	defer func() { g.stop() }()
	g.h.Kernel.Outside(func() (nethelper.ExitIP, error) {
		return nethelper.ExitIP{V4: netip.MustParseAddr(exitSeen)}, nil
	})
	private := bytes.Repeat([]byte{0x5a}, 32)
	if _, err := g.h.Root.SaveExit(context.Background(), nethelper.ExitSaveArgs{Exit: nettest.Exit("ex-1"), PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	code := g.code()
	s := g.screen()
	s.session(s.do("POST", "/v1/setup", map[string]string{"code": code, "password": password, "label": "Home"}))

	store := func(more ...string) []string { return append([]string{"file gateway.db"}, more...) }
	search := canary.New(
		canary.Mark{Name: "password", Value: password},
		canary.Mark{Name: "setup code", Value: code},
		canary.Mark{Name: "token of the session", Value: s.csrf, Random: true},
		canary.Mark{Name: "text of a fault", Value: faultText},
		canary.Mark{Name: "a name that was looked up", Value: askedName},
		canary.Mark{Name: "a name let through", Value: freedName, Home: store("answer GET /v1/status", "answer GET /v1/filters", "answer GET /v1/policy", "answer GET /v1/changes", "answer POST /v1/changes", "answer POST /v1/backups")},
		canary.Mark{Name: "a device", Value: deviceName, Home: store("answer GET /v1/devices", "answer POST /v1/enrollments", "answer GET /v1/enrollments", "answer GET /v1/self", "answer POST /v1/self", "answer POST /v1/backups")},
		canary.Mark{Name: "a group", Value: groupName, Home: store("answer GET /v1/status", "answer GET /v1/groups", "answer GET /v1/policy", "answer GET /v1/changes", "answer POST /v1/changes", "answer POST /v1/backups")},
		canary.Mark{Name: "a device at home", Value: lanDevice, Home: store("answer GET /v1/policy", "answer GET /v1/groups", "answer GET /v1/changes", "answer POST /v1/changes", "answer POST /v1/backups")},
		canary.Mark{Name: "service that says the address", Value: whoAmI, Home: store("answer GET /v1/policy", "answer GET /v1/profiles", "answer GET /v1/exits", "answer GET /v1/status", "answer GET /v1/changes", "answer POST /v1/changes", "answer POST /v1/backups")},
		canary.Mark{Name: "address that websites see", Value: exitSeen, Home: []string{"answer POST /v1/profiles/", "answer GET /v1/exits"}},
	)
	do := func(who *screen, method, path string, body any) answer {
		t.Helper()
		a := who.do(method, path, body)
		search.Look("answer "+method+" "+path, a.body)
		return a
	}
	change := func(q map[string]any) {
		t.Helper()
		var v struct{ ChangeID string }
		s.do("POST", "/v1/changes/preview", q, "If-Match", s.revision()).is(201, "").into(&v)
		do(s, "GET", "/v1/changes/current", nil)
		do(s, "POST", "/v1/changes/"+v.ChangeID+"/apply", nil).is(200, "")
		do(s, "POST", "/v1/changes/"+v.ChangeID+"/confirm", nil)
	}

	do(s, "PUT", "/v1/settings", map[string]any{"historyEnabled": true}).is(200, "")
	_, addr := s.join(deviceName, nettest.Key(10))
	change(map[string]any{"kind": "exception.add", "domain": freedName, "category": "ads", "minutes": 30})
	change(map[string]any{"kind": "rule.add", "groupId": "home", "destination": lanDevice, "service": map[string]any{"protocol": "tcp", "port": 8009}, "reason": "test", "minutes": 60})
	change(map[string]any{"kind": "verifier.set", "url": "https://" + whoAmI + "/"})
	change(map[string]any{"kind": "profile.create", "name": "Away", "mode": "GATEWAY_EXIT", "exitId": "ex-1", "filters": netstate.Categories, "combined": true})
	var l struct{ Profiles []struct{ ID string } }
	do(s, "GET", "/v1/profiles", nil).is(200, "").into(&l)
	away := l.Profiles[len(l.Profiles)-1].ID
	change(map[string]any{"kind": "group.create", "name": groupName, "profileId": away})
	do(s, "POST", "/v1/filters/explain", map[string]string{"domain": askedName, "profileId": "home"}).is(200, "")
	do(s, "POST", "/v1/profiles/"+away+"/check", nil).is(200, "")
	g.from.is(addr)
	do(g.inside(), "GET", "/v1/self/health", nil).is(200, "")
	do(g.screen(), "POST", "/v1/session", map[string]string{"password": password + "x"})

	// What the kernel and the services outside say when they fail stays there.
	g.h.Kernel.Outside(func() (nethelper.ExitIP, error) { return nethelper.ExitIP{}, errors.New(faultText) })
	do(s, "POST", "/v1/profiles/"+away+"/check", nil)
	for _, step := range []string{"rules", "resolvers", "exceptions"} {
		g.h.Kernel.Fail(step, true)
		var v struct{ ChangeID string }
		if a := s.do("POST", "/v1/changes/preview", map[string]any{"kind": "exception.add", "domain": "other-" + freedName, "category": "ads", "minutes": 30}, "If-Match", s.revision()); a.status == 201 {
			a.into(&v)
			do(s, "POST", "/v1/changes/"+v.ChangeID+"/apply", nil)
		}
		g.h.Kernel.Fail(step, false)
	}
	if plant != nil {
		plant(g, g.log)
	}
	for _, path := range []string{"identity", "session", "status", "capabilities", "devices", "groups", "profiles", "exits", "policy", "filters", "resolvers", "metrics/summary", "metrics/summary?window=24h", "audit", "settings", "events/next"} {
		do(s, "GET", "/v1/"+path, nil).is(200, "")
	}
	do(s, "POST", "/v1/backups", nil).is(200, "")
	look := func() {
		t.Helper()
		if err := search.Files(g.dir); err != nil {
			t.Error(err)
		}
	}
	look()
	g.stop()
	look()
	search.Look("output", logs.all())
	return search
}

func (s *screen) revision() string {
	s.g.t.Helper()
	var p struct{ Revision json.Number }
	s.do("GET", "/v1/policy", nil).is(200, "").into(&p)
	return p.Revision.String()
}

func TestMadeUpNamesStayWhereTheyBelong(t *testing.T) {
	s := everywhere(t, nil)
	for _, stray := range s.Strays() {
		t.Error(stray)
	}
	if names := s.Unseen(); len(names) > 0 {
		t.Errorf("never used: %q", names)
	}
	for _, place := range []string{"file gateway.db", "file history.db", "output", "answer GET /v1/audit", "answer GET /v1/metrics/summary"} {
		if !s.Looked(place) {
			t.Errorf("nobody looked at %s", place)
		}
	}
}

// A search that finds nothing is worth something only if it finds these.
func TestTheSearchNotices(t *testing.T) {
	for place, plant := range map[string]func(g *gateway, logs *slog.Logger){
		"a name that was looked up (itself) in file queries.log": func(g *gateway, _ *slog.Logger) {
			_ = os.WriteFile(filepath.Join(g.dir, "queries.log"), []byte("query "+askedName), 0o600)
		},
		"a device (itself) in output":        func(_ *gateway, logs *slog.Logger) { logs.Error("a peer is gone", "name", deviceName) },
		"text of a fault (itself) in output": func(_ *gateway, logs *slog.Logger) { logs.Error("failed", "err", errors.New(faultText)) },
	} {
		t.Run(strings.ReplaceAll(place, " ", "_"), func(t *testing.T) {
			if got := everywhere(t, plant).Strays(); !slices.Contains(got, place) {
				t.Errorf("it noticed only %q", got)
			}
		})
	}
}
