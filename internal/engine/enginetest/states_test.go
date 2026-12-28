package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
)

// holdAt stops the pretend computer at a step until release is called.
func (w *world) holdAt(steps ...string) (release func()) {
	gate := make(chan struct{})
	w.os.hook(func(ctx context.Context, step string) error {
		if !slices.Contains(steps, step) {
			return nil
		}
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	return sync.OnceFunc(func() { w.os.hook(nil); close(gate) })
}

// Every command of a person is tried in every state. It either does what it says
// or is refused with the reason, and a refused one changes nothing.
func TestEveryCommandInEveryState(t *testing.T) {
	type start struct {
		app  *app
		op   any    // the last operation of the person
		free func() // lets a held computer go on
	}
	// reach brings an agent into a state.
	reach := map[string]func(w *world) start{
		"OFF": func(w *world) start {
			a, _ := w.ready(nil)
			o := a.ask("connection.connect", set{"profileId": "p1"})
			a.op(o)
			a.op(a.ask("connection.disconnect", set{}))
			return start{a, o["operationId"], func() {}}
		},
		"CONNECTING": func(w *world) start {
			a, _ := w.ready(nil)
			free := w.holdAt("Prepare")
			return start{a, a.ask("connection.connect", set{"profileId": "p1"})["operationId"], free}
		},
		"CHECKING": func(w *world) start {
			a, _ := w.ready(nil)
			free := w.holdAt("Verify")
			return start{a, a.ask("connection.connect", set{"profileId": "p1"})["operationId"], free}
		},
		"EXIT_ACTIVE": func(w *world) start {
			a, _ := w.ready(nil)
			o := a.ask("connection.connect", set{"profileId": "p1"})
			a.wantOp(a.op(o), "ok", "")
			return start{a, o["operationId"], func() {}}
		},
		"LOCAL_FILTERS": func(w *world) start {
			a := w.filtering()
			o := a.ask("connection.connect", set{"profileId": "p1"})
			a.op(o)
			return start{a, o["operationId"], func() {}}
		},
		"PAUSED": func(w *world) start {
			a, _ := w.ready(nil)
			a.connect("p1")
			o := a.ask("connection.pause", set{"minutes": 5})
			a.op(o)
			return start{a, o["operationId"], func() {}}
		},
		"DISCONNECTING": func(w *world) start {
			a, _ := w.ready(nil)
			a.connect("p1")
			free := w.holdAt("Restore")
			return start{a, a.ask("connection.disconnect", set{})["operationId"], free}
		},
		"BLOCKED": func(w *world) start {
			a, _ := w.ready(nil)
			o := a.ask("connection.connect", set{"profileId": "p1"})
			a.op(o)
			w.os.set(func(o *fakeOS) { o.dead[athens] = true })
			w.os.emit(platform.EventTunnelLost)
			return start{a, o["operationId"], func() { w.os.set(func(o *fakeOS) { delete(o.dead, athens) }) }}
		},
		"ERROR": func(w *world) start {
			a, _ := w.ready(set{"failureMode": "strict"})
			o := a.ask("connection.connect", set{"profileId": "p1"})
			a.op(o)
			w.os.hook(func(_ context.Context, step string) error {
				if step == "Guard" || step == "Hold" {
					return errors.New("no")
				}
				return nil
			})
			w.os.set(func(o *fakeOS) { o.c.Guard = nil })
			w.os.emit(platform.EventGuardTampered)
			return start{a, o["operationId"], func() { w.os.hook(nil) }}
		},
		"RECOVERING": func(w *world) start {
			a, _ := w.ready(nil)
			o := a.ask("connection.connect", set{"profileId": "p1"})
			a.op(o)
			free := w.holdAt("Inspect")
			w.restart()
			return start{w.app(ann), o["operationId"], free}
		},
	}
	commands := []string{"connect", "switch", "pause", "resume", "cancel", "disconnect"}
	const no, idle, over, busy = "NOT_PAUSED", "NOT_CONNECTED", "ALREADY_OVER", "BUSY"
	// What each command does, and where it ends once nothing is in the way any
	// more. A command that is refused ends where nobody had asked for anything.
	for state, row := range map[string]struct {
		does [6]string // "" is accepted
		ends [6]string // "" is the end without a command
		by   string
	}{
		"OFF":           {[6]string{"", idle, idle, no, over, ""}, [6]string{0: "EXIT_ACTIVE", 5: "OFF"}, "OFF"},
		"CONNECTING":    {[6]string{"", "", busy, no, "", ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 4: "OFF", 5: "OFF"}, "EXIT_ACTIVE"},
		"CHECKING":      {[6]string{"", "", busy, no, "", ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 4: "OFF", 5: "OFF"}, "EXIT_ACTIVE"},
		"RECOVERING":    {[6]string{"", busy, busy, no, over, ""}, [6]string{0: "EXIT_ACTIVE", 5: "OFF"}, "EXIT_ACTIVE"},
		"EXIT_ACTIVE":   {[6]string{"", "", "", no, over, ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 2: "PAUSED", 5: "OFF"}, "EXIT_ACTIVE"},
		"LOCAL_FILTERS": {[6]string{"", "ROUTE_HAS_NO_EXIT", "", no, over, ""}, [6]string{0: "LOCAL_FILTERS", 2: "PAUSED", 5: "OFF"}, "LOCAL_FILTERS"},
		"PAUSED":        {[6]string{"", "", idle, "", over, ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 3: "EXIT_ACTIVE", 5: "OFF"}, "PAUSED"},
		"BLOCKED":       {[6]string{"", "", busy, no, over, ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 5: "OFF"}, "EXIT_ACTIVE"},
		"ERROR":         {[6]string{"", "", "STRICT_CANNOT_PAUSE", no, over, ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 5: "OFF"}, "EXIT_ACTIVE"},
		"DISCONNECTING": {[6]string{"", "", busy, no, "CANNOT_BE_CANCELLED", ""}, [6]string{0: "EXIT_ACTIVE", 1: "EXIT_ACTIVE", 5: "OFF"}, "OFF"},
	} {
		for i, command := range commands {
			t.Run(state+" "+command, func(t *testing.T) {
				in(t, func(w *world) {
					s := reach[state](w)
					a := s.app
					for !strings.HasPrefix(say(a.snap()), state) {
						_ = nap(3)
					}
					before := a.snap()
					x := a.ask("exits.list", set{})["items"].([]any)[0].(map[string]any)["exitId"]
					f := a.try("connection."+command, map[string]set{"connect": {"profileId": "p1"}, "switch": {"exitId": x}, "pause": {"minutes": 5}, "resume": {},
						"cancel": {"operationId": s.op}, "disconnect": {}}[command])
					end := row.ends[i]
					if want := row.does[i]; want != "" {
						end = row.by
						if f.Error == nil {
							t.Fatalf("accepted instead of %s", want)
						}
						if b, _ := json.Marshal(f.Error); !strings.Contains(string(b), `"`+want+`"`) {
							t.Errorf("refused with %s instead of %s", b, want)
						}
						if now := a.snap(); now.Revision != before.Revision || say(now) != say(before) {
							t.Errorf("refused, but %s became %s", say(before), say(now))
						}
					} else if f.Error != nil {
						b, _ := json.Marshal(f.Error)
						t.Fatalf("refused with %s", b)
					}
					s.free()
					if end != "PAUSED" { // that one ends by itself
						time.Sleep(3 * time.Minute)
					}
					a.until(end)
				})
			})
		}
	}
}

// A window may read the state as soon as it hears that an operation ended. The
// state it was told last must be the one after the operation, so it never shows
// an exit that nobody wants any more.
func TestTheEndIsToldLast(t *testing.T) {
	refuse := func(_ context.Context, step string) error {
		if step == "Prepare" {
			return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"something"}}}
		}
		return nil
	}
	type done struct{ result, state, requested string }
	for name, c := range map[string]struct {
		on   bool // there is a connection before
		does func(w *world, a *app, x, y string) (op any)
		want done // when the end is told
	}{
		"refused": {true, func(w *world, a *app, _, y string) any {
			w.os.hook(refuse)
			return a.ask("connection.switch", set{"exitId": y})["operationId"]
		}, done{"error", "EXIT_ACTIVE", ""}},
		"refused from off": {false, func(w *world, a *app, _, y string) any {
			w.os.hook(refuse)
			return a.ask("connection.connect", set{"profileId": "p1", "exitId": y})["operationId"]
		}, done{"error", "OFF", ""}},
		"does not answer": {true, func(w *world, a *app, _, y string) any {
			w.os.set(func(o *fakeOS) { o.dead[berlin] = true })
			return a.ask("connection.switch", set{"exitId": y})["operationId"]
		}, done{"error", "CONNECTING", ""}},
		"cancelled": {true, func(w *world, a *app, _, y string) any {
			w.holdAt("Verify")
			o := a.ask("connection.switch", set{"exitId": y})["operationId"]
			a.until("CHECKING")
			a.ask("connection.cancel", set{"operationId": o})
			return o
		}, done{"cancelled", "CONNECTING", ""}},
		"cancelled from off": {false, func(w *world, a *app, _, y string) any {
			w.holdAt("Verify")
			o := a.ask("connection.connect", set{"profileId": "p1", "exitId": y})["operationId"]
			a.until("CHECKING")
			a.ask("connection.cancel", set{"operationId": o})
			return o
		}, done{"cancelled", "DISCONNECTING", ""}},
		"disconnected": {true, func(w *world, a *app, _, _ string) any {
			return a.ask("connection.disconnect", set{})["operationId"]
		}, done{"ok", "OFF", ""}},
		"works": {true, func(w *world, a *app, _, y string) any {
			return a.ask("connection.switch", set{"exitId": y})["operationId"]
		}, done{"ok", "EXIT_ACTIVE", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(nil)
				y := a.addExit("Berlin", berlin)
				if c.on {
					a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1", "exitId": x})), "ok", "")
				}
				id := c.does(w, a, x, y)
				time.Sleep(time.Minute)
				synctest.Wait()
				a.mu.Lock()
				defer a.mu.Unlock()
				var last contracts.Snapshot
				for _, ev := range a.evs {
					switch ev.Event {
					case "connection.state":
						_ = json.Unmarshal(ev.Data, &last)
					case "operation.progress":
						var o contracts.Operation
						_ = json.Unmarshal(ev.Data, &o)
						if any(o.OperationID) != id || o.Result == "pending" {
							continue
						}
						got := done{o.Result, last.State, ""}
						if last.RequestedExitID != nil {
							got.requested = *last.RequestedExitID
						}
						if got != c.want {
							t.Errorf("the end is told with %+v, want %+v (the exits are %s and %s)", got, c.want, x, y)
						}
						return
					}
				}
				t.Error("nobody was told")
			})
		})
	}
}

