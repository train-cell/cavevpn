//go:build !windows

package enginetest

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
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

// ends are the ways a pause of five minutes comes to its end.
var ends = map[string]func(w *world, a *app){
	"by time": func(*world, *app) { time.Sleep(4*time.Minute + time.Second) },
	"after sleep": func(w *world, _ *app) {
		w.os.emit(platform.EventSuspend)
		w.sleep(time.Hour)
		w.os.emit(platform.EventResume)
	},
	"by hand":               func(_ *world, a *app) { a.ask("connection.resume", set{}) },
	"with connect":          func(_ *world, a *app) { a.ask("connection.connect", set{"profileId": "p1"}) },
	"with the service":      func(w *world, _ *app) { w.restart() },
	"with a killed service": func(w *world, _ *app) { w.crash() },
}

// The pause is over, and an attempt cannot even begin: a laptop wakes up without
// a network, for example. The person was protected before the pause and expects to
// be protected after it, so everything is closed until the connection is back,
// also in a profile that is not strict. It comes back by itself.
func TestPauseEndsAndNothingCanBegin(t *testing.T) {
	yes, no := true, false
	lock := func(state string) func(w *world) {
		return func(w *world) { w.secrets.mu.Lock(); w.secrets.state = state; w.secrets.mu.Unlock() }
	}
	free := func(w *world) { w.refuse(nil) }
	for name, c := range map[string]struct {
		spoil, mend func(w *world)
		want        string
	}{
		"no way to the exit":  {func(w *world) { w.refuse(noWay, "Prepare") }, free, "BLOCKED NETWORK_UNAVAILABLE or BLOCKED NO_ROUTE_TO_EXIT"},
		"the system refuses":  {func(w *world) { w.refuse(errors.New("some text"), "Prepare") }, free, "BLOCKED INTERNAL"},
		"the keys are locked": {lock("locked"), lock("ready"), "BLOCKED SECRET_STORE_LOCKED"},
		"a sign-in page": {
			func(w *world) {
				w.os.set(func(o *fakeOS) { o.dead[athens] = true; o.net.CaptivePortal = &yes })
				w.os.emit(platform.EventNetworkChanged)
			},
			func(w *world) { w.os.set(func(o *fakeOS) { clear(o.dead); o.net.CaptivePortal = &no }) }, "BLOCKED CAPTIVE_PORTAL"},
	} {
		for how, end := range ends {
			// A Mac cannot stay closed while it starts, so it refuses a strict guard.
			for system, lacks := range map[string]string{"": "", ", no hold": "hold-until-verified", ", like a Mac": "strict-killswitch"} {
				if strings.Contains(name, "sign-in") && lacks == "hold-until-verified" {
					continue // the guard of the tunnel is in place, and the tunnel carries nothing
				}
				t.Run(name+", "+how+system, func(t *testing.T) {
					t.Parallel()
					in(t, func(w *world) {
						if lacks != "" {
							w.os.caps[lacks] = contracts.CapabilitiesItemsItem{Name: lacks}
						}
						a, _ := w.ready(set{"failureMode": "manual"})
						a.wantOp(a.connect("p1"), "ok", "")
						a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
						time.Sleep(time.Minute)
						c.spoil(w)
						end(w, a)
						time.Sleep(time.Second)
						closed := func(when string) {
							t.Helper()
							if f := w.os.now(); f != "closed" {
								t.Fatalf("%s: applications reach %q", when, f)
							}
						}
						closed("the pause is over")
						since := len(w.os.flows())
						time.Sleep(20 * time.Minute)
						a = w.app(ann)
						a.watch(true)
						if s := say(a.snap()); !slices.Contains(strings.Split(c.want, " or "), s) {
							t.Errorf("after 20 minutes it says %s instead of %s", s, c.want)
						}
						closed("20 minutes later")
						if w.os.has("boot") != (lacks == "hold-until-verified") {
							t.Errorf("the next start of the computer begins closed: %v", w.os.has("boot"))
						}
						if how == "by time" {
							w.restart()
							time.Sleep(20 * time.Minute)
							a = w.app(ann)
							a.watch(true)
							if s := say(a.snap()); !slices.Contains(strings.Split(c.want, " or "), s) {
								t.Errorf("after a restart of the service it says %s instead of %s", s, c.want)
							}
							closed("the service started again")
						}
						c.mend(w)
						w.os.emit(platform.EventNetworkChanged)
						a.within(3*time.Minute, "EXIT_ACTIVE")
						if f := w.os.flows()[since-1:]; slices.Contains(f, "open") {
							t.Errorf("applications reached %q after the pause", f)
						}
					})
				})
			}
		}
	}
}

