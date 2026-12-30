package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
)

var errSilent = errors.New("no answer")

// busy keeps programs sending and receiving until the test ends.
func (w *world) busy() (stop func()) {
	quit, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		for {
			select {
			case <-quit:
				return
			case <-time.After(time.Second):
				w.os.set(func(o *fakeOS) { o.tx, o.rx = o.tx+900, o.rx+9000 })
			}
		}
	}()
	return func() { close(quit); <-over }
}

// wait ends the test when something does not happen in time.
func (w *world) wait(d time.Duration, what string, happened func() bool) {
	w.t.Helper()
	for end := time.Now().Add(d); !happened(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("after %v: not %s", d, what)
		}
	}
}

// passed is how long applications could get out during d.
func (w *world) passed(d time.Duration) (total time.Duration) {
	const step = 100 * time.Millisecond
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(step) {
		if w.os.now() != "closed" {
			total += step
		}
	}
	return total
}

// An exit was seen at a wrong address, and then the service says nothing more.
// Whatever happens after that, only the right address opens the way again.
func TestSilenceNeverClearsAWrongAddress(t *testing.T) {
	for name, then := range map[string]func(w *world, a *app) *app{
		"nothing happens": func(_ *world, a *app) *app { return a },
		"another network": func(w *world, a *app) *app {
			w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
			return a
		},
		"standby": func(w *world, a *app) *app {
			w.os.emit(platform.EventSuspend)
			w.sleep(time.Hour)
			w.os.emit(platform.EventResume)
			return a
		},
		"the agent starts again":    func(w *world, _ *app) *app { w.restart(); return w.app(ann) },
		"the agent is killed":       func(w *world, _ *app) *app { w.crash(); return w.app(ann) },
		"the computer starts again": func(w *world, _ *app) *app { w.reboot(); return w.app(ann) },
		"the person tries again": func(_ *world, a *app) *app {
			a.wantOp(a.connect("p2"), "error", "EXIT_MISMATCH")
			return a
		},
		"the person comes back a day later": func(w *world, a *app) *app {
			a.op(a.ask("connection.disconnect", set{}))
			time.Sleep(24 * time.Hour)
			w.restart()
			a = w.app(ann)
			a.wantOp(a.connect("p2"), "error", "EXIT_MISMATCH")
			return a
		},
		"the person goes on without confirmation": func(_ *world, a *app) *app {
			a.op(a.ask("connection.connect", set{"profileId": "p2", "allowUnverifiedExitIp": true}))
			return a
		},
		"the person switches the service off": func(_ *world, a *app) *app {
			a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
			return a
		},
		"the tunnel is lost as well": func(w *world, a *app) *app {
			w.os.set(func(o *fakeOS) { o.dead[athens] = true })
			w.os.emit(platform.EventTunnelLost)
			time.Sleep(5 * time.Minute)
			w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
			return a
		},
	} {
		for kind, change := range map[string]set{
			"strict":            {"failureMode": "strict"},
			"film":              {"failureMode": "strict", "preset": "movie"},
			"needs the address": {"blockWithoutExitIp": true},
		} {
			t.Run(name+", "+kind, func(t *testing.T) {
				t.Parallel()
				in(t, func(w *world) {
					a, x := w.ready(set{"failureMode": "strict"})
					a.known(x)
					a.addProfile("p2", change)
					a.wantOp(a.connect("p2"), "ok", "")
					defer w.busy()()
					w.says("198.51.100.99", nil)
					a.within(40*time.Minute, "BLOCKED EXIT_MISMATCH")
					w.says("", errSilent)
					before := len(w.os.flows())
					a = then(w, a)
					time.Sleep(20 * time.Minute)
					for _, f := range w.os.flows()[before:] {
						if strings.Contains(f, "tunnel") {
							t.Errorf("applications reached %q", f)
						}
					}
					s := a.snap()
					if s.State == "OFF" && kind == "needs the address" {
						// Not strict: it ends with the computer or with the person, and then
						// everybody has the ordinary network and reads that.
						return
					}
					if say(s) != "BLOCKED EXIT_MISMATCH" || w.os.now() != "closed" {
						t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
					}
					if strings.Contains(name, "off") {
						a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
					}
					w.says("198.51.100.7", nil)
					a.within(3*time.Minute, "EXIT_ACTIVE")
				})
			})
		}
	}
}

