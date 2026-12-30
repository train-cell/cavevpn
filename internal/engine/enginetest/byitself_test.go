package enginetest

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
)

var noWay = &agentapi.Error{Code: "NETWORK_UNAVAILABLE", Params: map[string]any{"reason": "NO_ROUTE_TO_EXIT"}}

// refuse lets steps of the system fail until it is called again.
func (w *world) refuse(err error, steps ...string) {
	w.os.hook(func(_ context.Context, step string) error {
		for _, s := range steps {
			if s == step {
				return err
			}
		}
		return nil
	})
}

func alone(login, wifi bool) set {
	return set{"onLogin": login, "onUntrustedWifi": wifi, "trustedNetworkIds": []string{"net-home"}, "onlyOnAcPower": false}
}

// A strict profile connects when somebody signs in, or on an unknown Wi-Fi.
// Nobody asked for it just now, so nobody would notice that it did not work.
// Whatever goes wrong, applications have no way out until it works or until the
// person decides, and what is said is true.
func TestStrictProfileThatConnectsByItself(t *testing.T) {
	lock := func(w *world) { w.secrets.mu.Lock(); w.secrets.state = "locked"; w.secrets.mu.Unlock() }
	for name, c := range map[string]struct {
		change set
		wrong  bool // the exit was seen at a wrong address before
		then   func(w *world, a *app)
		want   string
	}{
		"all is well":                         {want: "EXIT_ACTIVE"},
		"the address is still wrong":          {wrong: true, want: "BLOCKED EXIT_MISMATCH"},
		"the address was wrong, now silence":  {wrong: true, then: func(w *world, _ *app) { w.says("", errSilent) }, want: "BLOCKED EXIT_MISMATCH"},
		"the exit does not answer":            {then: func(w *world, _ *app) { w.os.set(func(o *fakeOS) { o.dead[athens] = true }) }, want: "BLOCKED NO_HANDSHAKE or BLOCKED TUNNEL_LOST"},
		"there is no way to the exit":         {then: func(w *world, _ *app) { w.refuse(noWay, "Prepare") }, want: "BLOCKED NETWORK_UNAVAILABLE"},
		"the system refuses":                  {then: func(w *world, _ *app) { w.refuse(errors.New("some text"), "Prepare") }, want: "BLOCKED INTERNAL"},
		"the keys are locked":                 {then: func(w *world, _ *app) { lock(w) }, want: "BLOCKED SECRET_STORE_LOCKED"},
		"nobody can be asked for the address": {change: set{"blockWithoutExitIp": true}, then: func(_ *world, a *app) { a.ask("preferences.patch", set{"exitIpVerifierUrl": nil}) }, want: "BLOCKED PROFILE_UNSUPPORTED"},
		"the guard cannot be set":             {then: func(w *world, _ *app) { w.refuse(errors.New("some text"), "Guard", "Hold") }, want: "ERROR"},
	} {
		for how, login := range map[string]bool{"signing in": true, "unknown Wi-Fi": false} {
			for system, canHold := range map[string]bool{"": true, ", no hold": false} {
				if !canHold && c.change != nil {
					continue // such a profile cannot be saved there
				}
				t.Run(name+", "+how+system, func(t *testing.T) {
					t.Parallel()
					in(t, func(w *world) {
						if !canHold {
							w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified"}
						}
						p := set{"failureMode": "strict", "autoConnect": alone(login, !login)}
						for k, v := range c.change {
							p[k] = v
						}
						a, x := w.ready(set{"failureMode": "strict"})
						a.known(x)
						if c.wrong {
							w.says("198.51.100.99", nil)
							a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
						}
						a.op(a.ask("connection.disconnect", set{}))
						a.addProfile("p2", p)
						if c.then != nil {
							c.then(w, a)
						}
						start := func() {
							if login {
								w.reboot()
								a = w.app(ann)
								a.watch(true)
							} else {
								w.os.move(platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi", CaptivePortal: new(bool)}) // no sign-in page
							}
							synctest.Wait()
							time.Sleep(time.Second)
						}
						start()
						if name != "the guard cannot be set" {
							for range 6000 {
								if f := w.os.now(); f == "open" {
									t.Fatalf("applications reach the open network, and it says %s", say(a.snap()))
								}
								time.Sleep(100 * time.Millisecond)
							}
						}
						time.Sleep(time.Minute)
						// "or" stands for one more attempt that is on its way. While it lasts, a
						// system that cannot hold lets applications into the tunnel, and only
						// there. For those milliseconds it says so.
						fits := func(s string) bool {
							return slices.ContainsFunc(strings.Split(c.want, " or "), func(w string) bool { return s == w || w == "ERROR" && strings.HasPrefix(s, "ERROR ") })
						}
						s := say(a.snap())
						for began := time.Now(); !fits(s) && time.Since(began) < time.Second; s = say(a.snap()) {
							time.Sleep(10 * time.Millisecond)
						}
						if !fits(s) {
							t.Errorf("it says %s", s)
						}
						if c.want == "EXIT_ACTIVE" {
							return
						}
						// The person decides, and that also holds at the next start.
						a.op(a.ask("connection.disconnect", set{}))
						a.until("OFF")
						if time.Sleep(10 * time.Minute); w.os.now() != "open" || a.snap().State != "OFF" {
							t.Errorf("after disconnecting it says %s, and applications reach %q", say(a.snap()), w.os.now())
						}
						if !login {
							return // for a new agent this is still an unknown network, and the rule speaks again
						}
						w.restart()
						a = w.app(ann)
						if time.Sleep(time.Minute); w.os.now() != "open" || a.snap().State != "OFF" {
							t.Errorf("a new agent says %s, and applications reach %q", say(a.snap()), w.os.now())
						}
					})
				})
			}
		}
	}
}

// Somebody opens a laptop and signs in, and the network comes later. It
// connects then, and nothing has got out before.
func TestSignInBeforeTheNetwork(t *testing.T) {
	for _, late := range []time.Duration{2 * time.Second, 15 * time.Second, 2 * time.Minute, 2 * time.Hour} {
		t.Run(late.String(), func(t *testing.T) {
			t.Parallel()
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict", "autoConnect": alone(true, false)})
				home := w.os.net
				w.os.set(func(o *fakeOS) { o.net = platform.NetworkInfo{} })
				w.refuse(noWay, "Prepare")
				w.reboot()
				a = w.app(ann)
				a.watch(true)
				synctest.Wait()
				time.Sleep(late)
				w.refuse(nil)
				w.os.move(home)
				a.within(10*time.Second, "EXIT_ACTIVE")
				for _, f := range w.os.flows()[1:] {
					if f == "open" {
						t.Errorf("applications reached %q", w.os.flows())
					}
				}
			})
		})
	}
}

