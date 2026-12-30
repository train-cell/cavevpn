package enginetest

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
)

// module is a part that somebody else wrote.
type module struct {
	name     string
	handlers map[string]agentapi.Handler
	host     agentapi.Host
	mu       sync.Mutex
	saw      []string
	probes   []agentapi.Probe
	wakes    int
	observe  func()
}

func (m *module) Name() string                                   { return m.name }
func (m *module) Handlers() map[string]agentapi.Handler          { return m.handlers }
func (m *module) Start(_ context.Context, h agentapi.Host) error { m.host = h; return nil }
func (m *module) Stop() error                                    { return nil }
func (m *module) Wake()                                          { m.mu.Lock(); m.wakes++; m.mu.Unlock() }
func (m *module) Observe(event string, data any) {
	if m.observe != nil {
		m.observe()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := data.(contracts.Snapshot); ok {
		event = s.State
	}
	if p, ok := data.(contracts.PolicySettledEvent); ok {
		event += " " + p.Outcome
	}
	m.saw = append(m.saw, event)
}
func (m *module) ObserveProbe(p agentapi.Probe) {
	m.mu.Lock()
	m.probes = append(m.probes, p)
	m.mu.Unlock()
}

// With local filters nobody at the exit answers for one family alone. The check
// passes all the same, and the few milliseconds it takes are the work of this
// computer. As a round trip that number would be false.
func TestACheckWithoutAnAnswerIsNoRoundTrip(t *testing.T) {
	in(t, func(w *world) {
		m := &module{name: "m"}
		w.modules = append(w.modules, m)
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		count := func(check string) (n int) {
			synctest.Wait() // a module hears of it a moment later
			m.mu.Lock()
			defer m.mu.Unlock()
			for _, p := range m.probes {
				if p.Check == check {
					n++
				}
			}
			return n
		}
		look := func() { a.ask("health.run", set{"checks": []string{"egressV4"}}) }
		n := count("egressV4")
		look()
		if count("egressV4") != n+1 {
			t.Fatal("an answered check is not counted, so this proves nothing")
		}
		w.os.set(func(o *fakeOS) {
			o.broken["egressV4"] = platform.Finding{Status: "pass", ReasonCode: "FAMILY_NOT_ANSWERED"}
		})
		tunnel := count("tunnel")
		time.Sleep(2 * time.Second) // sooner, the last result is given again
		look()
		if count("egressV4") != n+1 || count("tunnel") != tunnel+1 {
			t.Errorf("%d round trips instead of %d", count("egressV4"), n+1)
		}
		if s := a.snap(); s.Checks.EgressV4 != "pass" {
			t.Errorf("the check itself says %s", s.Checks.EgressV4)
		}
	})
}

func TestModulesSeeWhatHappens(t *testing.T) {
	in(t, func(w *world) {
		slow, bad := &module{name: "slow"}, &module{name: "bad"}
		good := &module{name: "good"}
		over := make(chan struct{})
		defer close(over)
		slow.observe = func() { <-over }
		bad.observe = func() { panic("a mistake") }
		w.modules = []agentapi.Module{slow, bad, good}
		w.start()
		a := w.app(ann)
		a.watch(false)
		synctest.Wait()
		if good.wakes != 0 || good.host.(agentapi.Attention).Watched() {
			t.Error("woken by a hidden window")
		}
		a.watch(true)
		synctest.Wait()
		if good.wakes != 1 || !good.host.(agentapi.Attention).Watched() {
			t.Errorf("woken %d times", good.wakes)
		}
		a.addExit("Athens", athens)
		a.addProfile("p1", nil)
		begin := time.Now()
		a.wantOp(a.connect("p1"), "ok", "")
		if took := time.Since(begin); took > time.Second {
			t.Errorf("a slow module held it up for %v", took)
		}
		a.until("EXIT_ACTIVE")
		synctest.Wait()
		good.mu.Lock()
		defer good.mu.Unlock()
		var states []string
		for _, s := range good.saw {
			if strings.ToUpper(s) == s {
				states = append(states, s)
			}
		}
		if !slices.Equal(tail(slices.Compact(states), 3), []string{"CONNECTING", "CHECKING", "EXIT_ACTIVE"}) {
			t.Errorf("saw %v", good.saw)
		}
		checks := map[string]bool{}
		for _, p := range good.probes {
			checks[p.Check+" "+p.Outcome] = true
		}
		for _, c := range []string{"dns ok", "egressV4 ok", "tunnel ok"} {
			if !checks[c] {
				t.Errorf("no probe %s in %v", c, checks)
			}
		}
	})
}

func TestCommandsWithoutAnOwner(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		var missing []string
		for name, c := range w.reg.Commands {
			var req any
			if len(c.Example.Request) == 0 || json.Unmarshal(c.Example.Request, &req) != nil {
				req = set{}
			}
			f := a.try(name, req)
			if f.Error != nil && f.Error.ReasonCode == "NOT_IMPLEMENTED" {
				missing = append(missing, name)
			}
		}
		slices.Sort(missing)
		for _, m := range missing {
			owner, _, _ := strings.Cut(m, ".")
			if !slices.Contains([]string{"gateway", "gatewayAdmin", "devices", "metrics", "diagnostics", "updates", "telemetry", "history", "exitSetup"}, owner) {
				t.Errorf("%s has no owner", m)
			}
		}
		t.Logf("left to modules: %v", missing)
	})
}

