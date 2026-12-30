package enginetest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/platform"
)

func TestRemovedGuardLeavesATrace(t *testing.T) {
	for _, mode := range []string{"strict", "manual"} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": mode})
			a.wantOp(a.connect("p1"), "ok", "")
			a.until("EXIT_ACTIVE")
			n := len(a.states())
			w.os.emit(platform.EventGuardTampered)
			time.Sleep(time.Second)
			if s := a.states()[n:]; !slices.Equal(s, []string{"ERROR GUARD_TAMPERED", "EXIT_ACTIVE"}) {
				t.Errorf("%s: states %v", mode, s)
			}
		})
	}
}

// Another program takes the guard away, and the system says nothing about it.
// The next look puts it back, and nobody loses a connection that works.
func TestGuardIsPutBack(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": mode})
			a.wantOp(a.connect("p1"), "ok", "")
			a.until("EXIT_ACTIVE")
			n, from := len(a.states()), w.os.count("Activate")
			w.os.set(func(o *fakeOS) { o.c.Guard = nil })
			time.Sleep(2 * time.Minute)
			if s := say(a.snap()); s != "EXIT_ACTIVE" || !w.os.has("guard") {
				t.Errorf("%s: it says %s, guard %v", mode, s, w.os.has("guard"))
			}
			if s := a.states()[n:]; mode == "manual" && (len(s) > 0 || w.os.count("Activate") != from) {
				t.Errorf("states %v, and the tunnel was set %d times", s, w.os.count("Activate")-from)
			}
		})
	}
}

// Without a proof that everything beside the tunnel is closed nobody is told
// that all is well, in no profile. The connection itself is no worse for it.
func TestGuardWithoutAProof(t *testing.T) {
	for name, b := range map[string]platform.Finding{
		"nobody can tell":     {Status: "unknown", ReasonCode: "GUARD_NOT_CONFIRMED"},
		"and nobody says why": {Status: "unknown"},
		"it does not hold":    {Status: "fail", ReasonCode: "GUARD_INEFFECTIVE"},
	} {
		for _, mode := range []string{"manual", "strict"} {
			t.Run(name+", "+mode, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": mode})
					a.wantOp(a.connect("p1"), "ok", "")
					a.until("EXIT_ACTIVE")
					w.os.set(func(o *fakeOS) { o.broken["block"] = b })
					n := w.os.count("Guard") + w.os.count("Hold")
					time.Sleep(2 * time.Minute)
					for range 3 {
						s, want := a.snap(), "ERROR"
						if mode == "manual" && b.Status == "unknown" {
							want = "DEGRADED" // it may hold, and the tunnel works
						}
						if string(s.State) != want {
							t.Errorf("it says %s", say(s))
						}
						if mode == "manual" && (say(s) != want+" BLOCK_NOT_CONFIRMED" || s.Checks.Tunnel != "pass" || w.os.now() == "closed") {
							t.Errorf("it says %s, tunnel %s, applications reach %q", say(s), s.Checks.Tunnel, w.os.now())
						}
						if s.Checks.EgressV6 == "unsupported" {
							t.Error("IPv6 counts as closed")
						}
						time.Sleep(20 * time.Minute)
					}
					// Over an hour now. It helps no more than the first time, and on a
					// Mac it costs every program its connections. Where nobody can tell
					// whether the guard holds, setting it again tells nothing.
					if n = w.os.count("Guard") + w.os.count("Hold") - n; mode == "manual" && (n > 11 || b.Status == "fail" && n < 3 || b.Status != "fail" && n > 0) {
						t.Errorf("the guard was set %d times", n)
					}
					w.os.set(func(o *fakeOS) { delete(o.broken, "block") })
					a.within(2*time.Minute, "EXIT_ACTIVE")
					time.Sleep(90 * time.Minute) // and then the limit is forgotten
					w.os.set(func(o *fakeOS) { o.c.Guard = nil })
					time.Sleep(time.Minute)
					if s := say(a.snap()); s != "EXIT_ACTIVE" || !w.os.has("guard") {
						t.Errorf("gone afterwards: it says %s, guard %v", s, w.os.has("guard"))
					}
				})
			})
		}
	}
}

