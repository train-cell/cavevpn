//go:build !windows

package enginetest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/canary"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/telemetry"
	"github.com/train-cell/cavevpn/internal/updates"
)

// Made-up things that a person has or does. Each of them is only here.
const (
	exitLabel   = "Quokka server"
	exitHost    = "203.0.113.171"
	exitSeen    = "198.51.100.171"
	profileText = "Numbat evenings"
	blockedName = "wombat.personal.example"
	freedName   = "bilby.exception.example"
	askedName   = "potoroo.visited.example"
	wifiName    = "Echidna Cafe"
	wifiID      = "net-echidna-171"
	lanDevice   = "192.168.77.171"
	homePlace   = "gr-numbatville"
	modelURL    = "http://127.0.0.1:17171"
	modelName   = "kultarr:7b"
	speedServer = "dunnart.speed.example"
	whoAmI      = "ip.antechinus.example"
	adminWord   = "correct-horse-planigale"
	faultText   = "dial udp 203.0.113.172 on iface-bettong"
	panicText   = "a value of ningaui.example"
)

// everything is what is looked for, and where it belongs. "ann" and "bob" are
// what their apps hear.
func everything(private, shared string) []canary.Mark {
	settings := []string{"file agent.db", "file agent.db-wal", "file agent.db.backup"}
	and := func(more ...string) []string { return append(slices.Clone(settings), more...) }
	return []canary.Mark{
		{Name: "private key", Value: private},
		{Name: "shared key", Value: shared},
		{Name: "password", Value: adminWord},
		{Name: "text of a fault", Value: faultText},
		{Name: "text of a panic", Value: panicText},
		{Name: "a name that was looked up", Value: askedName, Home: []string{"ann answer dns.explain"}},
		{Name: "address of the server", Value: exitHost},
		{Name: "address that websites see", Value: exitSeen, Home: []string{"ann answer health.run"}},
		{Name: "name of an exit", Value: exitLabel, Home: and("ann answer exits.")},
		{Name: "name of a profile", Value: profileText, Home: and("ann answer profiles.", "ann answer policy.preview")},
		{Name: "a blocked name", Value: blockedName, Home: and("ann answer personalRules.", "bob answer personalRules.")},
		{Name: "a name let through", Value: freedName, Home: and("ann answer exceptions.", "bob answer exceptions.")},
		{Name: "name of the network", Value: wifiName, Home: []string{"ann answer networks.list", "bob answer networks.list"}},
		{Name: "ID of the network", Value: wifiID, Home: []string{"ann answer networks.list", "bob answer networks.list", "ann answer speed.", "ann event speed."}},
		{Name: "a device at home", Value: lanDevice, Home: and("ann answer service.status", "bob answer service.status", "ann answer policy.preview")},
		{Name: "the place somebody is at", Value: homePlace, Home: and("ann answer preferences.patch", "ann answer service.status", "ann event preferences.changed")},
		{Name: "the model", Value: modelName, Home: and("ann answer preferences.patch", "ann answer service.status", "ann event preferences.changed", "ann event advice.answered", "model")},
		{Name: "address of the model", Value: modelURL, Home: and("ann answer preferences.patch", "ann answer service.status", "ann event preferences.changed", "model")},
		{Name: "server that measures", Value: speedServer, Home: and("ann answer preferences.patch", "ann answer service.status", "ann event preferences.changed", "ann answer speed.", "ann event speed.")},
		// This one is the same for everybody at the computer.
		{Name: "service that says the address", Value: whoAmI, Home: and("ann answer preferences.patch", "ann answer service.status", "ann event preferences.changed", "bob answer service.status", "bob event preferences.changed")},
	}
}

// output is what the process prints until the returned function is called.
func output(t *testing.T) (read func() []byte) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	err0, out0, log0 := os.Stderr, os.Stdout, log.Writer()
	os.Stderr, os.Stdout = f, f
	log.SetOutput(f)
	back := func() { os.Stderr, os.Stdout = err0, out0; log.SetOutput(log0) }
	t.Cleanup(back)
	return func() []byte {
		back()
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
}