// Nothing about the exit or its address can be read in what is kept.
func TestWhatIsKeptOfAWrongAddress(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		journal := func() string {
			b, err := os.ReadFile(filepath.Join(w.dir, engine.JournalFile))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		if strings.Contains(journal(), `"wrong"`) {
			t.Fatal("something is wrong already")
		}
		w.says("198.51.100.99", nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		_, line, ok := strings.Cut(journal(), `"wrong"`)
		if !ok {
			t.Fatal("nothing is kept")
		}
		if line, _, _ = strings.Cut(line, "\n"); strings.Contains(line, x) {
			t.Errorf("it names the exit: %s", line)
		}
		w.nowhere("198.51.100.99")
		w.nowhere("198.51.100.7")
	})
}

// A provider may move an exit for good. The person accepts the address that was
// seen, and that is the only other way out.
func TestAcceptedAddressOpensAgain(t *testing.T) {
	for name, first := range map[string]bool{"seen while connected": false, "seen at the first attempt": true} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict"})
				a.known(x)
				if first {
					a.op(a.ask("connection.disconnect", set{}))
				}
				w.says("198.51.100.99", nil)
				if first {
					a.wantOp(a.connect("p1"), "error", "EXIT_MISMATCH")
				}
				a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
				w.says("", errSilent)
				tried := w.os.count("Activate")
				time.Sleep(10 * time.Minute) // what was seen is not forgotten in the meantime
				if n := w.os.count("Activate") - tried; n > 0 {
					t.Errorf("%d attempts that could only end the same way", n)
				}
				w.says("198.51.100.99", nil)
				a.ask("exits.confirmIp", set{"exitId": x})
				a.within(time.Second, "EXIT_ACTIVE")
				if s := a.snap(); s.ExitIP.Status != "verified" {
					t.Errorf("address %s", s.ExitIP.Status)
				}
			})
		})
	}
	t.Run("in manual mode", func(t *testing.T) {
		in(t, func(w *world) {
			a, x := w.ready(nil)
			a.known(x)
			w.says("198.51.100.99", nil)
			a.within(10*time.Minute, "ERROR EXIT_MISMATCH")
			w.says("", errSilent)
			time.Sleep(20 * time.Minute)
			a.until("ERROR EXIT_MISMATCH") // it is still the last thing anybody said
			w.says("198.51.100.99", nil)
			a.ask("exits.confirmIp", set{"exitId": x})
			a.within(time.Second, "EXIT_ACTIVE")
		})
	})
}

// Attempts can end before they touch the guard. A strict profile is held back
// all the same, from the moment the connection is lost.
func TestLostConnectionIsHeldBack(t *testing.T) {
	for name, spoil := range map[string]func(w *world){
		"nothing else": func(*world) {},
		"keys are locked": func(w *world) {
			w.secrets.mu.Lock()
			w.secrets.state = "locked"
			w.secrets.mu.Unlock()
		},
		"the system refuses the plan": func(w *world) {
			w.os.hook(func(_ context.Context, step string) error {
				if step == "Prepare" {
					return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"reason": "OVERLAP"}}
				}
				return nil
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a := w.filtered()
				defer w.busy()()
				spoil(w)
				w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrFilter })
				w.wait(time.Minute, "held back", func() bool { return w.os.now() == "closed" })
				if open := w.passed(10 * time.Minute); open > 0 {
					t.Errorf("applications passed for %v of 10 minutes", open)
				}
				if s := a.snap(); s.State != "BLOCKED" || s.Checks.Block != "pass" {
					t.Errorf("%s, block %s", say(s), s.Checks.Block)
				}
			})
		})
	}
}