// A busy computer does not always see the guard at work. That is no reason to
// say that traffic may leave, and what a person hears is over in seconds.
func TestLooksThatMissTheGuard(t *testing.T) {
	for _, c := range []struct {
		status string
		missed int
		want   []string
	}{
		{"unknown", 1, nil},
		{"unknown", 2, nil},
		{"unknown", 5, []string{"DEGRADED BLOCK_NOT_CONFIRMED", "EXIT_ACTIVE"}},
		{"fail", 1, nil},
		{"fail", 3, []string{"ERROR BLOCK_NOT_CONFIRMED", "EXIT_ACTIVE"}},
	} {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			a.wantOp(a.connect("p1"), "ok", "")
			a.until("EXIT_ACTIVE")
			var left atomic.Int32
			left.Store(int32(c.missed))
			w.os.hook(func(_ context.Context, step string) error {
				if step == "Verify" {
					missed := left.Add(-1) >= 0
					w.os.set(func(o *fakeOS) {
						if delete(o.broken, "block"); missed {
							o.broken["block"] = platform.Finding{Status: c.status, ReasonCode: "GUARD_NOT_CONFIRMED"}
						}
					})
				}
				return nil
			})
			n, wrong := len(a.states()), time.Duration(0)
			for range 1800 {
				time.Sleep(100 * time.Millisecond)
				if s := a.snap().State; s == "ERROR" || s == "DEGRADED" {
					wrong += 100 * time.Millisecond
				}
			}
			if s := a.states()[n:]; !slices.Equal(s, c.want) || wrong > 8*time.Second {
				t.Errorf("%s, %d looks: states %v, wrong for %v", c.status, c.missed, s, wrong)
			}
		})
	}
}

// On a Mac a connection from before the installation goes around the guard until
// it ends. The person hears about it and not about a missing network, and it is
// over soon after the connection.
func TestOlderConnectionThatGoesAroundTheGuard(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		for _, over := range []time.Duration{3 * time.Second, 21 * time.Second, 10 * time.Minute} {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": mode})
				w.os.set(func(o *fakeOS) {
					o.broken["block"] = platform.Finding{Status: "unknown", ReasonCode: "OLDER_CONNECTIONS_AROUND"}
				})
				time.AfterFunc(over, func() { w.os.set(func(o *fakeOS) { delete(o.broken, "block") }) })
				a.connect("p1")
				began := time.Now()
				a.within(over+40*time.Second, "EXIT_ACTIVE")
				// The looks are at most 12 s apart at first. One can come in the same moment
				// in which the connection ends, and then the next one sees it.
				if d := time.Since(began); mode == "manual" && over < time.Minute && d > over+13*time.Second {
					t.Errorf("over after %v, and said after %v", over, d)
				}
				if s := a.states(); slices.ContainsFunc(s, func(s string) bool { return strings.HasSuffix(s, "NO_NETWORK") }) ||
					mode == "manual" && !slices.Contains(s, "DEGRADED BLOCK_NOT_CONFIRMED") {
					t.Errorf("%s, over after %v: states %v", mode, over, s)
				}
			})
		}
	}
}

// Without a network there is nothing to try the guard with. It is there, and
// nothing can leave, so nobody is told that traffic may be leaving.
func TestNoAlarmWithoutANetwork(t *testing.T) {
	unseen := platform.Finding{Status: "unknown", ReasonCode: "FLOW_NOT_OBSERVED"}
	for _, mode := range []string{"manual", "strict"} {
		for _, away := range []time.Duration{5 * time.Second, 25 * time.Second, 90 * time.Second, time.Hour} {
			for _, told := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s, away for %v, told %v", mode, away, told), func(t *testing.T) {
					in(t, func(w *world) {
						a, _ := w.ready(set{"failureMode": mode})
						a.wantOp(a.connect("p1"), "ok", "")
						a.until("EXIT_ACTIVE")
						n := len(a.states())
						w.os.set(func(o *fakeOS) { o.broken["block"], o.dead[athens] = unseen, true })
						if told {
							w.os.move(platform.NetworkInfo{})
						}
						time.Sleep(away)
						if s := a.snap(); away > time.Minute && s.State != "CHECKING" && s.State != "CONNECTING" {
							t.Errorf("without a network it says %s", say(s))
						}
						w.os.set(func(o *fakeOS) { delete(o.broken, "block"); delete(o.dead, athens) })
						if told {
							w.os.move(platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"})
						}
						a.within(4*time.Minute, "EXIT_ACTIVE")
						if s := a.states()[n:]; slices.ContainsFunc(s, func(s string) bool { return strings.HasPrefix(s, "ERROR") }) {
							t.Errorf("states %v", s)
						}
					})
				})
			}
		}
	}
}

