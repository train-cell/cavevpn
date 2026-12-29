//go:build !windows

package enginetest

import (
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// The person paused, closed the window and went away: a comparison of speeds
// does that. The pause has to end without anybody asking for it, also when the
// computer slept or the service started again in between. When the exit does not
// answer any more, traffic stops, although the profile is not a strict one.
func TestPauseEndsWithNobodyThere(t *testing.T) {
	for how, end := range map[string]func(w *world){
		"by time": func(*world) { time.Sleep(5 * time.Minute) },
		"after sleep": func(w *world) {
			time.Sleep(time.Minute)
			w.os.emit(platform.EventSuspend)
			w.sleep(time.Hour)
			w.os.emit(platform.EventResume)
		},
		// Some systems say nothing about sleep.
		"after sleep nobody told": func(w *world) {
			time.Sleep(time.Minute)
			w.sleep(time.Hour)
			time.Sleep(4 * time.Minute)
		},
		"with the service":      func(w *world) { time.Sleep(time.Minute); w.restart() },
		"with a killed service": func(w *world) { time.Sleep(time.Minute); w.crash() },
	} {
		for _, away := range []bool{false, true} {
			name := how + ", the exit answers"
			if away {
				name = how + ", the exit is away"
			}
			t.Run(name, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": "manual"})
					a.connect("p1")
					a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
					if w.os.now() != "open" {
						t.Fatalf("paused, and applications reach %q", w.os.now())
					}
					_ = a.c.Close()
					w.os.set(func(o *fakeOS) { o.dead[athens] = away })
					end(w)
					began := time.Now()
					for w.os.now() == "open" {
						if time.Since(began) > 20*time.Second {
							t.Fatal("the pause is over, and everything still goes past the tunnel")
						}
						time.Sleep(100 * time.Millisecond)
					}
					t.Logf("stopped %v after the end", time.Since(began))
					since := len(w.os.flows())
					time.Sleep(10 * time.Minute)
					want := "EXIT_ACTIVE"
					if away {
						want = "BLOCKED"
					}
					if s := w.app(ann).snap(); s.State != want {
						t.Errorf("%s instead of %s", say(s), want)
					}
					for _, f := range w.os.flows()[since-1:] {
						if f == "open" || away && f != "closed" {
							t.Errorf("applications reached %q after the pause: %q", f, w.os.flows())
						}
					}
				})
			})
		}
	}
}

// A profile that is not strict is off after the computer started again. A pause
// changes nothing about that, and the agent says so.
func TestPauseAndTheComputerStartsAgain(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "manual"})
		a.connect("p1")
		a.op(a.ask("connection.pause", set{"minutes": 5}))
		w.reboot()
		time.Sleep(10 * time.Minute)
		if s := w.app(ann).snap(); say(s) != "OFF" || s.PausedUntil != nil {
			t.Errorf("%s, paused until %v", say(s), s.PausedUntil)
		}
	})
}