// The guard cannot be closed for a while. Nobody says that it is, and it is
// closed as soon as that works. Some systems can only compare the guard with the
// one that was set last, and then say that all is well.
func TestGuardThatCannotBeClosed(t *testing.T) {
	for name, blind := range map[string]bool{"the system sees that it is open": false, "the system sees nothing wrong": true} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a := w.filtered()
				defer w.busy()()
				refuse := func(steps ...string) {
					w.os.hook(func(_ context.Context, step string) error {
						if slices.Contains(steps, step) {
							return errors.New("some text of the system")
						}
						return nil
					})
				}
				refuse("Hold", "Prepare") // an attempt would try the same again
				if blind {
					w.os.set(func(o *fakeOS) { o.broken["block"] = finding("pass", "") })
				}
				w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrFilter })
				w.wait(time.Minute, "noticed", func() bool { return a.snap().State != "EXIT_ACTIVE" })
				for range 600 {
					if s := say(a.snap()); strings.HasPrefix(s, "BLOCKED") {
						t.Fatalf("it says %s, and applications reach %q", s, w.os.now())
					}
					time.Sleep(100 * time.Millisecond)
				}
				refuse("Prepare")
				time.Sleep(3 * time.Second)
				if s := say(a.snap()); w.os.now() != "closed" || !strings.HasPrefix(s, "BLOCKED") {
					t.Errorf("three seconds after it could be closed: %s, applications reach %q", s, w.os.now())
				}
			})
		})
	}
}

// This system cannot hold back only the applications, so a question about the
// address lets them out as well. After a wrong answer nobody but a person
// starts one.
func TestNoAttemptByItselfWithoutHold(t *testing.T) {
	in(t, func(w *world) {
		w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified"}
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		w.says("198.51.100.99", nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		w.says("", errSilent)
		stays := func(what string) {
			t.Helper()
			before := len(w.os.flows())
			if open := w.passed(10 * time.Minute); open > 0 || len(w.os.flows()) != before {
				t.Errorf("%s: open for %v, %q", what, open, w.os.flows()[before:])
			}
			a.until("BLOCKED EXIT_MISMATCH")
		}
		stays("nothing happens")
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		stays("another network")
		w.restart()
		a = w.app(ann)
		stays("the agent starts again")
		a.wantOp(a.connect("p1"), "error", "EXIT_MISMATCH")
		stays("after the person tried it")
		w.says("198.51.100.7", nil)
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
	})
}

// A question that belongs to a change of the network is still open when the
// check ended early, because nothing came back or somebody interrupted it.
func TestAddressStaysOwed(t *testing.T) {
	for _, preset := range []string{"none", "movie"} {
		t.Run(preset, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict"})
				a.known(x)
				a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
				a.addProfile("p2", set{"failureMode": "strict", "dnsPolicy": "local-filter", "preset": preset})
				a.wantOp(a.connect("p2"), "ok", "")
				stop := w.busy()
				time.Sleep(20 * time.Second)
				stop()
				var slow atomic.Bool
				slow.Store(true)
				w.os.hook(func(ctx context.Context, step string) error {
					if step == "Verify" && slow.Load() {
						select {
						case <-ctx.Done():
						case <-time.After(4900 * time.Millisecond):
						}
					}
					return nil
				})
				w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrNoAnswer })
				w.says("", errSilent)
				w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
				time.Sleep(14 * time.Second)
				if s := say(a.snap()); s != "CHECKING TUNNEL_SILENT" {
					t.Fatalf("the tunnel is not silent: %s", s)
				}
				slow.Store(false)
				w.dns.set(func(d *fakeDNS) { d.checkErr = nil })
				w.says("198.51.100.99", nil)
				defer w.busy()()
				a.within(8*time.Second, "BLOCKED EXIT_MISMATCH")
			})
		})
	}
}

// Somebody takes a rule back while a wrong address is asked for once more.
func TestInterruptedSecondQuestion(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		defer w.busy()()
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": set{"source": "this-device", "destination": "192.168.1.20", "service": "printer", "action": "allow", "reason": "", "minutes": 60}})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		a.ask("policy.confirm", set{"changeId": pv["changeId"]})
		rule := ""
		for _, r := range a.ask("service.status", set{})["rules"].([]any) {
			if m := r.(map[string]any); m["builtin"] == false {
				rule = m["ruleId"].(string)
			}
		}
		out := a.ask("policy.preview", set{"kind": "firewall-rule", "removeRuleId": rule})
		w.says("198.51.100.99", nil)
		n := w.questions()
		w.wait(6*time.Minute, "asked a second time", func() bool { return w.questions() >= n+2 })
		a.apply(out)
		time.Sleep(time.Second)
		if s := say(a.snap()); s != "BLOCKED EXIT_MISMATCH" || w.os.now() != "closed" {
			t.Errorf("%s, and applications reach %q", s, w.os.now())
		}
	})
}