// Something is missing, and the rule cannot even begin. It begins as soon as
// that is there, and a start in between changes nothing.
func TestRuleThatCannotBegin(t *testing.T) {
	for name, then := range map[string]string{"after a while": "", "after another start": "start", "with another network": "network"} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict"})
				a.known(x)
				a.op(a.ask("connection.disconnect", set{}))
				a.addProfile("p2", set{"failureMode": "strict", "blockWithoutExitIp": true, "autoConnect": alone(true, false)})
				a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
				w.reboot()
				a = w.app(ann)
				a.watch(true)
				a.until("BLOCKED PROFILE_UNSUPPORTED")
				if then == "start" {
					w.reboot()
					a = w.app(ann)
					a.until("BLOCKED PROFILE_UNSUPPORTED")
				}
				n := len(a.events("operation.progress"))
				time.Sleep(30 * time.Minute)
				if more := len(a.events("operation.progress")) - n; more > 0 {
					t.Errorf("%d operations while nothing changed", more)
				}
				if w.os.now() != "closed" {
					t.Errorf("applications reach %q", w.os.now())
				}
				a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
				if then == "network" {
					w.os.move(platform.NetworkInfo{ID: "net-train", Kind: "wifi"})
					a.within(2*time.Second, "EXIT_ACTIVE")
				}
				a.within(3*time.Minute, "EXIT_ACTIVE")
			})
		})
	}
}