// Whoever is closed in after a pause gets out: by disconnecting, and with the
// recovery program. After that nothing connects or closes by itself.
func TestTheWayOutAfterAPause(t *testing.T) {
	for how, out := range map[string]func(a *app) contracts.Operation{
		"disconnect": func(a *app) contracts.Operation { return a.op(a.ask("connection.disconnect", set{})) },
		"recover": func(a *app) contracts.Operation {
			return a.op(a.ask("recovery.restore", set{"resourceIds": []string{}, "overrideConflicts": false}))
		},
	} {
		t.Run(how, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "manual"})
				a.connect("p1")
				a.op(a.ask("connection.pause", set{"minutes": 5}))
				w.refuse(noWay, "Prepare")
				time.Sleep(10 * time.Minute)
				if w.os.now() != "closed" {
					t.Fatalf("applications reach %q", w.os.now())
				}
				a.wantOp(out(a), "ok", "")
				w.refuse(nil)
				w.os.move(platform.NetworkInfo{ID: "net-train", Kind: "wifi"})
				time.Sleep(10 * time.Minute)
				if s := say(a.snap()); s != "OFF" || w.os.now() != "open" {
					t.Errorf("it says %s, and applications reach %q", s, w.os.now())
				}
				w.reboot()
				time.Sleep(time.Minute)
				if s := say(w.app(ann).snap()); s != "OFF" || w.os.now() != "open" {
					t.Errorf("after a restart of the computer it says %s, and applications reach %q", s, w.os.now())
				}
			})
		})
	}
}

// The system does not let the guard be set at the end of the pause. Nothing is
// closed then, so nobody may read that it is, and it goes on trying.
func TestPauseEndsAndTheGuardIsRefused(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "manual"})
		a.connect("p1")
		a.op(a.ask("connection.pause", set{"minutes": 5}))
		w.refuse(errors.New("some text"), "Guard", "Hold")
		for range 20 {
			time.Sleep(time.Minute)
			if s := a.snap(); s.State == "BLOCKED" || s.State == "OFF" || s.State == "EXIT_ACTIVE" {
				t.Fatalf("it says %s, and applications reach %q", say(s), w.os.now())
			}
			if w.os.now() != "open" {
				t.Fatalf("applications reach %q", w.os.now())
			}
		}
		w.refuse(nil)
		a.within(3*time.Minute, "EXIT_ACTIVE")
	})
}

// A name cannot be looked up while everything is closed. The address of the exit
// that was paused is known. One that was never used has to be looked up before.
func TestPauseEndsWithAnExitByName(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(a *app, other string)
		want string
	}{
		"the same exit": {func(*app, string) {}, "tunnel 203.0.113.1:51820"},
		"another one that was never used": {func(a *app, other string) {
			a.ask("connection.connect", set{"profileId": "p1", "exitId": other})
		}, "tunnel 203.0.113.2:51820"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.lookup["exit.example"] = []netip.Addr{addr("203.0.113.1")}
				w.lookup["other.example"] = []netip.Addr{addr("203.0.113.2")}
				w.start()
				a := w.app(ann)
				a.watch(true)
				a.addExitWith("Athens", wg("exit.example:51820", ""))
				a.addProfile("p1", set{"failureMode": "manual"})
				a.wantOp(a.connect("p1"), "ok", "")
				other := a.addExit("Berlin", "other.example:51820")
				a.op(a.ask("connection.pause", set{"minutes": 5}))
				if name == "the same exit" {
					w.mu.Lock()
					clear(w.lookup) // nobody answers any more
					w.mu.Unlock()
				}
				c.end(a, other)
				if name == "the same exit" {
					time.Sleep(5*time.Minute - time.Second)
				}
				// Nobody waits for the name servers of a tunnel that is not there.
				a.within(4*time.Second, "EXIT_ACTIVE")
				if w.os.now() != c.want {
					t.Errorf("applications reach %q", w.os.now())
				}
			})
		})
	}
}

// Filters stop no traffic, so there is nothing to close when their pause ends.
// They come back all the same, also when that did not work at first.
func TestPauseOfTheFiltersEnds(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
		w.refuse(noWay, "Prepare")
		time.Sleep(20 * time.Minute)
		if s := a.snap(); s.State == "BLOCKED" || s.State == "LOCAL_FILTERS" {
			t.Errorf("it says %s", say(s))
		}
		w.refuse(nil)
		a.within(3*time.Minute, "LOCAL_FILTERS")
	})
}

// Only names were filtered before the pause. Whoever connects during it asks for
// a first connection, and one that fails changes nothing.
func TestFirstConnectionInAPauseOfTheFilters(t *testing.T) {
	for name, spoil := range map[string]func(w *world){
		"no way to the exit":       func(w *world) { w.refuse(noWay, "Prepare") },
		"the exit does not answer": func(w *world) { w.os.set(func(o *fakeOS) { o.dead[athens] = true }) },
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a := w.filtering()
				a.addProfile("vpn", set{"failureMode": "manual"})
				a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
				spoil(w)
				if o := a.connect("vpn"); o.Result != "error" {
					t.Fatalf("connecting ended with %q", o.Result)
				}
				time.Sleep(time.Hour)
				if s := a.snap(); s.State != "OFF" || w.os.now() != "open" {
					t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
				}
			})
		})
	}
}