// The network is away for a moment, and the exit has answered just before.
func TestShortLossOfTheNetworkIsNoAlarm(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
		n := len(a.states())
		w.os.set(func(o *fakeOS) {
			o.broken["block"] = platform.Finding{Status: "unknown", ReasonCode: "FLOW_NOT_OBSERVED"}
		})
		w.os.move(platform.NetworkInfo{})
		time.Sleep(5 * time.Second)
		if s := say(a.snap()); s != "CHECKING NO_NETWORK" {
			t.Errorf("without a network it says %s", s)
		}
		w.os.set(func(o *fakeOS) { delete(o.broken, "block") })
		w.os.move(platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"})
		a.within(5*time.Second, "EXIT_ACTIVE")
		if s := a.states()[n:]; slices.ContainsFunc(s, func(s string) bool { return strings.HasPrefix(s, "ERROR") }) {
			t.Errorf("states %v", s)
		}
	})
}

// Something takes the guard away every few minutes, for example a program that
// loads its own rules again. Setting it again helps every time, so it is done
// every time, however long that goes on.
func TestGuardThatHelpsEveryTime(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
		without := time.Duration(0)
		for range 72 { // six hours
			w.os.set(func(o *fakeOS) { o.c.Guard = nil })
			for range 300 {
				if time.Sleep(time.Second); !w.os.has("guard") {
					without += time.Second
				}
			}
		}
		if without > 72*time.Minute {
			t.Errorf("without a guard for %v of six hours", without)
		}
		if s := say(a.snap()); s != "EXIT_ACTIVE" {
			t.Errorf("it says %s", s)
		}
	})
}

// Another firewall takes the guard away as often as it is set. It is not a race:
// after a few times it is said, and tried again from time to time.
func TestAnotherFirewallTakesTheGuardAway(t *testing.T) {
	for _, c := range []struct {
		told  bool
		every time.Duration
	}{{false, 300 * time.Millisecond}, {true, 300 * time.Millisecond}, {false, time.Minute}} {
		told := c.told
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			a.wantOp(a.connect("p1"), "ok", "")
			a.until("EXIT_ACTIVE")
			n, active := w.os.count("Guard"), w.os.count("Activate")
			ctx, stop := context.WithCancel(context.Background())
			over := make(chan struct{})
			go func() {
				defer close(over)
				for ctx.Err() == nil {
					time.Sleep(c.every)
					if !w.os.has("guard") {
						continue
					}
					if w.os.set(func(o *fakeOS) { o.c.Guard = nil }); told {
						w.os.emit(platform.EventGuardTampered)
					}
				}
			}()
			time.Sleep(time.Hour)
			if n = w.os.count("Guard") - n; n < 3 || n > 12 || w.os.count("Activate") != active {
				t.Errorf("told %v, every %v: the guard was set %d times, and the tunnel %d times", told, c.every, n, w.os.count("Activate")-active)
			}
			if s := say(a.snap()); s != "ERROR BLOCK_NOT_CONFIRMED" {
				t.Errorf("told %v, every %v: it says %s", told, c.every, s)
			}
			stop()
			<-over
			// Whoever connects again does not wait for the next time.
			a.wantOp(a.connect("p1"), "ok", "")
			a.until("EXIT_ACTIVE")
			w.os.set(func(o *fakeOS) { o.c.Guard = nil })
			if time.Sleep(time.Minute); !w.os.has("guard") {
				t.Error("no guard a minute after it was taken away once more")
			}
		})
	}
}

