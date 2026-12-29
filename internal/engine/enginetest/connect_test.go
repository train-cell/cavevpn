package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
)

const athens, berlin = "203.0.113.1:51820", "203.0.113.2:51820"

func (w *world) reached(want ...string) {
	w.t.Helper()
	if got := w.os.flows(); !slices.Equal(got, want) {
		w.t.Errorf("applications could reach %q instead of %q", got, want)
	}
}

func TestConnectAndDisconnect(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		s := a.until("EXIT_ACTIVE")
		if *s.ActiveExitID != x || *s.ActiveProfileID != "p1" || s.Desired != "DIRECT" || s.RequestedExitID != nil {
			t.Errorf("wrong link: %+v", s)
		}
		if s.ExitIP.Status != "not-configured" {
			t.Errorf("address %s without a service", s.ExitIP.Status)
		}
		if s.Checks.Block != "pass" || s.Checks.EgressV6 != "unsupported" {
			t.Errorf("checks %+v", s.Checks)
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		a.until("OFF")
		got := a.states()
		if want := []string{"CONNECTING", "CHECKING", "EXIT_ACTIVE", "DISCONNECTING", "OFF"}; !slices.Equal(tail(got, 5), want) {
			t.Errorf("states %v", got)
		}
		w.reached("open", "closed", "tunnel "+athens, "closed", "open")
	})
}

// A strict connection opens the tunnel for applications only after every check.
func TestStrictOpensAfterTheChecks(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		seen := ""
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Verify" {
				seen += w.os.now() + " "
			}
			return nil
		})
		a.wantOp(a.connect("p1"), "ok", "")
		if strings.TrimSpace(seen) != "closed closed" {
			t.Errorf("during the checks applications could reach %q", seen)
		}
		w.reached("open", "closed", "tunnel "+athens)
	})
}

func TestNothingChangesWhenTheStartIsRefused(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Prepare" {
				return &agentapi.Error{Code: "PERMISSION_DENIED"}
			}
			return nil
		})
		a.wantOp(a.connect("p1"), "error", "PERMISSION_DENIED")
		a.until("ERROR PERMISSION_DENIED")
		time.Sleep(5 * time.Minute)
		if n := w.os.count("Prepare"); n != 1 {
			t.Errorf("a refusal was tried %d times", n)
		}
		if n := w.os.count("Hold") + w.os.count("Guard") + w.os.count("Restore"); n != 0 {
			t.Errorf("the system was changed %d times", n)
		}
		w.reached("open")
	})
}

// Cancelling works at every step, and afterwards everything is as it was.
func TestCancelAtEveryStep(t *testing.T) {
	steps := []string{"Prepare", "Hold", "Hold/guard:intended", "Hold/guard:applied", "Hold/boot:applied", "Activate", "Activate/tunnel:applied", "Activate/route:applied", "Activate/dns:applied", "Verify", "Guard", "Guard/guard:intended", "Guard/guard:applied"}
	for _, step := range steps {
		for _, before := range []bool{false, true} {
			name := strings.ReplaceAll(step, "/", "-")
			if before {
				name += " with a connection"
			}
			if before && step == "Hold/boot:applied" {
				continue // it is there already
			}
			t.Run(name, func(t *testing.T) {
				in(t, func(w *world) {
					a, x := w.ready(set{"failureMode": "strict"})
					y := a.addExit("Berlin", berlin)
					if before {
						a.wantOp(a.connect("p1"), "ok", "")
					}
					gate, reached := make(chan struct{}), make(chan struct{})
					var once atomic.Bool
					w.os.hook(func(ctx context.Context, s string) error {
						if s != step || once.Swap(true) {
							return nil
						}
						close(reached)
						select {
						case <-ctx.Done():
						case <-gate:
						}
						return nil
					})
					flow := len(w.os.flows())
					op := a.ask("connection.connect", set{"profileId": "p1", "exitId": y})
					select {
					case <-reached:
					case <-time.After(time.Minute):
						t.Fatal("the step did not come")
					}
					a.wantOp(a.op(a.ask("connection.cancel", set{"operationId": op["operationId"]})), "ok", "")
					a.wantOp(a.op(op), "cancelled", "")
					close(gate)
					if before {
						if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != x || s.RequestedExitID != nil {
							b, _ := json.Marshal(s)
							t.Errorf("back on the wrong exit: %s\n%q %q", b, w.os.flows(), w.os.calls)
						}
						if got := w.os.flows()[flow-1:]; slices.Contains(got, "open") {
							t.Errorf("a gap on the way back: %q", got)
						}
						return
					}
					a.until("OFF")
					if w.os.now() != "open" || w.os.has("boot") || w.os.has("dns") {
						t.Errorf("something is left: %q", w.os.now())
					}
				})
			})
		}
	}
}