// With names from the exit the adapter asks as well, and it may have less
// patience than the agent, or find out nothing in that time.
func TestLateNamesFromTheExit(t *testing.T) {
	for name, c := range map[string]struct {
		dns  platform.Finding
		err  error // of the question the agent asks itself
		want string
	}{
		"nobody has an answer":                 {finding("fail", "DNS_UNAVAILABLE"), context.DeadlineExceeded, "DEGRADED DNS_NO_ANSWER"},
		"only the agent has one":               {finding("fail", "DNS_UNAVAILABLE"), nil, "EXIT_ACTIVE"},
		"nobody can tell where names go":       {finding("unknown", "DNS_NOT_MANAGED"), context.DeadlineExceeded, "DEGRADED DNS_NO_ANSWER"},
		"only that cannot be told":             {finding("unknown", "DNS_NOT_MANAGED"), nil, "DEGRADED DNS_UNAVAILABLE"},
		"control, names go to somebody else":   {finding("fail", "DNS_NOT_MANAGED"), nil, "BLOCKED DNS_UNAVAILABLE"},
		"control, the same and nobody answers": {finding("fail", "DNS_NOT_MANAGED"), context.DeadlineExceeded, "BLOCKED DNS_UNAVAILABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				defer w.busy()()
				time.Sleep(20 * time.Second)
				flow := len(w.os.flows())
				w.mu.Lock()
				w.probeErr = c.err
				w.mu.Unlock()
				w.os.set(func(o *fakeOS) { o.broken["dns"] = c.dns })
				time.Sleep(3 * time.Minute)
				if s := say(a.snap()); s != c.want {
					t.Errorf("it says %s", s)
				}
				if cut := len(w.os.flows()) != flow; cut != strings.HasPrefix(c.want, "BLOCKED") {
					t.Errorf("applications reached %q", w.os.flows()[flow:])
				}
			})
		})
	}
}

// In manual mode a tunnel that carries nothing is closed, and it stays closed
// until it has been checked again. One that works in part stays open, and then
// nobody says that traffic is stopped.
func TestManualModeSaysWhatIsTrue(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"dnsPolicy": "local-filter"})
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.wantOp(a.connect("p1"), "ok", "")
		defer w.busy()()
		time.Sleep(10 * time.Second)
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrFilter })
		a.within(time.Minute, "DEGRADED DNS_UNAVAILABLE")
		if open := w.passed(5 * time.Minute); open < 5*time.Minute {
			t.Errorf("applications passed for %v of 5 minutes", open)
		}
		a.until("DEGRADED DNS_UNAVAILABLE")
		if a.snap().ActiveExitID == nil {
			t.Error("without the exit, a window would say that websites see the address of this home")
		}
		w.dns.set(func(d *fakeDNS) { d.checkErr = nil })
		a.within(2*time.Minute, "EXIT_ACTIVE")

		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		a.until("BLOCKED TUNNEL_LOST")
		time.Sleep(20 * time.Second)
		n := w.os.count("Verify")
		w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
		if w.os.now() != "closed" {
			t.Errorf("before anybody looked, applications reach %q", w.os.now())
		}
		a.within(2*time.Minute, "EXIT_ACTIVE")
		if w.os.count("Verify") == n {
			t.Error("nobody looked")
		}
	})
}

// "Blocked" ends before applications get a way out, on both kinds of systems.
// The way may open for a moment only, so this asks at that very moment.
func TestBlockedEndsBeforeTheGuardOpens(t *testing.T) {
	for name, canHold := range map[string]bool{"holds applications back": true, "cannot do that": false} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				if !canHold {
					w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified"}
				}
				a, _ := w.ready(set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				b := w.app(ann)
				opened := 0
				w.os.set(func(o *fakeOS) {
					o.dead[athens] = true
					o.opens = func() {
						opened++
						if s := say(b.snap()); strings.HasPrefix(s, "BLOCKED") {
							t.Errorf("it says %s at the moment applications get through", s)
						}
					}
				})
				w.os.emit(platform.EventTunnelLost)
				a.within(time.Minute, "BLOCKED TUNNEL_LOST")
				time.Sleep(5 * time.Minute)
				w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
				a.within(10*time.Minute, "EXIT_ACTIVE")
				if opened == 0 {
					t.Error("it never opened, so this proves nothing")
				}
			})
		})
	}
}