// everywhere lets a person do everything the agent offers, with made-up names,
// and looks for them in all that the agent leaves, sends and prints. plant adds
// a fault to the module that stands for the gateway.
func everywhere(t *testing.T, plant func(w *world, m *module)) *canary.Search {
	var search *canary.Search
	printed := output(t)
	in(t, func(w *world) {
		file := wg(exitHost+":51820", "")
		shared, _ := key()
		file = strings.Replace(file, "[Peer]\n", fmt.Sprintln("[Peer]\nPresharedKey =", shared), 1)
		search = canary.New(everything(strings.Fields(strings.SplitAfter(file, "PrivateKey = ")[1])[0], shared)...)
		names := map[string]string{ann: "ann ", bob: "bob "}
		w.heard = func(who, what string, b []byte) { search.Look(names[who]+what, b) }

		// What stands for the gateway repeats nothing, and breaks once.
		m := &module{name: "gateway"}
		m.handlers = map[string]agentapi.Handler{
			"gatewayAdmin.request": func(context.Context, agentapi.Call) (any, *agentapi.Error) {
				var r any
				_ = json.Unmarshal(w.reg.Commands["gatewayAdmin.request"].Example.Response, &r)
				return r, nil
			},
			"gatewayAdmin.close": func(context.Context, agentapi.Call) (any, *agentapi.Error) { return nil, agentapi.Fail("INTERNAL") },
			"gateway.leave":      func(context.Context, agentapi.Call) (any, *agentapi.Error) { panic(panicText) },
		}
		w.remembers()
		numbers := telemetry.New(telemetry.Options{Counters: &late{w: w}, Began: func() (agentapi.Counters, bool) { return w.eng.Began() }, FilterAge: func() (time.Duration, bool) { return w.eng.FilterAge() },
			ClearAudit: func(ctx context.Context) error { return w.eng.ClearAudit(ctx) }, ForgetSpeed: func() { w.eng.ForgetSpeed() }, Status: func() contracts.ServiceStatus { return w.eng.Status() }})
		w.modules, w.archive = []agentapi.Module{numbers, updates.New(updates.Options{}), m}, numbers
		fault := errors.New(faultText)
		w.download = func(filters.Source, string) (*filters.List, error) { return nil, fault }
		w.modelSays("STATE EXIT_ACTIVE\nYou are connected.", time.Second)

		w.start()
		a, b := w.app(ann), w.app(bob)
		a.watch(true)
		b.watch(true)
		w.os.move(platform.NetworkInfo{ID: wifiID, Label: wifiName, Kind: "wifi"})
		time.Sleep(time.Second)
		a.ask("networks.list", set{})
		b.ask("networks.list", set{})
		a.ask("preferences.patch", set{"historyEnabled": true, "homeLocationId": homePlace, "localModelUrl": modelURL, "localModelName": modelName,
			"speedServer": set{"kind": "librespeed", "url": "https://" + speedServer + "/"}, "exitIpVerifierUrl": "https://" + whoAmI + "/"})
		a.addExitWith(exitLabel, file)
		a.addProfile("p1", set{"displayName": profileText})
		a.ask("profiles.list", set{})
		a.exits()
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.ask("personalRules.add", set{"domain": blockedName, "includeSubdomains": true})
		a.ask("exceptions.add", set{"domain": freedName, "includeSubdomains": false, "categories": []string{"ads"}, "minutes": 60})
		for _, who := range []*app{a, b} {
			who.ask("personalRules.list", set{})
			who.ask("exceptions.list", set{})
		}

		a.op(a.ask("exits.measure", set{}))

		w.address[true] = netip.MustParseAddr(exitSeen)
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
		a.ask("dns.explain", set{"name": askedName})
		a.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": true})
		b.ask("health.run", set{"checks": []string{}, "revealExitIp": false})
		a.ask("advice.ask", set{"topic": "state", "language": "en"})
		a.ask("advice.ask", set{"topic": "exits", "language": "el"})
		w.fast(true)
		a.wantOp(a.op(a.ask("speed.run", set{})), "ok", "")
		a.ask("speed.results", set{})
		b.ask("speed.results", set{})
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule(lanDevice, "any-lan", nil)})
		a.op(a.apply(pv))

		// Everything outside fails now, and says more than anybody may repeat.
		a.op(a.ask("filters.update", set{"category": "ads", "sourceId": filters.Sources("ads")[0].ID}))
		w.mu.Lock()
		w.addrErr, w.probeErr = fault, fault
		w.mu.Unlock()
		time.Sleep(11 * time.Minute)
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Activate" || step == "Prepare" {
				return fmt.Errorf("%s: %w", step, fault)
			}
			return nil
		})
		a.op(a.ask("connection.disconnect", set{}))
		a.op(a.ask("connection.connect", set{"profileId": "p1"}))
		rev := a.snap().Revision
		leave := w.reg.Commands["gateway.leave"].Example.Request
		if f := a.send("gateway.leave", leave, "a-key-to-leave", &rev); f.Error == nil {
			t.Error("the module did not break")
		}
		var admin map[string]any
		_ = json.Unmarshal(w.reg.Commands["gatewayAdmin.request"].Example.Request, &admin)
		admin["body"] = set{"password": adminWord}
		a.ask("gatewayAdmin.request", admin)
		a.ask("exits.inspect", set{"format": "wireguard", "content": strings.Replace(file, "AllowedIPs", "PostUp = "+faultText+"\nAllowedIPs", 1)})
		if plant != nil {
			plant(w, m)
		}

		// What a person gives away to somebody who helps.
		report := a.ask("diagnostics.preview", set{"includeRecentCodes": true})
		saved := []byte(a.ask("diagnostics.save", set{"previewId": report["previewId"]})["content"].(string))
		search.Look("report", saved)
		if b, err := os.ReadFile("../../../packages/contracts/files/diagnostics-report.schema.json"); err != nil {
			t.Error(err)
		} else if form, err := schema.Compile(b); err != nil || form.ValidateJSON(saved) != nil {
			t.Errorf("the report does not fit its schema: %v\n%s", err, saved)
		}
		for _, who := range []*app{a, b} {
			who.ask("service.status", set{})
			who.ask("core.snapshot", set{})
			who.ask("audit.list", set{})
			who.ask("recovery.inspect", set{})
			who.ask("filters.list", set{})
			who.ask("capabilities.get", set{})
			who.ask("profiles.list", set{})
			who.ask("exits.list", set{})
			for _, window := range []string{"session", "24h", "7d"} {
				who.ask("metrics.summary", set{"window": window})
			}
		}
		time.Sleep(25 * time.Hour)
		synctest.Wait()
		for _, p := range w.prompts {
			search.Look("model", []byte(p))
		}
		look := func() {
			t.Helper()
			if err := search.Files(w.dir); err != nil {
				t.Error(err)
			}
		}
		look() // with the journal file of the database next to it
		w.stop()
		look()
		w.modules, w.archive = nil, nil
		w.start()
	})
	search.Look("output", printed())
	return search
}

