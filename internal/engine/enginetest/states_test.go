package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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