// "Active" is only said once applications really get through, whatever led there.
func TestActiveMeansThatApplicationsPass(t *testing.T) {
	for name, act := range map[string]func(a *app, y string){
		"connect": func(a *app, _ string) { a.ask("connection.connect", set{"profileId": "p1"}) },
		"switch":  func(a *app, y string) { a.ask("connection.switch", set{"exitId": y}) },
		"lost": func(a *app, _ string) {
			a.w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
			a.w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		},
	} {
		for _, step := range []string{"Guard", "Guard/guard:intended"} { // the hold ends here
			t.Run(name+" "+strings.ReplaceAll(step, "/", "-"), func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": "strict"})
					y := a.addExit("Berlin", berlin)
					if name != "connect" {
						a.wantOp(a.connect("p1"), "ok", "")
					}
					if name == "lost" {
						w.os.set(func(o *fakeOS) { o.dead[athens] = true })
						w.os.emit(platform.EventTunnelLost)
						a.until("BLOCKED TUNNEL_LOST")
					}
					var held atomic.Bool
					gate := make(chan struct{})
					w.os.hook(func(ctx context.Context, s string) error {
						if s == step {
							held.Store(true)
							select {
							case <-gate:
							case <-ctx.Done():
							}
						}
						return nil
					})
					act(a, y)
					for !held.Load() {
						_ = nap(1)
					}
					for range 20 {
						_ = nap(3)
						if s := a.snap(); w.os.now() != "closed" || strings.HasSuffix(s.State, "_ACTIVE") {
							t.Errorf("%s while applications reach %q", say(s), w.os.now())
							break
						}
					}
					close(gate)
					a.until("EXIT_ACTIVE")
					if !strings.HasPrefix(w.os.now(), "tunnel") {
						t.Errorf("active, but applications reach %q", w.os.now())
					}
				})
			})
		}
	}
}