// The second call to the guard opens the tunnel for applications. When it
// succeeds after something newer was asked for, it has to be taken back.
func TestLateSuccessDoesNotOpenAnOlderAttempt(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		y := a.addExit("Berlin", berlin)
		var newer map[string]any
		var once atomic.Bool
		w.os.set(func(o *fakeOS) { o.deaf = true })
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Guard/guard:intended" && !once.Swap(true) {
				newer = a.ask("connection.connect", set{"profileId": "p1", "exitId": y})
			}
			return nil
		})
		a.wantOp(a.connect("p1"), "cancelled", "")
		a.wantOp(a.op(newer), "ok", "")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != y {
			t.Error("the older request won")
		}
		// The adapter ignored that it should stop, so the old tunnel was open for
		// a moment. The next change closes it, before anything of the new one.
		w.reached("open", "closed", "tunnel "+athens, "closed", "tunnel "+berlin)
		for _, ev := range a.events("connection.state") {
			var s contracts.Snapshot
			_ = json.Unmarshal(ev, &s)
			if s.State == "EXIT_ACTIVE" && *s.ActiveExitID != y {
				t.Error("the older attempt was shown as connected")
			}
		}
	})
}

func TestSwitchHasNoGap(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		y := a.addExit("Berlin", berlin)
		a.ask("connection.connect", set{"profileId": "p1", "exitId": x})
		a.until("EXIT_ACTIVE")
		a.wantOp(a.op(a.ask("connection.switch", set{"exitId": y})), "ok", "")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != y {
			t.Error("still on the old exit")
		}
		w.reached("open", "closed", "tunnel "+athens, "closed", "tunnel "+berlin)

		// An exit that does not work leads back to the one that did.
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		a.wantOp(a.op(a.ask("connection.switch", set{"exitId": x})), "error", "NO_HANDSHAKE")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != y {
			t.Error("not back on the working exit")
		}
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}

		// One that is refused before anything changed does not even interrupt.
		flow := len(w.os.flows())
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Prepare" {
				return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"something"}}}
			}
			return nil
		})
		a.wantOp(a.op(a.ask("connection.switch", set{"exitId": x})), "error", "PROFILE_UNSUPPORTED")
		s := a.until("EXIT_ACTIVE")
		if *s.ActiveExitID != y {
			t.Errorf("active is %s", *s.ActiveExitID)
		}
		if s.RequestedExitID != nil {
			t.Errorf("the refused exit is still asked for: %s", *s.RequestedExitID)
		}
		if got := w.os.flows(); len(got) != flow {
			t.Errorf("the working connection was touched: %d changes, then %q", flow, got)
		}
	})
}