// Whoever runs an exit sets it up again, with another key and at the same
// address. What was said about the old one does not count for the new one.
func TestReplacedExitIsAnotherQuestion(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		a.watch(true)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		save := func(replace any) string {
			_, server := key()
			file, _ := json.Marshal(set{"schemaVersion": 1, "role": "exit", "endpoint": athens, "exitPublicKey": server, "devicePublicKey": a.ask("exits.deviceKey", set{})["publicKey"],
				"deviceAddresses": []string{"10.9.0.2/32"}, "allowedIps": []string{"0.0.0.0/0"}, "label": "Athens", "tunnelDns": []string{"10.9.0.1"}, "expectedEgressV4": ofExit})
			d := a.ask("exits.inspect", set{"format": "cavevpn-exit", "content": string(file)})
			in := set{"handle": d["handle"], "label": "Athens", "locationId": nil, "locationKind": "unknown", "costNote": nil}
			if replace != nil {
				in["replaceExitId"] = replace
			}
			return a.ask("exits.save", in)["exitId"].(string)
		}
		x := save(nil)
		a.addProfile("p1", set{"failureMode": "strict"})
		w.says(ofSomebody, nil)
		a.wantOp(a.connect("p1"), "error", "EXIT_MISMATCH")
		w.says("", errSilent)
		time.Sleep(10 * time.Minute)
		a.until("BLOCKED EXIT_MISMATCH")
		a.op(a.ask("connection.disconnect", set{}))
		if y := save(x); y != x {
			t.Fatalf("it became another exit: %s", y)
		}
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("DEGRADED VERIFIER_UNREACHABLE")
	})
}

// A computer that moves between access points interrupts every check before it
// has got its answer about names. The wrong address was heard all the same.
func TestWrongAddressOnARestlessNetwork(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		defer w.busy()()
		w.mu.Lock()
		w.probeErr = context.DeadlineExceeded
		w.mu.Unlock()
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Verify" {
				select {
				case <-ctx.Done():
				case <-time.After(4 * time.Second):
				}
			}
			return nil
		})
		w.says("198.51.100.99", nil)
		for i := range 10 {
			w.os.move(platform.NetworkInfo{ID: "net-" + string(rune('a'+i)), Kind: "wifi"})
			time.Sleep(2 * time.Second)
			if i > 5 && w.os.now() != "closed" {
				t.Fatalf("%d seconds after the wrong address, applications reach %q", 2*i+2, w.os.now())
			}
		}
	})
}

// The service said nothing useful while the connection was made. The answer
// does not wait for the regular question, which comes after five minutes.
func TestAddressIsAskedSoonAfterConnecting(t *testing.T) {
	for name, c := range map[string]struct {
		mode, says, state string
	}{
		"no answer":                  {"strict", "", "DEGRADED VERIFIER_UNREACHABLE"},
		"no answer, manual":          {"manual", "", "DEGRADED VERIFIER_UNREACHABLE"},
		"a wrong address and manual": {"manual", "198.51.100.99", "ERROR EXIT_MISMATCH"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict"})
				a.known(x)
				a.addProfile("p2", set{"failureMode": c.mode})
				a.op(a.ask("connection.disconnect", set{}))
				if w.says(c.says, nil); c.says == "" {
					w.says("", errSilent)
				}
				a.wantOp(a.connect("p2"), "ok", "")
				a.until(c.state)
				time.Sleep(10 * time.Second)
				w.says("198.51.100.7", nil)
				a.within(90*time.Second, "EXIT_ACTIVE")
			})
		})
	}
}

// What was seen belongs to the exit it was seen at. Accepting it for another
// one would make a wrong address right.
func TestAddressOfAnotherExitCannotBeAccepted(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		y := a.addExit("Berlin", berlin)
		w.says("198.51.100.99", nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		if f := a.try("exits.confirmIp", set{"exitId": y}); f.Error == nil {
			t.Error("the address of the first exit was accepted for the second one")
		}
		a.ask("exits.confirmIp", set{"exitId": x}) // control
	})
}

