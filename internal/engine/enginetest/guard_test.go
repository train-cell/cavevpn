package enginetest

import (
	"context"
	"slices"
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
	in(t, func(w *world) {
		m := &module{name: "watcher"}
		w.modules = []agentapi.Module{m}
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		synctest.Wait()
		m.mu.Lock()
		m.saw = nil
		m.mu.Unlock()
		offline := true
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Prepare" && offline {
				return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"ipv4-route-to-exit"}}}
			}
			return nil
		})
		w.reboot()
		a = w.app(ann)
		a.until("BLOCKED NO_NETWORK")
		offline = false
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		a.until("EXIT_ACTIVE")
		synctest.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		if slices.Contains(m.saw, "ERROR") || !slices.Contains(m.saw, "BLOCKED") {
			t.Errorf("states %v", m.saw)
		}
	})
}