func TestSixFailuresAndThenAPersonDecides(t *testing.T) {
	for mode, end := range map[string]struct{ state, flow string }{
		"manual": {"OFF NO_HANDSHAKE", "open"},
		"strict": {"BLOCKED NO_HANDSHAKE", "closed"},
	} {
		t.Run(mode, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": mode})
				w.os.set(func(o *fakeOS) { o.dead[athens] = true })
				begin := time.Now()
				// Linux notices after a minute that nothing comes back through the
				// tunnel. An attempt knows that by itself, and it is no new reason.
				silent := time.AfterFunc(50*time.Second, func() { w.os.emit(platform.EventTunnelLost) })
				defer silent.Stop()
				a.wantOp(a.connect("p1"), "error", "NO_HANDSHAKE")
				took := time.Since(begin)
				if n := w.os.count("Prepare"); n != 7 {
					t.Errorf("%d attempts instead of one and six more", n)
				}
				if took < 61*time.Second || took > 90*time.Second {
					t.Errorf("the waits took %v", took)
				}
				a.until(end.state)
				if w.os.now() != end.flow {
					t.Errorf("applications can reach %q", w.os.now())
				}
				n := w.os.count("Prepare")
				time.Sleep(10 * time.Minute)
				if w.os.count("Prepare") != n {
					t.Error("it still tries on its own")
				}
				a.until(end.state)
				if mode == "manual" {
					return
				}
				// Another network is a reason to try again.
				w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
				w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
				a.until("EXIT_ACTIVE")
				if slices.Contains(w.os.flows()[1:], "open") {
					t.Errorf("a gap: %q", w.os.flows())
				}
			})
		})
	}
}

// Something takes the tunnel away while everything is closed because the exit is
// dead, or only its routes or its DNS. Nobody can look through what is not there,
// so it has to be made again, or the exit could come back unnoticed.
func TestTunnelTakenAwayWhileBlocked(t *testing.T) {
	for name, gone := range map[string][]string{"all of it": {"dns", "route", "tunnel"}, "the tunnel": {"tunnel"}, "the routes": {"route"}, "the DNS": {"dns"},
		"and leads elsewhere": {}} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				w.os.set(func(o *fakeOS) { o.dead[athens] = true })
				a.wantOp(a.connect("p1"), "error", "NO_HANDSHAKE")
				a.until("BLOCKED NO_HANDSHAKE")
				attempts := w.os.count("Prepare")
				w.os.set(func(o *fakeOS) {
					for _, id := range gone {
						o.remove(id)
					}
					if len(gone) == 0 {
						o.c.Tunnel = berlin
					}
				})
				w.os.emit(platform.EventTunnelLost)
				for range 10 {
					time.Sleep(time.Minute)
					a.until("BLOCKED NO_HANDSHAKE")
				}
				if n := w.os.count("Prepare") - attempts; n != 0 {
					t.Errorf("%d new attempts although nobody answers", n)
				}
				w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
				a.within(2*time.Minute, "EXIT_ACTIVE")
				if slices.Contains(w.os.flows()[1:], "open") {
					t.Errorf("a gap: %q", w.os.flows())
				}
			})
		})
	}
}

// A program that manages networks can put an earlier exit back on our link while
// it is in use. A check notices, and a new attempt leads to the chosen exit.
func TestTunnelLeadsElsewhere(t *testing.T) {
	for _, mode := range []string{"strict", "manual"} {
		t.Run(mode, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": mode})
				a.wantOp(a.connect("p1"), "ok", "")
				a.until("EXIT_ACTIVE")
				seen, made := len(a.states()), w.os.count("Activate")
				w.os.set(func(o *fakeOS) { o.c.Tunnel = berlin })
				time.Sleep(5 * time.Minute)
				a.until("EXIT_ACTIVE")
				at := ""
				w.os.set(func(o *fakeOS) { at = o.c.Tunnel })
				if n := w.os.count("Activate") - made; at != athens || n != 1 {
					t.Errorf("after %d attempts the tunnel leads to %q", n, at)
				}
				if !slices.Contains(a.states()[seen:], "BLOCKED TUNNEL_LOST") {
					t.Errorf("nobody was told: %q", a.states()[seen:])
				}
				// It says "blocked", so nothing may go around the tunnel, in both modes.
				if slices.Contains(w.os.flows()[1:], "open") {
					t.Errorf("a gap: %q", w.os.flows())
				}
			})
		})
	}
}

