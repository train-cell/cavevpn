package enginetest

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform"
)

func TestRemovedGuardLeavesATrace(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
		n := len(a.states())
		w.os.emit(platform.EventGuardTampered)
		time.Sleep(time.Second)
		if s := a.states()[n:]; !slices.Equal(s, []string{"ERROR GUARD_TAMPERED", "EXIT_ACTIVE"}) {
			t.Errorf("states %v", s)
		}
	})
}

// After a restart nothing is called a failure before somebody has looked.
func TestStartInStrictModeWithoutNetwork(t *testing.T) {
	unseen := platform.Finding{Status: "unknown", ReasonCode: "FLOW_NOT_OBSERVED"}
	for name, c := range map[string]struct {
		guard   *platform.Finding
		offline time.Duration
		want    []string
	}{
		"the guard answers":          {nil, 4 * time.Second, []string{"RECOVERING", "BLOCKED", "EXIT_ACTIVE"}},
		"nothing to try it with":     {&unseen, 4 * time.Second, []string{"RECOVERING", "BLOCKED", "EXIT_ACTIVE"}},
		"no network for a long time": {&unseen, 40 * time.Second, []string{"RECOVERING", "ERROR", "BLOCKED", "EXIT_ACTIVE"}},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				m := &module{name: "watcher"}
				w.modules = []agentapi.Module{m}
				a, _ := w.ready(set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				synctest.Wait()
				m.mu.Lock()
				m.saw = nil
				m.mu.Unlock()
				var online atomic.Bool
				w.os.hook(func(_ context.Context, step string) error {
					if step == "Prepare" && !online.Load() {
						return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"ipv4-route-to-exit"}}}
					}
					return nil
				})
				if c.guard != nil {
					w.os.set(func(o *fakeOS) { o.broken["block"] = *c.guard })
				}
				w.reboot()
				a = w.app(ann)
				time.Sleep(c.offline)
				online.Store(true)
				w.os.set(func(o *fakeOS) { delete(o.broken, "block") })
				w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
				a.until("EXIT_ACTIVE")
				synctest.Wait()
				m.mu.Lock()
				defer m.mu.Unlock()
				got := slices.DeleteFunc(slices.Clone(m.saw), func(s string) bool { return s == "operation.progress" })
				if got = slices.Compact(got); !slices.Equal(got, c.want) {
					t.Errorf("states %v", got)
				}
			})
		})
	}
}