// The password of a gateway administrator must not get to the disk, neither as
// it is nor in any form that could be tested against.
func TestPasswordOfTheGatewayStaysInMemory(t *testing.T) {
	in(t, func(w *world) {
		const password = "correct-horse-battery-9841"
		calls := 0
		m := &module{name: "gateway"}
		m.handlers = map[string]agentapi.Handler{"gatewayAdmin.request": func(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
			calls++
			if !strings.Contains(string(c.Payload), password) {
				t.Error("the module did not get the request")
			}
			var r any
			_ = json.Unmarshal(w.reg.Commands["gatewayAdmin.request"].Example.Response, &r)
			return r, nil
		}}
		w.modules = []agentapi.Module{m}
		w.start()
		a := w.app(ann)
		var req map[string]any
		if err := json.Unmarshal(w.reg.Commands["gatewayAdmin.request"].Example.Request, &req); err != nil {
			t.Fatal(err)
		}
		req["body"] = set{"username": "admin", "password": password}
		rev := a.snap().Revision
		one := a.send("gatewayAdmin.request", req, "administrator-1", &rev)
		two := a.send("gatewayAdmin.request", req, "administrator-1", &rev)
		if one.Error != nil || string(one.Result) != string(two.Result) || calls != 1 || a.snap().Revision != rev {
			t.Fatalf("%d calls, %+v", calls, one.Error)
		}
		synctest.Wait()
		w.nowhere(password, "administrator-1", "gatewayAdmin.request")
		w.stop()
		w.nowhere(password, "administrator-1", "gatewayAdmin.request")
		w.start()
	})
}

// The agent ends while a module works. Nobody can say whether it was done, so
// the answer says that instead of doing it twice.
func TestModuleInterruptedByACrash(t *testing.T) {
	in(t, func(w *world) {
		calls := 0
		m := &module{name: "gateway", handlers: map[string]agentapi.Handler{"gateway.leave": func(ctx context.Context, _ agentapi.Call) (any, *agentapi.Error) {
			calls++
			<-ctx.Done()
			return nil, agentapi.Fail("INTERNAL")
		}}}
		w.modules = []agentapi.Module{m}
		w.start()
		a := w.app(ann)
		var req any
		_ = json.Unmarshal(w.reg.Commands["gateway.leave"].Example.Request, &req)
		rev := a.snap().Revision
		if f := a.send("gateway.leave", req, "leave-gateway-1", &rev); f.Error == nil || f.Error.ReasonCode != "TIMEOUT" {
			t.Fatalf("%+v", f)
		}
		w.crash()
		a = w.app(ann)
		if f := a.send("gateway.leave", req, "leave-gateway-1", &rev); f.Error == nil || f.Error.ReasonCode != "CONFLICT" || f.Error.SafeParams["reason"] != "OUTCOME_UNKNOWN" || calls != 1 {
			t.Errorf("%d calls, %+v", calls, f)
		}
	})
}

// A flood of measurements does not push out what matters.
func TestFloodOfEvents(t *testing.T) {
	in(t, func(w *world) {
		m := &module{name: "telemetry"}
		w.modules = []agentapi.Module{m}
		a, _ := w.ready(nil)
		var tick any
		if err := json.Unmarshal(w.sample("metrics.tick"), &tick); err != nil {
			t.Fatal(err)
		}
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
					for range 200 {
						m.host.Publish("metrics.tick", tick)
					}
					time.Sleep(time.Millisecond)
				}
			}
		}()
		a.wantOp(a.connect("p1"), "ok", "")
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		close(stop)
		<-done
		got := a.states()
		if !slices.Equal(tail(got, 5), []string{"CONNECTING", "CHECKING", "EXIT_ACTIVE", "DISCONNECTING", "OFF"}) {
			t.Errorf("states %v", got)
		}
	})
}

func TestStatusAndTotals(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		c, err := w.eng.Counters().ReadCounters(context.Background())
		if err != nil || *c.DNSQueries != 10 || *c.DNSBlocked != 3 {
			t.Errorf("%+v %v", c, err)
		}
		// The lists that came with the product are younger than this clock.
		if d, ok := w.eng.FilterAge(); !ok || d != 0 {
			t.Errorf("age %v %v", d, ok)
		}
		w.serve("ads", "fresh-ads.example")
		a.op(a.ask("filters.update", set{"category": "ads", "sourceId": "hagezi-light"}))
		time.Sleep(time.Hour)
		if d, ok := w.eng.FilterAge(); !ok || d < time.Hour || d > time.Hour+time.Minute {
			t.Errorf("age %v %v", d, ok)
		}
		if s := w.eng.Status(); s.Resolver != "running" || s.Storage != "ok" || s.SecretStore != "ready" {
			t.Errorf("%+v", s)
		}
	})
}