// The same with the wrong exit. It is made again behind the closed guard, and
// only the right address opens it.
func TestTunnelTakenAwayFromAWrongExit(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		w.says("198.51.100.99", nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		closed := len(w.os.flows())
		w.os.set(func(o *fakeOS) { o.remove("tunnel"); o.remove("route"); o.remove("dns") })
		time.Sleep(5 * time.Minute)
		if s := a.until("BLOCKED EXIT_MISMATCH"); w.os.now() != "closed" || s.Checks.Block != "pass" {
			t.Errorf("applications reach %q, block %s", w.os.now(), s.Checks.Block)
		}
		if f := w.os.flows()[closed:]; len(f) != 0 {
			t.Errorf("applications reached %q", f)
		}
		w.says("198.51.100.7", nil)
		a.within(3*time.Minute, "EXIT_ACTIVE")
	})
}

// "Lost, it reconnects by itself" is only said while that is what happens. A
// first attempt has lost nothing, and after the last one nothing is promised.
func TestLostIsOnlySaidWhileItReconnects(t *testing.T) {
	for _, finding := range []struct{ check, reason, lost string }{
		{"tunnel", "NO_HANDSHAKE", "TUNNEL_LOST"},
		{"tunnel", "", "TUNNEL_LOST"}, // the check gave no answer in time
		{"route", "ROUTE_OUTSIDE_TUNNEL", "ROUTE_LOST"},
	} {
		named := finding.reason
		if named == "" {
			named = "TIMEOUT"
		}
		breaks := func(w *world) {
			status := "fail"
			if finding.reason == "" {
				status = "unknown"
			}
			w.os.set(func(o *fakeOS) {
				o.broken[finding.check] = platform.Finding{Status: status, ReasonCode: finding.reason}
			})
		}
		t.Run("first attempt "+named, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				breaks(w)
				n := len(a.states())
				a.wantOp(a.connect("p1"), "error", named)
				a.until("BLOCKED " + named)
				for _, s := range a.states()[n:] {
					if strings.HasSuffix(s, "_LOST") {
						t.Errorf("it was never connected and says %q", s)
					}
				}
			})
		})
		t.Run("was connected "+named, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				breaks(w)
				w.os.emit(platform.EventTunnelLost)
				time.Sleep(20 * time.Second)
				if s := a.snap(); s.Operation.Result != "pending" || say(s) != "BLOCKED "+finding.lost && s.State != "CHECKING" {
					t.Errorf("between two attempts: %s, operation %s", say(s), s.Operation.Result)
				}
				time.Sleep(3 * time.Minute)
				if s := a.snap(); s.Operation.Result != "error" || say(s) != "BLOCKED "+named {
					t.Errorf("given up: %s, operation %s", say(s), s.Operation.Result)
				}
				// Nobody promises it, and still nobody has to come back for it.
				w.os.set(func(o *fakeOS) { delete(o.broken, finding.check) })
				a.within(2*time.Minute, "EXIT_ACTIVE")
			})
		})
	}
}

// A tunnel that ends unexpectedly leaves traffic stopped, also in manual mode.
// Between two attempts the agent waits longer and longer. A person who asks for
// a check does not have to.
func TestCheckDoesNotWaitForTheNextAttempt(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		a.until("BLOCKED TUNNEL_LOST")
		n := w.os.count("Prepare")
		for end := n + 4; w.os.count("Prepare") < end; {
			_ = nap(20)
		}
		a.until("BLOCKED TUNNEL_LOST")
		_ = nap(40)
		w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
		a.ask("health.run", set{"checks": []string{"tunnel"}, "revealExitIp": false})
		a.within(2*time.Second, "EXIT_ACTIVE")
	})
}

func TestLostTunnel(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		s := a.until("BLOCKED TUNNEL_LOST")
		if s.Operation == nil || s.Operation.Result != "pending" {
			t.Error("nothing says that it tries again")
		}
		w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
		a.until("EXIT_ACTIVE")
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
		// The regular check notices it as well when no event comes.
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		a.within(time.Minute, "BLOCKED TUNNEL_LOST")
	})
}