func digestOf(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

func TestMadeUpNamesStayWhereTheyBelong(t *testing.T) {
	s := everywhere(t, nil)
	for _, stray := range s.Strays() {
		t.Error(stray)
	}
	if names := s.Unseen(); len(names) > 0 {
		t.Errorf("never used: %q", names)
	}
	for _, place := range []string{"file agent.db", "file " + engine.BackupFile, "file " + engine.JournalFile, "file history.db", "report", "output", "model", "ann error of", "bob event connection.state", "ann answer audit.list", "ann answer metrics.summary"} {
		if !s.Looked(place) {
			t.Errorf("nobody looked at %s", place)
		}
	}
}

// The same with a fault in every kind of place. A search that finds nothing is
// worth something only if it finds these.
func TestTheSearchNotices(t *testing.T) {
	for place, plant := range map[string]func(w *world, m *module){
		"a blocked name (itself) in file notes": func(w *world, m *module) {
			_ = os.WriteFile(m.host.DataDir()+"/notes", []byte("last: "+blockedName), 0o600)
		},
		"a name that was looked up (its digest in hexadecimal) in file notes": func(w *world, m *module) {
			_ = os.WriteFile(m.host.DataDir()+"/notes", []byte("last: "+digestOf(askedName)), 0o600)
		},
		"address of the server (itself) in output": func(*world, *module) { slog.Info("connected", "to", exitHost) },
		"text of a fault (itself) in output":       func(*world, *module) { fmt.Fprintln(os.Stderr, "cavevpn-agent:", faultText) },
		"name of an exit (itself) in bob event operation.progress": func(w *world, m *module) {
			m.host.Publish("operation.progress", contracts.Operation{OperationID: exitLabel, Type: "connect", Stage: "done", Result: "ok", StartedAt: "2026-12-29T10:00:00Z"})
		},
		"address that websites see (itself) in ann error of gatewayAdmin.close": func(w *world, m *module) {
			a := w.app(ann)
			m.handlers["gatewayAdmin.close"] = func(context.Context, agentapi.Call) (any, *agentapi.Error) {
				return nil, &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"at": exitSeen}}
			}
			a.try("gatewayAdmin.close", json.RawMessage(w.reg.Commands["gatewayAdmin.close"].Example.Request))
		},
	} {
		t.Run(place, func(t *testing.T) {
			if got := everywhere(t, plant).Strays(); !slices.Contains(got, place) {
				t.Errorf("it noticed only %q", got)
			}
		})
	}
}
