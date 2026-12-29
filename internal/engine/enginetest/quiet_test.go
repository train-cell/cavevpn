package enginetest

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
)

// quiet is a system whose services do not answer within the time, for example
// right after a start or on a very busy computer.
func (w *world) quiet(on bool) {
	silent := "SYSTEM_SILENT"
	w.os.set(func(o *fakeOS) {
		for _, n := range []string{"dns", "strict-killswitch"} {
			o.caps[n] = contracts.CapabilitiesItemsItem{Name: n, Supported: !on}
			if on {
				o.caps[n] = contracts.CapabilitiesItemsItem{Name: n, ReasonCode: &silent}
			}
		}
	})
	if !on {
		w.os.hook(nil)
		return
	}
	w.refuse(&agentapi.Error{Code: "TIMEOUT", Retryable: true, Params: map[string]any{"reason": silent}}, "Prepare")
}

// Nobody knows whether everything is there. That is no reason to say that
// something is missing: it is asked again, and then it works.
func TestSystemThatDoesNotAnswer(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.quiet(true)
		op := a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(5 * time.Second)
		if s := a.snap(); s.State != "CONNECTING" || w.os.now() != "open" {
			t.Errorf("%s %v, applications reach %q", s.State, s.ReasonCode, w.os.now())
		}
		w.quiet(false)
		a.wantOp(a.op(op), "ok", "")
		a.until("EXIT_ACTIVE")
	})
}

// It never answers. The person hears exactly that, and nothing was changed.
func TestSystemThatNeverAnswers(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.quiet(true)
		began := time.Now()
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1"})), "error", "SYSTEM_SILENT")
		if d := time.Since(began); d < 30*time.Second || d > 3*time.Minute {
			t.Errorf("given up after %v", d)
		}
		if a.until("OFF SYSTEM_SILENT"); w.os.now() != "open" || w.os.count("Guard") != 0 {
			t.Errorf("applications reach %q, guard set %d times", w.os.now(), w.os.count("Guard"))
		}
		// Something that is really missing is still named, and at once.
		w.os.set(func(o *fakeOS) {
			o.caps["wireguard"] = contracts.CapabilitiesItemsItem{Name: "wireguard", Requirements: []string{"kernel-wireguard"}}
		})
		a.refused("connection.connect", set{"profileId": "p1"}, "PROFILE_UNSUPPORTED", "kernel-wireguard")
	})
}

// Nobody is there who would press the button again.
func TestRuleOnASystemThatDoesNotAnswer(t *testing.T) {
	for mode, while := range map[string]string{"strict": "closed", "manual": "open"} {
		t.Run(mode, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": mode, "autoConnect": alone(true, false)})
				a.known(x)
				a.op(a.ask("connection.disconnect", set{}))
				w.quiet(true)
				w.reboot()
				a = w.app(ann)
				a.watch(true)
				time.Sleep(6 * time.Second)
				if w.os.now() != while {
					t.Errorf("applications reach %q while nobody answers", w.os.now())
				}
				w.quiet(false)
				a.within(time.Minute, "EXIT_ACTIVE")
			})
		})
	}
}

// If it is not known whether applications can be made to wait, a strict profile
// does not go on without that.
func TestNoConnectionWithoutKnowingTheHold(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		silent := "SYSTEM_SILENT"
		w.os.set(func(o *fakeOS) {
			o.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified", ReasonCode: &silent}
		})
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1"})), "error", "SYSTEM_SILENT")
		if a.until("OFF SYSTEM_SILENT"); w.os.count("Prepare") != 0 {
			t.Error("it went on")
		}
	})
}

// A service of the system takes the question and never says a word. Whoever
// changes something waits for a few seconds and not for ever, because everybody
// else waits behind that change, also who wants to disconnect.
func TestNobodyWaitsForASystemWithoutAWord(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Capabilities" {
				<-ctx.Done()
			}
			return nil
		})
		time.Sleep(2 * time.Minute) // what was known is too old by now
		// One after the other: the clock of this test stands still while a request
		// waits for its turn.
		began, base := time.Now(), a.send("core.snapshot", set{}, "", nil).Revision
		for { // the app hears early that it takes longer, and asks for the answer again
			f := a.send("connection.connect", set{"profileId": "p1"}, "the-same-question", &base)
			if f.Error == nil {
				break
			}
			if d := time.Since(began); d > 10*time.Second || f.Error.ReasonCode != "TIMEOUT" {
				t.Fatalf("no answer to connecting after %v: %s", d, f.Error.ReasonCode)
			}
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(time.Second) // the attempt asks too
		began = time.Now()
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		if d := time.Since(began); d > 8*time.Second {
			t.Errorf("disconnecting took %v", d)
		}
		if w.os.now() != "open" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

// A computer that hangs gets restarted, so the next start has to stay closed
// whatever the service does meanwhile. Nothing gets out before that either, also
// when somebody has emptied the firewall.
func TestTheNextStartStaysClosed(t *testing.T) {
	for how, again := range map[string]func(w *world){
		"the service is restarted": func(w *world) { w.restart() },
		"the service was killed":   func(w *world) { w.crash() },
		"the computer is started":  func(w *world) { w.reboot() },
		"the guard is gone": func(w *world) {
			w.stop()
			w.os.set(func(o *fakeOS) { o.c.Guard = nil })
			w.start()
		},
	} {
		t.Run(how, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				w.quiet(true)
				w.os.hook(func(ctx context.Context, step string) error {
					if step == "Capabilities" || step == "Prepare" {
						<-ctx.Done()
					}
					return ctx.Err()
				})
				again(w)
				kept := func(when string) {
					t.Helper()
					if !w.os.has("boot") || w.os.now() == "open" {
						t.Errorf("%s: the next start is closed: %v, and applications reach %q", when, w.os.has("boot"), w.os.now())
					}
				}
				time.Sleep(15 * time.Second)
				kept("nobody answers")
				w.quiet(false)
				w.refuse(noWay, "Prepare")
				time.Sleep(2 * time.Hour)
				kept("there is no way to the exit")
				w.os.hook(nil)
				w.os.move(w.os.net)
				a = w.app(ann)
				a.watch(true)
				a.within(20*time.Minute, "EXIT_ACTIVE")
				kept("connected again")
				a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
				if w.os.has("boot") || w.os.now() != "open" {
					t.Errorf("after disconnecting the next start is closed: %v, and applications reach %q", w.os.has("boot"), w.os.now())
				}
			})
		})
	}
}