func TestOneFailedCheckIsNotALoss(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		n := len(a.states())
		var once atomic.Bool
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Verify" {
				w.os.mu.Lock()
				w.os.broken = map[string]platform.Finding{}
				if !once.Swap(true) {
					w.os.broken["tunnel"] = platform.Finding{Status: "fail", ReasonCode: "NO_HANDSHAKE"}
				}
				w.os.mu.Unlock()
			}
			return nil
		})
		time.Sleep(5 * time.Minute)
		if got := a.states(); !once.Load() || len(got) != n {
			t.Errorf("states %v", got[n:])
		}
	})
}

func TestBlockIsOnlyClaimedWithProof(t *testing.T) {
	for code, want := range map[string]string{
		"GUARD_NOT_CONFIRMED": "ERROR TUNNEL_LOST",
		"FLOW_NOT_OBSERVED":   "CHECKING TUNNEL_LOST", // no network to try it with
	} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": "strict"})
			a.connect("p1")
			w.os.set(func(o *fakeOS) {
				o.dead[athens] = true
				o.broken["block"] = platform.Finding{Status: "unknown", ReasonCode: code}
			})
			n := len(a.states())
			w.os.emit(platform.EventTunnelLost)
			a.until(want)
			time.Sleep(10 * time.Minute)
			if s := a.states()[n:]; slices.ContainsFunc(s, func(s string) bool { return strings.HasPrefix(s, "BLOCKED") }) {
				t.Errorf("%s: states %v", code, s)
			}
		})
	}
}

func TestDoubleClick(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		base := a.snap().Revision
		a.rev = &base // both clicks come from the same picture
		tray := w.app(ann)
		tray.rev = &base
		one := a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(20 * time.Millisecond)
		two, three := a.ask("connection.connect", set{"profileId": "p1"}), tray.ask("connection.connect", set{"profileId": "p1"})
		if one["operationId"] != two["operationId"] || one["operationId"] != three["operationId"] {
			t.Error("two clicks started two operations")
		}
		a.wantOp(a.op(one), "ok", "")
		if n := w.os.count("Prepare"); n != 1 {
			t.Errorf("%d attempts", n)
		}
	})
}

func TestOnlyTheLastChoiceCounts(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		y, z := a.addExit("Berlin", berlin), a.addExit("Oslo", "203.0.113.3:51820")
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Activate" {
				select {
				case <-time.After(3 * time.Second):
				case <-ctx.Done():
				}
			}
			return nil
		})
		one := a.ask("connection.connect", set{"profileId": "p1", "exitId": x})
		time.Sleep(time.Second)
		two := a.ask("connection.connect", set{"profileId": "p1", "exitId": y})
		three := a.ask("connection.connect", set{"profileId": "p1", "exitId": z})
		if s := a.snap(); *s.RequestedExitID != z || s.ActiveExitID != nil {
			t.Errorf("the request is not shown: %+v", s)
		}
		a.wantOp(a.op(one), "cancelled", "")
		a.wantOp(a.op(two), "cancelled", "")
		a.wantOp(a.op(three), "ok", "")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != z {
			t.Error("not the last choice")
		}
		if slices.Contains(w.os.flows(), "tunnel "+athens) || slices.Contains(w.os.flows(), "tunnel "+berlin) {
			t.Errorf("an old choice was opened: %q", w.os.flows())
		}
	})
}

func TestTimeLimits(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		var first atomic.Int64
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Activate" {
				begin := time.Now()
				<-ctx.Done()
				first.CompareAndSwap(0, int64(time.Since(begin)))
			}
			return nil
		})
		op := a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(20 * time.Second)
		if got := time.Duration(first.Load()); got != 15*time.Second {
			t.Errorf("the tunnel had %v", got)
		}
		a.op(a.ask("connection.cancel", set{"operationId": op["operationId"]}))
		a.until("OFF")
	})
}