// After a restart nothing is called a failure before somebody has looked.
func TestStartInStrictModeWithoutNetwork(t *testing.T) {
	unseen := platform.Finding{Status: "unknown", ReasonCode: "FLOW_NOT_OBSERVED"}
	for name, c := range map[string]struct {
		guard   *platform.Finding
		offline time.Duration
		want    []string
	}{
		"the guard answers":          {nil, 4 * time.Second, []string{"RECOVERING", "BLOCKED", "CHECKING", "EXIT_ACTIVE"}},
		"nothing to try it with":     {&unseen, 4 * time.Second, []string{"RECOVERING", "BLOCKED", "CHECKING", "EXIT_ACTIVE"}},
		"no network for a long time": {&unseen, 40 * time.Second, []string{"RECOVERING", "CHECKING", "BLOCKED", "CHECKING", "EXIT_ACTIVE"}},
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
				got := slices.DeleteFunc(slices.Clone(m.saw), func(s string) bool { return s != strings.ToUpper(s) }) // the rest are names of events
				if got = slices.Compact(got); !slices.Equal(got, c.want) {
					t.Errorf("states %v", got)
				}
			})
		})
	}
}

// After sleep and on another network the system may have changed underneath, so
// the guard is set again and not only looked at.
func TestGuardIsSetAgain(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		for name, change := range map[string]func(){
			"sleep": func() {
				w.os.emit(platform.EventSuspend)
				w.sleep(time.Hour)
				w.os.emit(platform.EventResume)
			},
			"another network": func() { w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"}) },
		} {
			n := w.os.count("Guard")
			change()
			time.Sleep(3 * time.Second)
			a.until("EXIT_ACTIVE")
			if w.os.count("Guard") == n {
				t.Errorf("%s: the guard was not set again", name)
			}
		}
		// Watching goes on for as long as the connection lives.
		w.sleep(12 * time.Hour)
		n := w.os.count("Guard")
		w.os.move(platform.NetworkInfo{ID: "net-home", Kind: "wifi"})
		time.Sleep(3 * time.Second)
		if a.until("EXIT_ACTIVE"); w.os.count("Guard") == n || w.os.count("Observe") > 1 {
			t.Errorf("after half a day: guard %d, watched %d times", w.os.count("Guard")-n, w.os.count("Observe"))
		}
	})
}

func TestLostRoutesAreSetAgain(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
		n := len(a.states())
		activated, prepared := w.os.count("Activate"), w.os.count("Prepare")
		w.os.set(func(o *fakeOS) { o.c.Route = false })
		time.Sleep(70 * time.Second)
		if !w.os.has("route") || w.os.count("Activate") != activated+1 || w.os.count("Prepare") != prepared {
			t.Errorf("routes %v, %d times activated, %d times prepared", w.os.has("route"), w.os.count("Activate")-activated, w.os.count("Prepare")-prepared)
		}
		if s := a.states()[n:]; slices.Contains(s, "BLOCKED ROUTE_LOST") {
			t.Errorf("a short loss became a new connection: %v", s)
		}
	})
}

func noRoute(_ context.Context, step string) error {
	if step == "Prepare" {
		return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"ipv4-route-to-exit"}}}
	}
	return nil
}