// The same for a change of settings: when its end is told, the old settings are
// stored again, so the next request of the window fits what the agent has.
func TestTheEndComesAfterTheSettings(t *testing.T) {
	for name, act := range map[string]func(w *world, a *app, pv map[string]any) (op any){
		"taken back": func(_ *world, a *app, pv map[string]any) any {
			a.wantOp(a.op(a.apply(pv)), "ok", "")
			return a.ask("policy.rollback", set{"changeId": pv["changeId"]})["operationId"]
		},
		"taken back during a pause": func(_ *world, a *app, pv map[string]any) any {
			a.op(a.ask("connection.pause", set{"minutes": 5}))
			pv = a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})})
			a.wantOp(a.op(a.apply(pv)), "ok", "")
			return a.ask("policy.rollback", set{"changeId": pv["changeId"]})["operationId"]
		},
		"does not work": func(w *world, a *app, pv map[string]any) any {
			w.os.hook(func(_ context.Context, step string) error {
				if step == "Hold" {
					return errors.New("no")
				}
				return nil
			})
			return a.apply(pv)["operationId"]
		},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(nil)
				a.connect("p1")
				id := act(w, a, a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})}))
				time.Sleep(20 * time.Second)
				synctest.Wait()
				a.mu.Lock()
				defer a.mu.Unlock()
				settled := false
				for _, ev := range a.evs {
					settled = settled || ev.Event == "policy.settled"
					var o contracts.Operation
					if ev.Event != "operation.progress" || json.Unmarshal(ev.Data, &o) != nil || any(o.OperationID) != id || o.Result == "pending" {
						continue
					}
					if !settled {
						t.Error("the end is told before the old settings are back")
					}
					return
				}
				t.Error("nobody was told of the end")
			})
		})
	}
}