// While the system waits for a person, the time does not count, and everybody
// can see what it waits for.
func TestPermissionPrompt(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			w.os.hook(func(ctx context.Context, step string) error {
				if step != "Activate" {
					return nil
				}
				platform.Prompt(ctx, true)
				time.Sleep(50 * time.Second)
				platform.Prompt(ctx, false)
				if !allowed {
					return &agentapi.Error{Code: "PERMISSION_DENIED"}
				}
				return ctx.Err()
			})
			op := a.ask("connection.connect", set{"profileId": "p1"})
			time.Sleep(40 * time.Second)
			s := a.snap()
			if s.Operation.ReasonCode == nil || *s.Operation.ReasonCode != "PERMISSION_PENDING" || s.Operation.Result != "pending" {
				t.Errorf("the prompt is not shown: %+v", s.Operation)
			}
			if allowed {
				a.wantOp(a.op(op), "ok", "")
				a.until("EXIT_ACTIVE")
				return
			}
			a.wantOp(a.op(op), "error", "PERMISSION_DENIED")
			a.until("ERROR PERMISSION_DENIED")
			if w.os.count("Prepare") != 1 || w.os.now() != "open" {
				t.Errorf("after a refusal: %d attempts, applications reach %q", w.os.count("Prepare"), w.os.now())
			}
		})
	}
}

func TestPause(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.refused("connection.pause", set{"minutes": 5}, "CONFLICT", "NOT_CONNECTED")
		a.connect("p1")
		a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
		s := a.until("PAUSED")
		if end, err := time.Parse(time.RFC3339, *s.PausedUntil); err != nil || time.Until(end) > 5*time.Minute || time.Until(end) < 4*time.Minute {
			t.Errorf("paused until %v", s.PausedUntil)
		}
		if w.os.now() != "open" {
			t.Errorf("paused, and applications reach %q", w.os.now())
		}
		time.Sleep(4 * time.Minute)
		a.until("PAUSED")
		a.within(90*time.Second, "EXIT_ACTIVE")

		// Standby that is longer than the pause ends it at once.
		a.op(a.ask("connection.pause", set{"minutes": 30}))
		w.sleep(time.Hour)
		w.os.emit(platform.EventResume)
		a.within(10*time.Second, "EXIT_ACTIVE")
		if got := a.states(); !slices.Contains(tail(got, 3), "CHECKING") {
			t.Errorf("it was not checked again: %v", got)
		}

		// By hand. When the way back fails, traffic stays stopped.
		a.op(a.ask("connection.pause", set{"minutes": 5}))
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		a.ask("connection.resume", set{})
		a.until("BLOCKED TUNNEL_LOST")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

func TestStrictCannotPause(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		a.refused("connection.pause", set{"minutes": 5}, "CONFLICT", "STRICT_CANNOT_PAUSE")
		a.until("EXIT_ACTIVE")
	})
}

func TestSleepAndNetworkChange(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		w.os.emit(platform.EventSuspend)
		a.until("CHECKING")
		w.sleep(time.Hour)
		w.os.emit(platform.EventResume)
		a.until("EXIT_ACTIVE")
		n := len(a.states())
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		time.Sleep(time.Second)
		if got := a.states()[n:]; !slices.Equal(got, []string{"CHECKING NETWORK_CHANGED", "EXIT_ACTIVE"}) {
			t.Errorf("states %v", got)
		}
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
	})
}

func TestTamperedGuard(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		w.os.set(func(o *fakeOS) { o.c.Guard = nil })
		w.os.emit(platform.EventGuardTampered)
		time.Sleep(3 * time.Second)
		a.until("EXIT_ACTIVE")
		got := a.states()
		if !slices.Contains(got, "ERROR GUARD_TAMPERED") {
			t.Errorf("nobody was told: %v", got)
		}
		if !w.os.has("guard") {
			t.Error("the guard is not back")
		}
	})
}

// Nobody claims to be off before the system confirmed it.
func TestOffOnlyWhenConfirmed(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Restore/route" {
				return errors.New("some text of the system")
			}
			return nil
		})
		op := a.op(a.ask("connection.disconnect", set{}))
		a.wantOp(op, "error", "INTERNAL")
		a.until("ERROR INTERNAL")
		if slices.Contains(tail(a.states(), 2), "OFF") {
			t.Error("it said that it is off")
		}
		r := a.ask("recovery.inspect", set{})
		if r["needed"] != true || r["guardActive"] != true {
			t.Errorf("report %v", r)
		}
		w.os.hook(nil)
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		a.until("OFF")
		if w.os.now() != "open" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