// The service starts again beside a system that says nothing, and the guard of a
// manual connection is gone. Whatever else is missing, everything is closed, and
// nothing is promised for the next start of the computer.
func TestManualConnectionOnASystemWithoutAWord(t *testing.T) {
	silent := "SYSTEM_SILENT"
	for name, c := range map[string]struct {
		spoil func(w *world)
		runs  bool // the tunnel may go on, with its guard
		lost  bool
	}{
		"the settings are damaged": {func(w *world) {
			_ = os.Remove(w.file(engine.DatabaseFile + "-wal"))
			if err := os.WriteFile(w.file(engine.DatabaseFile), []byte("not a database"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false, true},
		"the keys are locked": {func(w *world) {
			w.secrets.mu.Lock()
			w.secrets.state = "locked"
			w.secrets.mu.Unlock()
		}, false, false},
		"nothing else": {func(*world) {}, true, false},
	} {
		for _, hold := range []string{"", "nobody knows", "no"} {
			t.Run(name+", hold "+hold, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(nil)
					a.wantOp(a.connect("p1"), "ok", "")
					w.stop()
					w.os.set(func(o *fakeOS) { o.c.Guard = nil })
					w.quiet(true)
					w.os.hook(func(ctx context.Context, step string) error {
						if step == "Capabilities" || step == "Inspect" || step == "Prepare" {
							<-ctx.Done()
						}
						return ctx.Err()
					})
					switch hold {
					case "nobody knows":
						w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified", ReasonCode: &silent}
					case "no":
						w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified"}
					}
					c.spoil(w)
					w.start()
					time.Sleep(12 * time.Second)
					a = w.app(ann)
					for _, wait := range []time.Duration{0, time.Hour} {
						time.Sleep(wait)
						now, s := w.os.now(), a.snap()
						if runs := now == "tunnel "+athens; now != "closed" && !(runs && c.runs) || now == "closed" && s.State != "BLOCKED" && !(wait == 0 && s.State == "RECOVERING") {
							t.Errorf("after %v applications reach %q, and it says %s", wait, now, say(s))
						}
					}
					if w.os.has("boot") != (hold == "no" && w.os.now() == "closed") {
						t.Errorf("the next start of the computer is closed: %v", w.os.has("boot"))
					}
					w.quiet(false)
					w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified", Supported: true}
					w.secrets.mu.Lock()
					w.secrets.state = "ready"
					w.secrets.mu.Unlock()
					if !c.lost {
						a.within(3*time.Minute, "EXIT_ACTIVE")
					}
					a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
					if a.until("OFF"); w.os.now() != "open" || w.os.has("boot") {
						t.Errorf("after disconnecting applications reach %q, and the next start is closed: %v", w.os.now(), w.os.has("boot"))
					}
				})
			})
		}
	}
}

// Somebody has disabled what closes the next start of the computer, and the
// system says so. A strict profile does not connect then, but it was promised
// that nothing gets out, so everything is closed until a person decides.
func TestClosedWithoutAPromiseForTheNextStart(t *testing.T) {
	lost := func(w *world) {
		w.os.set(func(o *fakeOS) {
			o.c.Guard, o.c.Boot = nil, false
			o.caps["strict-killswitch"] = contracts.CapabilitiesItemsItem{Name: "strict-killswitch", Requirements: []string{"cavevpn-guard.service"}}
		})
	}
	for how, begin := range map[string]func(w *world, a *app, home string){
		"it was connected": func(w *world, a *app, _ string) {
			a.wantOp(a.connect("p1"), "ok", "")
			w.stop()
			lost(w)
			w.start()
		},
		"a rule connects it": func(w *world, a *app, home string) {
			a.known(home)
			a.op(a.ask("connection.disconnect", set{}))
			lost(w)
			w.reboot()
		},
	} {
		t.Run(how, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict", "autoConnect": alone(true, false)})
				begin(w, a, x)
				a = w.app(ann)
				a.watch(true)
				for _, wait := range []time.Duration{10 * time.Second, time.Hour} {
					time.Sleep(wait)
					if s := a.snap(); w.os.now() != "closed" || val(s.ReasonCode) != "PROFILE_UNSUPPORTED" {
						t.Errorf("after %v it says %s, and applications reach %q", wait, say(s), w.os.now())
					}
				}
				a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
				if w.os.now() != "open" {
					t.Errorf("after disconnecting applications reach %q", w.os.now())
				}
			})
		})
	}
}