// The two ways out of a wrong address are the right one and a person who accepts
// what was seen. Accepting also works after the agent was started again and with
// the address service switched off or silent, when nobody can be asked.
func TestAcceptingAWrongAddressLater(t *testing.T) {
	off := func(_ *world, a *app) { a.ask("preferences.patch", set{"exitIpVerifierUrl": nil}) }
	quiet := func(w *world, _ *app) { w.says("", errSilent) }
	for name, c := range map[string]struct {
		then  func(w *world, a *app)
		again func(w *world)
		want  string
	}{
		"at once":                      {want: "EXIT_ACTIVE"},
		"service off":                  {off, nil, "EXIT_ACTIVE"},
		"service silent":               {quiet, nil, "DEGRADED VERIFIER_UNREACHABLE"},
		"service off, a new agent":     {off, (*world).restart, "EXIT_ACTIVE"},
		"service silent, a new agent":  {quiet, (*world).restart, "DEGRADED VERIFIER_UNREACHABLE"},
		"service off, a new start":     {off, (*world).reboot, "EXIT_ACTIVE"},
		"service silent, after a kill": {quiet, (*world).crash, "DEGRADED VERIFIER_UNREACHABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict"})
				a.known(x)
				w.says(ofSomebody, nil)
				a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
				if c.then != nil {
					c.then(w, a)
				}
				if c.again != nil {
					c.again(w)
					a = w.app(ann)
				}
				time.Sleep(10 * time.Minute)
				a.until("BLOCKED EXIT_MISMATCH")
				// Whoever is to accept it can see it first.
				r := a.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": true})
				if r["exitIpV4"] != any(ofSomebody) {
					t.Errorf("it shows %v", r["exitIpV4"])
				}
				if r := a.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": false}); r["exitIpV4"] != nil {
					t.Errorf("it shows %v without being asked for it", r["exitIpV4"])
				}
				a.ask("exits.confirmIp", set{"exitId": x})
				a.within(10*time.Minute, c.want)
				if w.os.now() == "closed" {
					t.Error("it is active and closed")
				}
			})
		})
	}
}

// IPv6 was wrong once, and then the exit has none any more. The right answer to
// that question never comes, so a person has to be able to end it. The address is
// still declared, and an answer for IPv4 does not confirm it.
func TestWrongAddressOfAFamilyThatIsGone(t *testing.T) {
	for name, again := range map[string]bool{"the same agent": false, "a new agent": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(w *world) {
				w.address[false] = addr(ofExit6)
				w.start()
				a := w.app(ann)
				a.watch(true)
				x := a.addExitWith("Athens", twoFamilies(wg(athens, "")))
				a.addProfile("p1", set{"failureMode": "strict"})
				a.known(x)
				w.mu.Lock()
				w.address = map[bool]netip.Addr{true: addr(ofExit), false: addr(ofSomebody6)}
				w.mu.Unlock()
				a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
				w.mu.Lock()
				w.address = map[bool]netip.Addr{true: addr(ofExit)}
				w.mu.Unlock()
				time.Sleep(24 * time.Hour)
				if again {
					w.restart()
					a = w.app(ann)
					time.Sleep(time.Hour)
				}
				a.until("BLOCKED EXIT_MISMATCH")
				a.ask("exits.confirmIp", set{"exitId": x})
				a.within(10*time.Minute, "DEGRADED VERIFIER_UNREACHABLE")
				if w.os.now() == "closed" {
					t.Error("applications still wait")
				}
			})
		})
	}
}

// A person accepts another address, and then the first one again. The first one
// had a wrong answer once, from the time before. Accepting it is the right
// answer to the same question, so that is over, also when nobody can be asked.
func TestAcceptingTwoAddressesInTurn(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		for _, now := range []string{ofSomebody, ofExit} {
			w.says(now, nil)
			a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
			w.says("", errSilent)
			a.ask("exits.confirmIp", set{"exitId": x})
			a.within(2*time.Minute, "DEGRADED VERIFIER_UNREACHABLE")
		}
		w.restart()
		a = w.app(ann)
		a.within(2*time.Minute, "DEGRADED VERIFIER_UNREACHABLE")
	})
}