func TestLimitsOfTheSystemAreNamed(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.os.set(func(o *fakeOS) {
			o.caps["strict-killswitch"] = contracts.CapabilitiesItemsItem{Name: "strict-killswitch", Requirements: []string{"cavevpn-guard.service"}}
		})
		time.Sleep(2 * time.Minute)
		a.refused("connection.connect", set{"profileId": "p1"}, "PROFILE_UNSUPPORTED", "cavevpn-guard.service")
		// As soon as it is there, it works.
		w.os.set(func(o *fakeOS) {
			o.caps["strict-killswitch"] = contracts.CapabilitiesItemsItem{Name: "strict-killswitch", Supported: true}
		})
		a.wantOp(a.connect("p1"), "ok", "")
	})
}

func TestClosingTheWindowChangesNothing(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Activate" {
				a.c.Close()
				synctest.Wait()
			}
			return nil
		})
		a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(time.Second)
		w.app(ann).until("EXIT_ACTIVE")
	})
}

// A hostile network answers with an address of its own when the name of an exit
// is looked up. Nobody there has the key of the exit, so no tunnel comes up.
// Strict protection stays closed and says that the exit does not answer. A name
// can be asked for again only after the person has disconnected.
func TestForgedAddressOfAnExit(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		x := a.addExit("By name", "exit.example.org:51820")
		a.addProfile("p1", set{"failureMode": "strict", "preferredExitId": x})
		answer := func(ip string) {
			w.mu.Lock()
			w.lookup["exit.example.org"] = []netip.Addr{addr(ip)}
			w.mu.Unlock()
		}
		answer("192.0.2.66")
		w.os.set(func(o *fakeOS) { o.dead["192.0.2.66:51820"] = true })
		a.ask("connection.connect", set{"profileId": "p1"})
		a.until("BLOCKED NO_HANDSHAKE") // after all attempts, not only the first one
		if flow := w.os.flows(); slices.Contains(flow[1:], "open") || w.os.now() != "closed" {
			t.Errorf("applications reached %q", flow)
		}
		answer("203.0.113.2")
		a.op(a.ask("connection.disconnect", set{}))
		a.ask("connection.connect", set{"profileId": "p1"})
		a.until("EXIT_ACTIVE")
		if w.os.now() != "tunnel "+berlin {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

// An exit is known by name and was never used. While the old tunnel is still
// up, the name can be looked up through it.
func TestSwitchToAnExitKnownByName(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": mode})
			x := a.addExit("By name", "exit.example.org:51820")
			w.mu.Lock()
			w.lookup["exit.example.org"] = append(w.lookup["exit.example.org"], addr("203.0.113.2"))
			w.mu.Unlock()
			a.connect("p1")
			a.wantOp(a.op(a.ask("connection.switch", set{"exitId": x})), "ok", "")
			a.until("EXIT_ACTIVE")
			if now := w.os.now(); now != "tunnel 203.0.113.2:51820" || slices.Contains(w.os.flows()[1:], "open") {
				t.Errorf("%s: applications reach %q after %q", mode, now, w.os.flows())
			}
		})
	}
}

// The exit in use turned out to be the wrong one, so applications wait. The one
// to go to instead is known by name and was never used. The system cannot look
// the name up, because it waits as well. The servers of the held tunnel can.
func TestAwayFromAWrongExitByName(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		other := a.addExit("By name", "exit.example.org:51820")
		w.mu.Lock()
		w.lookup["exit.example.org"] = []netip.Addr{addr("203.0.113.2")}
		w.mu.Unlock()
		w.says(ofSomebody, nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		w.says("", errSilent)
		before := len(w.os.flows())
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1", "exitId": other})), "ok", "")
		if now := w.os.now(); now != "tunnel "+berlin || slices.Contains(w.os.flows()[before:], "open") {
			t.Errorf("applications reach %q after %q", now, w.os.flows()[before:])
		}
	})
}