// Filters without a VPN stop no traffic. Whoever has them on and asked for
// protection on unknown Wi-Fi gets it there.
func TestRuleGoesAboveFiltersAlone(t *testing.T) {
	cafe := platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"}
	for _, mode := range []string{"strict", "manual"} {
		for _, way := range []bool{true, false} {
			t.Run(mode+", a way to the exit: "+strconv.FormatBool(way), func(t *testing.T) {
				in(t, func(w *world) {
					a := w.filtering()
					a.addProfile("rule", set{"failureMode": mode, "autoConnect": alone(false, true)})
					time.Sleep(time.Minute)
					if !way {
						w.refuse(noWay, "Prepare")
					}
					from := len(w.os.flows())
					w.os.move(cafe)
					time.Sleep(3 * time.Minute)
					s := say(a.snap())
					switch {
					case way && s != "EXIT_ACTIVE":
						t.Errorf("it says %s", s)
					case !way && mode == "strict" && (a.snap().State != "BLOCKED" || w.os.now() != "closed"):
						t.Errorf("it says %s, and applications reach %q", s, w.os.now())
					case !way && mode == "manual" && s != "LOCAL_FILTERS":
						t.Errorf("it says %s", s) // as when a person asks and it does not work
					}
					if f := w.os.flows()[from:]; mode == "strict" && slices.Contains(f, "open") {
						t.Errorf("applications reached %q", f)
					}
					if w.refuse(nil); !way && mode == "strict" {
						a.within(3*time.Minute, "EXIT_ACTIVE")
					}
				})
			})
		}
	}
	for name, missing := range map[string]func(w *world, on bool){
		"the keys are locked": func(w *world, on bool) {
			w.secrets.mu.Lock()
			defer w.secrets.mu.Unlock()
			w.secrets.state = map[bool]string{true: "locked", false: "ready"}[on]
		},
		"the system lacks something": func(w *world, on bool) {
			w.os.set(func(o *fakeOS) {
				o.caps["wireguard"] = contracts.CapabilitiesItemsItem{Name: "wireguard", Supported: !on, Requirements: []string{"kernel-wireguard"}}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a := w.filtering()
				a.addProfile("rule", set{"failureMode": "strict", "autoConnect": alone(false, true)})
				time.Sleep(10 * time.Minute)
				missing(w, true)
				w.os.move(cafe)
				time.Sleep(3 * time.Minute)
				// The filters are over. Nothing that happens to their names opens anything.
				for _, silent := range []error{nil, resolver.ErrUnreachable, nil} {
					w.dns.set(func(d *fakeDNS) { d.checkErr = silent })
					time.Sleep(10 * time.Minute)
					if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" {
						t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
					}
				}
				missing(w, false)
				w.os.move(cafe)
				a.within(3*time.Minute, "EXIT_ACTIVE")
			})
		})
	}
	t.Run("a rule for filters alone", func(t *testing.T) {
		in(t, func(w *world) {
			a := w.filtering()
			a.addProfile("rule", set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter", "autoConnect": alone(false, true)})
			n := len(a.events("operation.progress"))
			w.os.move(cafe)
			time.Sleep(time.Minute)
			if s := say(a.snap()); s != "LOCAL_FILTERS" || len(a.events("operation.progress")) > n {
				t.Errorf("it says %s, and %d operations began", s, len(a.events("operation.progress"))-n)
			}
		})
	})
}

// On the new network names are not answered for a while. The filters are lost by
// that and made again, and this keeps nobody from being protected.
func TestRuleWhileNamesAreSilent(t *testing.T) {
	for _, mode := range []string{"strict", "manual"} {
		for _, mute := range []time.Duration{2 * time.Second, 15 * time.Second, time.Hour} {
			for name, wrong := range map[string]func(w *world, on bool){
				"the exit answers": nil,
				"the exit is dead": func(w *world, on bool) { w.os.set(func(o *fakeOS) { o.dead[athens] = on }) },
				"keys are locked": func(w *world, on bool) {
					w.secrets.mu.Lock()
					defer w.secrets.mu.Unlock()
					w.secrets.state = map[bool]string{true: "locked", false: "ready"}[on]
				},
			} {
				t.Run(fmt.Sprintf("%s, silent for %v, %s", mode, mute, name), func(t *testing.T) {
					in(t, func(w *world) {
						a := w.filtering()
						a.addProfile("rule", set{"failureMode": mode, "autoConnect": alone(false, true)})
						time.Sleep(time.Minute)
						if wrong != nil {
							wrong(w, true)
						}
						w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrUnreachable })
						time.AfterFunc(mute, func() { w.dns.set(func(d *fakeDNS) { d.checkErr = nil }) })
						w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
						time.Sleep(10 * time.Second)
						if s := a.snap(); mode == "strict" && w.os.now() == "open" {
							t.Errorf("after ten seconds it says %s, and applications reach %q", say(s), w.os.now())
						}
						time.Sleep(10*time.Minute + mute)
						s := a.snap()
						switch {
						case wrong == nil && s.State != "EXIT_ACTIVE", wrong != nil && mode == "strict" && s.State != "BLOCKED":
							t.Errorf("it says %s", say(s))
						case wrong != nil && mode == "manual" && (s.State != "LOCAL_FILTERS" || !w.dns.blocks("doubleclick.net")):
							t.Errorf("the filters did not come back, it says %s", say(s))
						case mode == "manual":
							w.os.mu.Lock()
							if wrong != nil && len(w.os.plans["Verify"].DNS.Servers) == 0 {
								t.Error("the filters are on, and nobody checks them")
							}
							w.os.mu.Unlock()
						}
						if wrong != nil && mode == "strict" {
							wrong(w, false)
							a.within(3*time.Minute, "EXIT_ACTIVE")
						}
					})
				})
			}
		}
	}
}