// Whether the guard is there does not depend on how far an attempt gets, or on
// whether there is one at all.
func TestStrictWithoutItsGuardAtTheStart(t *testing.T) {
	locked := func(w *world, state string) {
		w.secrets.mu.Lock()
		w.secrets.state = state
		w.secrets.mu.Unlock()
	}
	for name, c := range map[string]struct {
		spoil func(w *world)
		state string
	}{
		"no way to the exit": {func(w *world) { w.os.hook(noRoute) }, "BLOCKED NO_NETWORK"},
		"keys are locked":    {func(w *world) { locked(w, "locked") }, "BLOCKED SECRET_STORE_LOCKED"},
		"the system does not say what is there": {func(w *world) {
			w.os.hook(func(ctx context.Context, step string) error {
				if step == "Inspect" {
					return errors.New("not now")
				}
				return noRoute(ctx, step)
			})
		}, "BLOCKED NO_NETWORK"},
		"the database is damaged": {func(w *world) {
			if err := os.WriteFile(w.file(engine.DatabaseFile), []byte("not a database"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "BLOCKED DATABASE_DAMAGED"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				w.stop()
				w.os.set(func(o *fakeOS) { o.c.Guard, o.c.Tunnel, o.c.Route = nil, "", false })
				w.boot = "boot-2"
				c.spoil(w)
				before := len(w.os.flows())
				w.start()
				a = w.app(ann)
				time.Sleep(time.Second)
				if f := w.os.flows()[before-1:]; !slices.Equal(f, []string{"open", "closed"}) {
					t.Fatalf("a second after the start applications could reach %q", f)
				}
				time.Sleep(time.Hour)
				if s := say(a.snap()); s != c.state {
					t.Errorf("an hour later the state is %s, not %s", s, c.state)
				}
				// Something takes it away again, and the adapter does not notice.
				w.os.set(func(o *fakeOS) { o.c.Guard = nil })
				time.Sleep(time.Minute)
				if now := w.os.now(); now != "closed" {
					t.Errorf("a minute after the guard was removed applications reach %q", now)
				}
				if s := say(a.snap()); s != c.state {
					t.Errorf("with the guard back the state is %s, not %s", s, c.state)
				}
			})
		})
	}
}

// The service starts again and cannot read the keys. The tunnel and the guard of
// a manual connection still work, so they stay. When the guard goes, everything
// is closed until the keys are there.
func TestManualGuardThatThisRunDidNotSet(t *testing.T) {
	in(t, func(w *world) {
		lock := func(state string) {
			w.secrets.mu.Lock()
			w.secrets.state = state
			w.secrets.mu.Unlock()
		}
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		w.stop()
		lock("locked")
		w.start()
		a = w.app(ann)
		time.Sleep(time.Hour)
		if s := say(a.snap()); s != "ERROR SECRET_STORE_LOCKED" || !w.os.has("tunnel") || !w.os.has("guard") {
			t.Errorf("it says %s, and this is there: %+v", s, w.os.c)
		}
		w.os.set(func(o *fakeOS) { o.c.Guard = nil })
		time.Sleep(70 * time.Second)
		if s := say(a.snap()); s != "BLOCKED SECRET_STORE_LOCKED" || w.os.now() != "closed" {
			t.Errorf("a minute after the guard was removed it says %s, and applications reach %q", s, w.os.now())
		}
		lock("ready")
		a.within(3*time.Minute, "EXIT_ACTIVE")
	})
}

// Between two attempts the guard is watched as well.
func TestRemovedGuardWhileAttemptsGoOn(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		w.os.hook(noRoute)
		w.os.emit(platform.EventTunnelLost)
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		a.until("BLOCKED NO_NETWORK")
		for range 40 {
			time.Sleep(3 * time.Second)
			if s := say(a.snap()); !strings.HasPrefix(s, "BLOCKED") {
				t.Fatalf("between two attempts the state is %s", s)
			}
		}
		w.os.set(func(o *fakeOS) { o.c.Guard = nil })
		w.os.emit(platform.EventGuardTampered)
		time.Sleep(time.Second)
		if s := say(a.snap()); !strings.HasPrefix(s, "BLOCKED") || w.os.now() != "closed" {
			t.Errorf("a second after the guard was removed: %s, applications reach %q", s, w.os.now())
		}
	})
}

// What stopped the attempts may be over without any other sign.
func TestAttemptsGoOnWhenTheKeysCanBeRead(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		w.secrets.mu.Lock()
		w.secrets.state = "locked"
		w.secrets.mu.Unlock()
		w.reboot()
		a = w.app(ann)
		time.Sleep(10 * time.Minute)
		a.until("BLOCKED SECRET_STORE_LOCKED")
		w.secrets.mu.Lock()
		w.secrets.state = "ready"
		w.secrets.mu.Unlock()
		a.within(time.Minute, "EXIT_ACTIVE")
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
	})
}

func TestRestartOfTheAgentWithoutAWayToTheExit(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		w.os.hook(noRoute)
		w.crash()
		time.Sleep(time.Hour)
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
	})
}
