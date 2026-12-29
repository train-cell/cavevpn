//go:build !windows

package enginetest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/telemetry"
)

// late is the way telemetry reads on a computer that is busy.
type late struct {
	w  *world
	by atomic.Int64 // a time.Duration
}

func (l *late) ReadCounters(ctx context.Context) (agentapi.Counters, error) {
	time.Sleep(time.Duration(l.by.Load()))
	return l.w.eng.Counters().ReadCounters(ctx)
}

// carried is what the window shows for this connection.
func (a *app) carried() (rx float64) {
	a.w.t.Helper()
	a.ask("metrics.summary", set{"window": "session"}) // whoever looks gets a new reading
	time.Sleep(3 * time.Second)
	for _, i := range a.ask("metrics.summary", set{"window": "session"})["series"].([]any) {
		s := i.(map[string]any)
		if l, _ := s["labels"].(map[string]any); s["name"] != "vpn_transfer_bytes_total" || l["direction"] != "rx" || l["leg"] != "exit" {
			continue
		}
		for _, p := range s["points"].([]any) {
			v, _ := p.(map[string]any)["value"].(float64)
			rx += v
		}
	}
	return rx
}

// Data flows from the first moment on. The window shows all of it, however late
// telemetry comes to its first reading, and nothing from before "connected".
func TestNumbersBeginWithTheConnection(t *testing.T) {
	for _, by := range []time.Duration{0, 1900 * time.Millisecond, 3 * time.Second} {
		t.Run(by.String(), func(t *testing.T) {
			in(t, func(w *world) {
				source := &late{w: w}
				source.by.Store(int64(by))
				w.modules = []agentapi.Module{telemetry.New(telemetry.Options{Counters: source, Began: func() (agentapi.Counters, bool) { return w.eng.Began() }})}
				a, _ := w.ready(nil)
				w.os.set(func(o *fakeOS) { o.rx = 5_000_000 }) // the handshake and the checks
				a.wantOp(a.connect("p1"), "ok", "")
				w.send(10*time.Second, 900, 9000)
				source.by.Store(0)
				w.send(40*time.Second, 900, 9000)
				w.os.mu.Lock()
				want := float64(w.os.rx - 5_000_000)
				w.os.mu.Unlock()
				if got := a.carried(); got < want*0.999 || got > want*1.001 {
					t.Errorf("%.0f shown, %.0f carried", got, want)
				}
			})
		})
	}
}

// The numbers are not worth a connection. When nobody can read them, it comes
// up all the same.
func TestNumbersCannotBeRead(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.os.set(func(o *fakeOS) { o.stuck = true })
		began := time.Now()
		a.wantOp(a.connect("p1"), "ok", "")
		if d := time.Since(began); d > 5*time.Second {
			t.Errorf("connecting took %v", d)
		}
		if _, ok := w.eng.Began(); ok {
			t.Error("there was no reading, and it says there was one")
		}
	})
}