// Who asks for filters alone has decided against the VPN on this network, as
// with "disconnect". Nothing that happens on it speaks for another wish.
func TestFiltersByHandStay(t *testing.T) {
	cafe := platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"}
	for how, choose := range map[string]func(a *app){
		"disconnect, then filters": func(a *app) {
			a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
			time.Sleep(time.Second)
			a.wantOp(a.connect("f"), "ok", "")
		},
		"disconnect and keep them": func(a *app) {
			a.wantOp(a.op(a.ask("connection.disconnect", set{"keepFilters": true})), "ok", "")
		},
		"filters in place of the VPN": func(a *app) { a.wantOp(a.connect("f"), "ok", "") },
	} {
		t.Run(how, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict", "autoConnect": alone(false, true)})
				a.addProfile("f", set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
				a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
				w.os.move(cafe)
				a.until("EXIT_ACTIVE")
				choose(a)
				a.until("LOCAL_FILTERS")
				for name, next := range map[string]func(){
					"power": func() { w.os.emit(platform.EventPowerChanged) },
					"sleep": func() {
						w.os.emit(platform.EventSuspend)
						w.sleep(time.Hour)
						w.os.emit(platform.EventResume)
					},
					"the same network again": func() { w.os.emit(platform.EventNetworkChanged) },
				} {
					next()
					time.Sleep(time.Minute)
					if s := say(a.snap()); s != "LOCAL_FILTERS" {
						t.Errorf("%s: it says %s", name, s)
					}
				}
				w.os.move(platform.NetworkInfo{ID: "net-hotel", Kind: "wifi"})
				a.within(time.Minute, "EXIT_ACTIVE")
			})
		})
	}
}

// The filters are paused, and the network is one that a rule is about. A person
// asked for that pause, so it is not ended.
func TestRuleWaitsForThePauseOfFilters(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		a.addProfile("rule", set{"failureMode": "strict", "autoConnect": alone(false, true)})
		a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		time.Sleep(time.Minute)
		if s := say(a.snap()); s != "PAUSED" {
			t.Errorf("it says %s", s)
		}
	})
}

// A rule that is not strict waits for the sign-in page of the network. The
// filters stay as they are until then.
func TestFiltersStayWhenTheRuleCannotBegin(t *testing.T) {
	in(t, func(w *world) {
		yes, no := true, false
		a := w.filtering()
		a.addProfile("rule", set{"autoConnect": alone(false, true)})
		time.Sleep(time.Second)
		w.os.move(platform.NetworkInfo{ID: "net-hotel", Kind: "wifi", CaptivePortal: &yes})
		time.Sleep(time.Minute)
		if s := say(a.snap()); s != "LOCAL_FILTERS" || !w.dns.blocks("doubleclick.net") {
			t.Errorf("it says %s", s)
		}
		w.os.move(platform.NetworkInfo{ID: "net-hotel", Kind: "wifi", CaptivePortal: &no})
		a.within(time.Minute, "EXIT_ACTIVE")
	})
}

// Two profiles protect on unknown Wi-Fi. The one that stays closed when it does
// not work goes first, whichever is older.
func TestStrictRuleGoesFirst(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "manual", "autoConnect": alone(false, true)})
		time.Sleep(time.Second)
		a.addProfile("p2", set{"failureMode": "strict", "autoConnect": alone(false, true)})
		w.refuse(noWay, "Prepare")
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		time.Sleep(3 * time.Minute)
		if s := a.snap(); s.State != "BLOCKED" || val(s.RequestedProfileID) != "p2" || w.os.now() != "closed" {
			t.Errorf("it says %s with %q, and applications reach %q", say(s), val(s.RequestedProfileID), w.os.now())
		}
	})
}

// A person who presses "connect" sees what happens. When nothing was changed
// yet, the network stays as it was. The same goes for a profile that is not
// strict, whoever starts it.
func TestFailureThatSomebodySees(t *testing.T) {
	for name, c := range map[string]struct {
		mode    string
		pressed bool
	}{"strict, pressed": {"strict", true}, "manual, by itself": {"manual", false}} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": c.mode, "autoConnect": alone(false, !c.pressed)})
				w.refuse(noWay, "Prepare")
				if c.pressed {
					a.op(a.ask("connection.connect", set{"profileId": "p1"}))
				} else {
					w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
				}
				time.Sleep(3 * time.Minute)
				if s := a.snap(); s.State != "OFF" || w.os.now() != "open" {
					t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
				}
			})
		})
	}
}

// Ten small programs look at the guard of a Mac, and a slow one needs more than
// a moment for that.
func TestSlowLookAtTheGuard(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtered()
		defer w.busy()()
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Verify" {
				select {
				case <-ctx.Done():
				case <-time.After(1500 * time.Millisecond):
				}
			}
			return nil
		})
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		blocked := 0
		for range 700 {
			switch s := a.snap(); s.State {
			case "BLOCKED":
				blocked++
			case "EXIT_ACTIVE", "CHECKING":
				if blocked == 0 {
					break // the first check and the second look
				}
				fallthrough
			default:
				t.Fatalf("it says %s, and the block is %s", say(s), s.Checks.Block)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if blocked < 600 {
			t.Errorf("blocked for %d looks of 700", blocked)
		}
	})
}

// What was in the way is gone, and nothing else happens: no other network and
// nobody who presses anything. It connects all the same.
func TestItGoesOnByItself(t *testing.T) {
	lock := func(w *world, state string) {
		w.secrets.mu.Lock()
		w.secrets.state = state
		w.secrets.mu.Unlock()
	}
	for name, c := range map[string]struct{ spoil, mend func(w *world) }{
		"no way to the exit":       {func(w *world) { w.refuse(noWay, "Prepare") }, func(w *world) { w.refuse(nil) }},
		"the system refuses":       {func(w *world) { w.refuse(errors.New("some text"), "Prepare") }, func(w *world) { w.refuse(nil) }},
		"the guard is refused":     {func(w *world) { w.refuse(errors.New("some text"), "Guard", "Hold") }, func(w *world) { w.refuse(nil) }},
		"the keys are locked":      {func(w *world) { lock(w, "locked") }, func(w *world) { lock(w, "ready") }},
		"the exit does not answer": {func(w *world) { w.os.set(func(o *fakeOS) { o.dead[athens] = true }) }, func(w *world) { w.os.set(func(o *fakeOS) { clear(o.dead) }) }},
	} {
		for how, connected := range map[string]bool{"signing in": false, "it was connected before": true} {
			t.Run(name+", "+how, func(t *testing.T) {
				t.Parallel()
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": "strict", "autoConnect": alone(!connected, false)})
					if connected {
						a.wantOp(a.connect("p1"), "ok", "")
					}
					c.spoil(w)
					w.reboot()
					a = w.app(ann)
					a.watch(true)
					time.Sleep(20 * time.Minute)
					if s := a.snap(); s.State == "EXIT_ACTIVE" || s.State == "OFF" {
						t.Errorf("it says %s", say(s))
					}
					c.mend(w)
					a.within(3*time.Minute, "EXIT_ACTIVE")
				})
			})
		}
	}
}

// An exit that is given by name cannot be looked up while everything is closed.
// The address that worked last is used. Without one it stays closed, and the
// person gets out by disconnecting and connecting again.
func TestExitByNameThatConnectsByItself(t *testing.T) {
	for name, before := range map[string]bool{"connected before": true, "never connected": false} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.lookup["exit.example"] = []netip.Addr{addr("203.0.113.1")}
				w.start()
				a := w.app(ann)
				a.watch(true)
				a.addExitWith("Athens", wg("exit.example:51820", ""))
				a.addProfile("p1", set{"failureMode": "strict", "autoConnect": alone(true, false)})
				if before {
					a.wantOp(a.connect("p1"), "ok", "")
					a.op(a.ask("connection.disconnect", set{}))
				}
				w.reboot()
				a = w.app(ann)
				a.watch(true)
				if before {
					a.within(time.Minute, "EXIT_ACTIVE")
					return
				}
				time.Sleep(10 * time.Minute)
				if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" {
					t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
				}
				a.op(a.ask("connection.disconnect", set{}))
				a.wantOp(a.connect("p1"), "ok", "")
				a.until("EXIT_ACTIVE")
			})
		})
	}
}
