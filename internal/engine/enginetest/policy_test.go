package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/storage"
)

func rule(destination, service string, minutes any) set {
	return set{"source": "this-device", "destination": destination, "service": service, "action": "allow", "minutes": minutes, "reason": "test"}
}

func (a *app) apply(preview map[string]any) map[string]any {
	a.w.t.Helper()
	return a.ask("policy.apply", set{"changeId": preview["changeId"], "draftHash": preview["draftHash"]})
}

// around is what the routes lead around the tunnel.
func (w *world) around() []string {
	w.os.mu.Lock()
	defer w.os.mu.Unlock()
	return slices.Compact(slices.Clone(w.os.c.Around))
}

// lan is what the guard lets through around the tunnel.
func (w *world) lan() (out []string) {
	w.os.mu.Lock()
	defer w.os.mu.Unlock()
	if g := w.os.c.Guard; g != nil {
		for _, l := range g.LAN {
			out = append(out, l.Prefix.String())
		}
	}
	return slices.Compact(out)
}

func TestRuleForTheLocalNetwork(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.20", "printer", 60)})
		if pv["needsConfirmation"] != true || len(w.lan()) != 0 {
			t.Errorf("a preview is not a change: %v", pv)
		}
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		if got, routed := w.lan(), w.around(); !slices.Equal(got, []string{"192.168.1.20/32"}) || !slices.Equal(got, routed) {
			t.Errorf("let through: %v, routed: %v", got, routed)
		}
		if s := a.snap(); s.PendingConfirmation == nil || s.PendingConfirmation.RemainingSeconds < 55 {
			t.Errorf("nobody is asked: %+v", s.PendingConfirmation)
		}
		// The window is closed. The minute goes on all the same.
		a.c.Close()
		time.Sleep(61 * time.Second)
		a = w.app(ann)
		if got := w.lan(); len(got) != 0 || len(w.around()) != 0 || a.snap().PendingConfirmation != nil {
			t.Errorf("not taken back: %v, routed: %v", got, w.around())
		}
		a.until("EXIT_ACTIVE")

		pv = a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.20", "printer", 5)})
		a.op(a.apply(pv))
		a.ask("policy.confirm", set{"changeId": pv["changeId"]})
		time.Sleep(3 * time.Minute)
		if got := w.lan(); len(got) != 1 {
			t.Errorf("a confirmed rule is gone: %v", got)
		}
		rules := a.ask("service.status", set{})["rules"].([]any)
		if last := rules[len(rules)-1].(map[string]any); len(rules) != 4 || last["builtin"] != false || last["expiresAt"] == nil {
			t.Errorf("rules %v", rules)
		}
		time.Sleep(3 * time.Minute)
		if got := w.lan(); len(got) != 0 {
			t.Errorf("the rule did not end: %v", got)
		}
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
	})
}

func TestRulesThatAreRefused(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		for _, dst := range []string{"8.8.8.8", "0.0.0.0/0", "192.168.0.0/15", "example.org", "::/0", "100.64.0.1"} {
			a.refused("policy.preview", set{"kind": "firewall-rule", "rule": rule(dst, "ssh", 5)}, "INVALID_REQUEST")
		}
		r := rule("192.168.1.1", "ssh", 5)
		r["action"] = "block"
		a.refused("policy.preview", set{"kind": "firewall-rule", "rule": r}, "PROFILE_UNSUPPORTED")
	})
}

// Another request comes before anybody has begun with a change of the profile in
// use. Then nobody has tried it, and nothing is left that waits for an answer.
func TestChangeThatNeverBegan(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		before := a.profile("p1")
		begun, hold := make(chan struct{}, 9), make(chan struct{})
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Verify" {
				begun <- struct{}{}
				<-hold
			}
			return nil
		})
		<-begun // a check that does not end when it is asked to
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"failureMode": "strict", "revision": before["revision"]})})
		applied := a.apply(pv)
		if a.profile("p1")["failureMode"] != "strict" {
			t.Fatal("nothing was stored, so this test shows nothing")
		}
		o := a.ask("connection.disconnect", set{})
		w.os.hook(nil)
		close(hold)
		a.wantOp(a.op(o), "ok", "")
		a.wantOp(a.op(applied), "cancelled", "")
		time.Sleep(time.Second)
		if n := w.os.count("Activate"); n > 1 {
			t.Fatal("the change had begun, so this test shows nothing")
		}
		if got := a.profile("p1")["failureMode"]; got != before["failureMode"] {
			t.Errorf("the profile is %v", got)
		}
		if s := a.snap(); s.PendingConfirmation != nil || s.State != "OFF" {
			t.Errorf("it is %s and waits for %v", s.State, s.PendingConfirmation)
		}
		// The next change does not find one before it that has no end.
		a.wantOp(a.op(a.apply(a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.20", "printer", 5)}))), "ok", "")
	})
}

// The same rules lead to the same guard, whatever order they were made in.
func TestSameRulesSameGuard(t *testing.T) {
	rules := []set{rule("192.168.1.0/24", "ssh", nil), rule("192.168.1.0/28", "ssh", nil), rule("192.168.1.0/24", "printer", nil), rule("192.168.1.20", "ssh", nil), rule("172.16.0.0/12", "ssh", nil)}
	guard := func(w *world) string {
		w.os.mu.Lock()
		defer w.os.mu.Unlock()
		b, _ := json.Marshal(w.os.c.Guard.LAN)
		return string(b)
	}
	first := ""
	for turn := range 10 {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			for i := range rules {
				n := (i + turn) % len(rules)
				if turn%2 == 1 {
					n = len(rules) - 1 - n
				}
				pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rules[n]})
				a.wantOp(a.op(a.apply(pv)), "ok", "")
				if a.snap().PendingConfirmation != nil {
					a.ask("policy.confirm", set{"changeId": pv["changeId"]})
				}
			}
			a.wantOp(a.connect("p1"), "ok", "")
			if first == "" {
				first = guard(w)
			}
			if got := guard(w); got != first {
				t.Errorf("another guard for the same rules:\n%s\n%s", first, got)
			}
			for _, r := range rules {
				if want := strings.TrimSuffix(r["destination"].(string), "/32"); !strings.Contains(first, want) {
					t.Errorf("%s is missing in %s", want, first)
				}
			}
			// The profile that combines everything knows no exceptions at all.
			a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
			a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
			w.says("198.51.100.7", nil)
			a.known(a.ask("exits.list", set{})["items"].([]any)[0].(map[string]any)["exitId"].(string))
			a.everyList()
			a.addProfile("all", set{"preset": "combined", "failureMode": "strict", "dnsPolicy": "local-filter"})
			a.wantOp(a.connect("all"), "ok", "")
			if got := w.lan(); len(got) != 0 {
				t.Errorf("the combined profile lets through %v", got)
			}
		})
	}
}

// What a person writes is a name or it is refused. It never becomes a part of
// what the system is told to do.
func TestTextOfAPersonIsNeverARule(t *testing.T) {
	in(t, func(w *world) {
		const evil = `$(reboot)"; accept; #`
		w.start()
		a := w.app(ann)
		a.addExit("x "+evil, athens)
		a.addProfile("p1", set{"displayName": "p " + evil, "dnsPolicy": "local-filter"})
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		r := rule("192.168.1.20", "ssh", nil)
		r["reason"] = "r " + evil
		a.op(a.apply(a.ask("policy.preview", set{"kind": "firewall-rule", "rule": r})))
		a.wantOp(a.connect("p1"), "ok", "")
		w.os.mu.Lock()
		b, err := json.Marshal([]any{w.os.plans, w.os.c})
		w.os.mu.Unlock()
		if err != nil || strings.Contains(string(b), "reboot") || !strings.Contains(string(b), "192.168.1.20/32") {
			t.Errorf("%v in %s", err, b)
		}
		for field, v := range map[string]string{"destination": "192.168.1.20 " + evil, "service": "ssh " + evil, "source": evil, "action": evil} {
			r := rule("192.168.1.20", "ssh", nil)
			r[field] = v
			a.refused("policy.preview", set{"kind": "firewall-rule", "rule": r}, "INVALID_REQUEST")
		}
		for _, name := range []string{evil, "a.example" + evil, "a.example\"\ninclude: /etc/passwd", "a.example\x00"} {
			a.refused("personalRules.add", set{"domain": name, "includeSubdomains": true}, "INVALID_REQUEST")
			a.refused("exceptions.add", set{"domain": name, "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 5}, "INVALID_REQUEST")
		}
	})
}

func TestPreviewsAreExact(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		p := profile("p1", set{"revision": 1, "failureMode": "strict"})
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": p})
		a.refused("policy.apply", set{"changeId": pv["changeId"], "draftHash": "00000000000000000000000000000000"}, "CONFLICT", "PREVIEW_DIFFERS")
		a.ask("favorites.set", set{"exitId": x, "favorite": true})
		a.refused("policy.apply", set{"changeId": pv["changeId"], "draftHash": pv["draftHash"]}, "STALE_REVISION")
		pv = a.ask("policy.preview", set{"kind": "profile", "profile": p})
		time.Sleep(11 * time.Minute)
		a.refused("policy.apply", set{"changeId": pv["changeId"], "draftHash": pv["draftHash"]}, "NOT_FOUND", "PREVIEW_EXPIRED")
		b := w.app(bob)
		pv = a.ask("policy.preview", set{"kind": "profile", "profile": p})
		b.refused("policy.apply", set{"changeId": pv["changeId"], "draftHash": pv["draftHash"]}, "NOT_FOUND")
	})
}

// The trusted networks can change while their number stays the same. The person has
// to see that, and has to be able to apply it.
func TestAPreviewKnowsTheNetworksAndNotOnlyTheirNumber(t *testing.T) {
	auto := func(trusted ...string) set {
		return set{"onLogin": false, "onUntrustedWifi": true, "trustedNetworkIds": append([]string{}, trusted...), "onlyOnAcPower": false}
	}
	in(t, func(w *world) {
		a, _ := w.ready(set{"autoConnect": auto("net-home", "net-work")})
		look := func(trusted ...string) map[string]any {
			return a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "autoConnect": auto(trusted...)})})
		}
		line := func(before, after, risk string) []any {
			return []any{map[string]any{"path": "autoConnect.trustedNetworkIds", "before": before, "after": after, "risk": risk}}
		}
		for name, c := range map[string]struct {
			trusted []string
			want    []any
		}{
			"the same ones in another order": {[]string{"net-work", "net-home"}, []any{}},
			"one fewer":                      {[]string{"net-home"}, line("2", "1", "none")},
			"one in place of another":        {[]string{"net-home", "net-cafe"}, line("2", "2", "reduces-protection")},
			"fewer, and a new one":           {[]string{"net-cafe"}, line("2", "1", "reduces-protection")},
		} {
			if got := look(c.trusted...)["lines"]; !reflect.DeepEqual(got, any(c.want)) {
				t.Errorf("%s: %v instead of %v", name, got, c.want)
			}
		}
		pv := look("net-home", "net-cafe")
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		for _, p := range a.ask("profiles.list", set{})["items"].([]any) {
			p := p.(map[string]any)
			if got := p["autoConnect"].(map[string]any)["trustedNetworkIds"]; p["profileId"] == "p1" && !reflect.DeepEqual(got, []any{"net-home", "net-cafe"}) {
				t.Errorf("stored %v", got)
			}
		}
	})
}

func (a *app) mode(id string) string {
	a.w.t.Helper()
	for _, p := range a.ask("profiles.list", set{})["items"].([]any) {
		if m := p.(map[string]any); m["profileId"] == id {
			return m["failureMode"].(string)
		}
	}
	return ""
}

func TestChangeOfAProfileInUse(t *testing.T) {
	for _, end := range []string{"confirmed", "nobody answers", "taken back", "agent ends", "does not work"} {
		t.Run(end, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(nil)
				a.connect("p1")
				pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})})
				if end == "does not work" {
					w.os.hook(func(_ context.Context, step string) error {
						if step == "Hold" {
							return errors.New("no")
						}
						return nil
					})
				}
				o := a.op(a.apply(pv))
				strict := "manual"
				switch end {
				case "confirmed":
					a.wantOp(o, "ok", "")
					a.ask("policy.confirm", set{"changeId": pv["changeId"]})
					time.Sleep(2 * time.Minute)
					strict = "strict"
				case "nobody answers":
					time.Sleep(65 * time.Second)
				case "taken back":
					a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": pv["changeId"]})), "ok", "")
				case "agent ends":
					w.crash()
					a = w.app(ann)
				case "does not work":
					a.wantOp(o, "error", "INTERNAL")
				}
				a.until("EXIT_ACTIVE")
				time.Sleep(time.Second)
				if got := a.mode("p1"); got != strict {
					t.Errorf("the profile is %s", got)
				}
				w.os.mu.Lock()
				now := w.os.c.Guard.Strict
				w.os.mu.Unlock()
				if now != (strict == "strict") {
					t.Errorf("strict guard: %v", now)
				}
				if slices.Contains(w.os.flows()[1:], "open") {
					t.Errorf("a gap: %q", w.os.flows())
				}
				if a.snap().PendingConfirmation != nil {
					t.Error("it still asks")
				}
			})
		})
	}
}

// What is chosen during a pause has to be what the pause ends with.
func TestStrictChosenDuringAPause(t *testing.T) {
	strict := func(a *app) map[string]any {
		return a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})})
	}
	for name, end := range map[string]func(w *world, a *app) *app{
		"the person ends the pause":   func(_ *world, a *app) *app { a.op(a.ask("connection.resume", set{})); return a },
		"its time is over":            func(_ *world, a *app) *app { time.Sleep(6 * time.Minute); return a },
		"the computer starts again":   func(w *world, _ *app) *app { w.reboot(); return w.app(ann) },
		"the agent starts again":      func(w *world, _ *app) *app { w.crash(); return w.app(ann) },
		"no way to the exit any more": func(w *world, a *app) *app { w.os.hook(noRoute); a.ask("connection.resume", set{}); return a },
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(nil)
				a.connect("p1")
				a.op(a.ask("connection.pause", set{"minutes": 5}))
				pv := strict(a)
				if !slices.Contains(pv["warnings"].([]any), any("AFTER_THE_PAUSE")) {
					t.Errorf("warnings %v", pv["warnings"])
				}
				a.wantOp(a.op(a.apply(pv)), "ok", "")
				a.until("PAUSED")
				a = end(w, a)
				time.Sleep(time.Minute)
				w.os.mu.Lock()
				g, boot := w.os.c.Guard, w.os.c.Boot
				w.os.mu.Unlock()
				if g == nil || !g.Strict || !boot || w.os.now() == "open" {
					t.Errorf("state %s, guard %+v, comes back after a restart: %v, applications reach %q", say(a.snap()), g, boot, w.os.now())
				}
			})
		})
	}
	t.Run("and taken back", func(t *testing.T) {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			a.connect("p1")
			a.op(a.ask("connection.pause", set{"minutes": 5}))
			pv := strict(a)
			a.wantOp(a.op(a.apply(pv)), "ok", "")
			a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": pv["changeId"]})), "ok", "")
			a.until("PAUSED")
			a.op(a.ask("connection.resume", set{}))
			a.until("EXIT_ACTIVE")
			w.os.mu.Lock()
			defer w.os.mu.Unlock()
			if a.mode("p1") != "manual" || w.os.c.Guard.Strict || w.os.c.Boot {
				t.Errorf("mode %s, guard %+v, boot %v", a.mode("p1"), w.os.c.Guard, w.os.c.Boot)
			}
		})
	})
}

// The minute runs out while the connection is lost. What is wanted from then on
// is the old profile, not only what is stored.
func TestUnconfirmedChangeOfALostConnection(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		time.Sleep(2 * time.Minute)
		w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		a.until("EXIT_ACTIVE")
		w.os.mu.Lock()
		defer w.os.mu.Unlock()
		if a.mode("p1") != "manual" || w.os.c.Guard.Strict {
			t.Errorf("the profile says %s, the guard is strict: %v", a.mode("p1"), w.os.c.Guard.Strict)
		}
	})
}

// Somebody tries less protection and does not confirm it. The way back is not
// there just now, for example because the network is away. What was not
// confirmed does not go on for that.
func TestLessProtectionIsNotKept(t *testing.T) {
	for name, c := range map[string]struct{ had, tried set }{
		"strict":                   {set{"failureMode": "strict"}, set{"failureMode": "manual"}},
		"closed local network":     {nil, atHome(nil)},
		"names filtered here":      {set{"dnsPolicy": "local-filter"}, set{"dnsPolicy": "tunnel"}},
		"a VPN, not filters alone": {nil, set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"}},
	} {
		for _, how := range []string{"nobody answers", "taken back"} {
			t.Run(name+", "+how, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(c.had)
					a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
					a.connect("p1")
					change := set{"revision": 1}
					for k, v := range c.tried {
						change[k] = v
					}
					pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", change)})
					a.wantOp(a.op(a.apply(pv)), "ok", "")
					w.refuse(noWay, "Prepare")
					if how == "taken back" {
						a.op(a.ask("policy.rollback", set{"changeId": pv["changeId"]}))
					} else {
						time.Sleep(65 * time.Second)
					}
					for range 2 {
						time.Sleep(5 * time.Minute)
						if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" || len(w.lan()) > 0 {
							t.Errorf("it says %s, applications reach %q and %v", say(s), w.os.now(), w.lan())
						}
					}
					w.refuse(nil)
					a.within(3*time.Minute, "EXIT_ACTIVE")
					if want := c.had["failureMode"] == "strict"; w.strict() != want || len(w.lan()) > 0 {
						t.Errorf("the guard is strict: %v, and lets %v through", w.strict(), w.lan())
					}
				})
			})
		}
	}
}

// The exit dies while less protection is tried, or the computer starts again in
// the middle. The profile says strict afterwards, and so it is.
func TestLessProtectionThatIsInterrupted(t *testing.T) {
	for name, c := range map[string]struct {
		dead bool
		wait time.Duration
	}{
		"the exit dies":                     {true, 70 * time.Second},
		"the exit dies, and nobody waited":  {true, 10 * time.Second},
		"the computer starts in the middle": {false, 10 * time.Second},
	} {
		for _, clean := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, stopped in order: %v", name, clean), func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": "strict"})
					a.connect("p1")
					pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "manual"})})
					a.wantOp(a.op(a.apply(pv)), "ok", "")
					if c.dead {
						w.os.set(func(o *fakeOS) { o.dead[athens] = true })
						w.os.emit(platform.EventTunnelLost)
					}
					w.refuse(noWay, "Prepare")
					time.Sleep(c.wait)
					if c.wait > time.Minute && (a.snap().State != "BLOCKED" || !w.os.has("boot")) {
						t.Errorf("nobody confirmed it, and it says %s, next start closed: %v", say(a.snap()), w.os.has("boot"))
					}
					if !clean {
						w.crash()
					}
					w.reboot()
					a = w.app(ann)
					time.Sleep(20 * time.Second)
					if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" || a.mode("p1") != "strict" {
						t.Errorf("after the start it says %s, applications reach %q, and the profile is %s", say(s), w.os.now(), a.mode("p1"))
					}
					w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
					w.refuse(nil)
					a.within(3*time.Minute, "EXIT_ACTIVE")
				})
			})
		}
	}
}

// What is tried needs no exit, so the record of the wish names none. The profile
// is strict again after the start, and it finds its exit by itself.
func TestTrialWithoutAnExitThatIsInterrupted(t *testing.T) {
	for name, tried := range map[string]set{
		"filters alone":    {"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter", "failureMode": "manual"},
		"the home gateway": {"routingMode": "HOME_GATEWAY", "dnsPolicy": "gateway", "gatewayId": "g1", "failureMode": "manual", "allowedExitIds": []string{}, "preferredExitId": nil},
	} {
		for how, again := range map[string]func(w *world){
			"the service is restarted": func(w *world) { w.restart() },
			"the service was killed":   func(w *world) { w.crash() },
			"the computer is started":  func(w *world) { w.reboot() },
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				in(t, func(w *world) {
					w.gateway()
					a := w.app(ann)
					x := a.addExit("Athens", athens)
					a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
					a.addProfile("p1", set{"failureMode": "strict", "allowedExitIds": []string{x}, "preferredExitId": x})
					a.wantOp(a.connect("p1"), "ok", "")
					change := maps.Clone(tried)
					change["revision"] = 1
					pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", change)})
					a.wantOp(a.op(a.apply(pv)), "ok", "")
					w.refuse(noWay, "Prepare")
					time.Sleep(10 * time.Second)
					again(w)
					a = w.app(ann)
					time.Sleep(20 * time.Second)
					if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" || a.mode("p1") != "strict" {
						t.Errorf("after the start it says %s, applications reach %q, and the profile is %s", say(s), w.os.now(), a.mode("p1"))
					}
					w.refuse(nil)
					a.within(3*time.Minute, "EXIT_ACTIVE")
				})
			})
		}
	}
}

// Another provider of names is tried and not confirmed. The one from before
// comes back or nothing does.
func TestProviderThatIsNotConfirmed(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"dnsPolicy": "local-filter"})
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.wantOp(a.connect("p1"), "ok", "")
		pv := a.ask("policy.preview", set{"kind": "resolver", "resolverId": "cloudflare-1111"})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		w.refuse(noWay, "Prepare")
		time.Sleep(70 * time.Second)
		if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" {
			t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
		}
		w.refuse(nil)
		a.within(3*time.Minute, "EXIT_ACTIVE")
	})
}

// Somebody tries more protection and does not confirm it. When the way back is
// not there, the connection that works stays.
func TestMoreProtectionIsKept(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		w.refuse(noWay, "Prepare")
		time.Sleep(70 * time.Second)
		if s := a.snap(); s.State != "EXIT_ACTIVE" {
			t.Errorf("it says %s", say(s))
		}
	})
}

func TestOnlyOneChangeWaits(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("10.0.0.5", "ssh", 60)})
		a.op(a.apply(pv))
		two := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("10.0.0.6", "ssh", 60)})
		a.refused("policy.apply", set{"changeId": two["changeId"], "draftHash": two["draftHash"]}, "CONFLICT", "WAITS_FOR_CONFIRMATION")
	})
}

func TestChangeOfProviderAndFiltersByPreview(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		pv := a.ask("policy.preview", set{"kind": "filters", "filters": []set{{"category": "ads", "enabled": false}}})
		if !w.dns.blocks("doubleclick.net") {
			t.Fatal("a preview is not a change")
		}
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		if w.dns.blocks("doubleclick.net") || slices.Contains(a.snap().FiltersActive, "ads") {
			t.Error("still on")
		}
		a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": pv["changeId"]})), "ok", "")
		time.Sleep(time.Second)
		if !w.dns.blocks("doubleclick.net") {
			t.Error("not taken back")
		}
		pv = a.ask("policy.preview", set{"kind": "resolver", "resolverId": "mullvad-dns"})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		if w.dns.now().provider != "mullvad-dns" {
			t.Errorf("provider %s", w.dns.now().provider)
		}
		a.within(70*time.Second, "LOCAL_FILTERS")
		time.Sleep(65 * time.Second)
		if w.dns.now().provider != "quad9-secured" {
			t.Errorf("not taken back: %s", w.dns.now().provider)
		}
	})
}

// General access to the local network counts only where the person trusts it.
func TestLocalNetworkOnlyWhereTrusted(t *testing.T) {
	in(t, func(w *world) {
		auto := set{"onLogin": false, "onUntrustedWifi": false, "trustedNetworkIds": []string{"net-home"}, "onlyOnAcPower": false}
		a, _ := w.ready(set{"lanAccess": true, "autoConnect": auto})
		a.until("OFF")
		a.connect("p1")
		if len(w.lan()) == 0 {
			t.Error("the printer at home is not reachable")
		}
		// Somebody else's network with the same name.
		w.os.move(platform.NetworkInfo{ID: "net-evil", Label: "Home", Kind: "wifi"})
		time.Sleep(3 * time.Second)
		if got := w.lan(); len(got) != 0 {
			t.Errorf("open on a network nobody trusts: %v", got)
		}
		w.os.move(platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"})
		time.Sleep(3 * time.Second)
		if len(w.lan()) == 0 {
			t.Error("closed at home")
		}
		a.until("EXIT_ACTIVE")
	})
}

// ownRule is the rule a person made, as the list shows it.
func (a *app) ownRule() map[string]any {
	a.w.t.Helper()
	rules := a.ask("service.status", set{})["rules"].([]any)
	last := rules[len(rules)-1].(map[string]any)
	if last["builtin"] != false {
		a.w.t.Fatalf("no rule of a person in %v", rules)
	}
	return last
}

// The same address is another computer in a café.
func TestRuleStaysOnItsNetwork(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.10", "any-lan", nil)})
		if !slices.Contains(pv["warnings"].([]any), any("ONLY_ON_THIS_NETWORK")) {
			t.Errorf("warnings %v", pv["warnings"])
		}
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		a.ask("policy.confirm", set{"changeId": pv["changeId"]})
		if r := a.ownRule(); r["networkId"] != "net-home" || r["inactiveReason"] != nil || len(w.lan()) != 1 {
			t.Errorf("at home: %v, open %v", r, w.lan())
		}
		for _, n := range []platform.NetworkInfo{{ID: "net-evil", Label: "Home", Kind: "wifi"}, {Label: "Free Wi-Fi", Kind: "wifi"}, {Kind: "other"}} {
			w.os.move(n)
			time.Sleep(time.Second)
			if r := a.ownRule(); r["networkId"] != "net-home" || r["inactiveReason"] != "RULE_OTHER_NETWORK" || len(w.lan()) != 0 {
				t.Errorf("on %+v: %v, open %v", n, r, w.lan())
			}
		}
		a.refused("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.10", "any-lan", nil)}, "CONFLICT", "NETWORK_NOT_KNOWN")
		w.os.move(platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"})
		time.Sleep(3 * time.Second)
		if r := a.ownRule(); r["inactiveReason"] != nil || len(w.lan()) != 1 {
			t.Errorf("back at home: %v, open %v", r, w.lan())
		}
	})
}

// Nobody knows where a rule of an older version was meant to count.
// With the VPN off as well, a window hears that the computer is on another
// network now, and what it reads then says which rules count.
func TestWindowHearsOfAnotherNetwork(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.10", "any-lan", nil)})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		if a.snap().PendingConfirmation != nil {
			a.ask("policy.confirm", set{"changeId": pv["changeId"]})
		}
		home := platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"}
		heard := func(what string, n platform.NetworkInfo, reason any, events int) {
			t.Helper()
			before := len(a.events("networks.changed"))
			w.os.move(n)
			time.Sleep(time.Second)
			if got := len(a.events("networks.changed")) - before; got != events {
				t.Errorf("%s: %d events instead of %d", what, got, events)
			}
			if r := a.ownRule(); r["inactiveReason"] != reason {
				t.Errorf("%s: %v", what, r)
			}
		}
		heard("away", platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"}, "RULE_OTHER_NETWORK", 1)
		heard("no network", platform.NetworkInfo{Kind: "none"}, "RULE_OTHER_NETWORK", 1)
		heard("back at home", home, nil, 1)
		heard("still at home", home, nil, 0)
		a.until("OFF")
	})
}

func TestRuleWithoutANetworkOpensNothing(t *testing.T) {
	in(t, func(w *world) {
		w.ready(set{"failureMode": "strict"})
		w.stop()
		db, err := storage.OpenAgent(w.file(engine.DatabaseFile), storage.AgentOptions{})
		if err != nil {
			t.Fatal(err)
		}
		doc := json.RawMessage(`{"destination":"192.168.1.10/32","service":"any-lan","permanent":true}`)
		if err := db.Update(context.Background(), func(tx *storage.Tx) error {
			tx.PutLease(storage.Lease{ID: "old", Kind: "lan-rule", Owner: ann, Doc: doc, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(1000 * time.Hour), Boot: w.boot, Mono: w.mono()})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		w.start()
		a := w.app(ann)
		a.connect("p1")
		if r := a.ownRule(); r["networkId"] != nil || r["inactiveReason"] != "RULE_NAMES_NO_NETWORK" || len(w.lan()) != 0 {
			t.Errorf("%v, open %v", r, w.lan())
		}
		a.wantOp(a.op(a.apply(a.ask("policy.preview", set{"kind": "firewall-rule", "removeRuleId": "old"}))), "ok", "")
	})
}

func atHome(change set) set {
	out := set{"lanAccess": true, "autoConnect": set{"onLogin": false, "onUntrustedWifi": false, "trustedNetworkIds": []string{"net-home"}, "onlyOnAcPower": false}}
	for k, v := range change {
		out[k] = v
	}
	return out
}

// The exit uses addresses from a private range, as most of them do. The local
// network is reachable all the same, apart from that range: there the name server
// of the exit has to answer and not a device in the house.
func TestLocalNetworkBesideTheTunnel(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		in(t, func(w *world) {
			a, _ := w.ready(atHome(set{"failureMode": mode}))
			look := func(when string, open bool) {
				t.Helper()
				time.Sleep(10 * time.Second)
				if a.within(time.Minute, "EXIT_ACTIVE"); slices.Contains(w.lan(), "192.168.0.0/16") != open || slices.Contains(w.lan(), "10.0.0.0/8") {
					t.Errorf("%s, %s: the guard lets out %v", mode, when, w.lan())
				}
			}
			a.wantOp(a.connect("p1"), "ok", "")
			look("connected at home", true)
			w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
			look("away", false)
			w.os.move(platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"})
			look("home again", true)
			w.restart()
			a = w.app(ann)
			look("the service started again", true)
			// Whoever has a home in that range names the device.
			pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("10.0.1.5", "any-lan", nil)})
			a.wantOp(a.op(a.apply(pv)), "ok", "")
			if look("with a rule", true); !slices.Contains(w.lan(), "10.0.1.5/32") {
				t.Errorf("%s: the device is not among %v", mode, w.lan())
			}
		})
	}
}

// What was open at home is closed on another network, also when nothing can be
// connected there.
func TestLocalNetworkOfAnotherPlaceWhileBlocked(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(atHome(set{"failureMode": "strict"}))
		a.connect("p1")
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		a.until("BLOCKED TUNNEL_LOST")
		w.os.hook(noRoute)
		w.os.move(platform.NetworkInfo{ID: "net-evil", Label: "Free Wi-Fi", Kind: "wifi"})
		time.Sleep(time.Second)
		if got := w.lan(); len(got) != 0 {
			t.Errorf("state %s, on a network nobody trusts, still reachable outside the tunnel: %v", say(a.snap()), got)
		}
	})
}

// Somebody asks for another exit just while the guard is adapted to the next
// network, and that exit cannot be reached. The connection stays, and what was
// open at home is closed all the same.
func TestLocalNetworkOfAnotherPlaceIsForgotten(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		for _, wait := range []time.Duration{0, 50 * time.Millisecond, 500 * time.Millisecond} {
			in(t, func(w *world) {
				a, _ := w.ready(atHome(set{"failureMode": mode}))
				spare := a.addExit("Spare", elsewhere)
				a.connect("p1")
				if len(w.lan()) == 0 {
					t.Fatal("nothing is open at home, so this test proves nothing")
				}
				w.os.hook(func(ctx context.Context, step string) error {
					switch step {
					case "Guard", "Hold": // some systems need a moment for that
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(100 * time.Millisecond):
						}
					case "Prepare":
						return noWay
					}
					return nil
				})
				w.os.move(platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"})
				time.Sleep(wait)
				a.ask("connection.switch", set{"exitId": spare})
				time.Sleep(5 * time.Second)
				if got := w.lan(); len(got) != 0 {
					t.Errorf("%s, asked after %v: on a network nobody trusts, still reachable outside the tunnel: %v", mode, wait, got)
				}
			})
		}
	}
}

// Taking a permission back works in every state, and it does not wait for
// anything that is going on.
func TestPermissionIsTakenBackAtAnyTime(t *testing.T) {
	remove := func(a *app, id any) map[string]any {
		return a.apply(a.ask("policy.preview", set{"kind": "firewall-rule", "removeRuleId": id}))
	}
	closed := func(a *app, _ any) map[string]any {
		return a.apply(a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})}))
	}
	whileBlocked := func(w *world, a *app) {
		w.os.hook(noRoute)
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.emit(platform.EventTunnelLost)
		time.Sleep(2 * time.Second)
	}
	whileTrying := func(w *world, a *app) {
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Activate" {
				<-ctx.Done() // for as long as it is allowed to take
				return ctx.Err()
			}
			return nil
		})
		w.os.emit(platform.EventTunnelLost)
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		for w.os.count("Activate") < 2 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	for name, c := range map[string]struct {
		state func(w *world, a *app)
		take  func(a *app, rule any) map[string]any
		rule  bool
	}{
		"a rule while blocked":                      {whileBlocked, remove, true},
		"a rule during an attempt":                  {whileTrying, remove, true},
		"a rule while connected":                    {func(*world, *app) {}, remove, true},
		"the whole local network while blocked":     {whileBlocked, closed, false},
		"the whole local network during an attempt": {whileTrying, closed, false},
		"the whole local network while connected":   {func(*world, *app) {}, closed, false},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				change := set{"failureMode": "strict"}
				if !c.rule {
					change = atHome(change)
				}
				a, _ := w.ready(change)
				a.until("OFF")
				a.connect("p1")
				var id any
				if c.rule {
					pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.0/24", "any-lan", nil)})
					a.wantOp(a.op(a.apply(pv)), "ok", "")
					a.ask("policy.confirm", set{"changeId": pv["changeId"]})
					rules := a.ask("service.status", set{})["rules"].([]any)
					id = rules[len(rules)-1].(map[string]any)["ruleId"]
				}
				if len(w.lan()) == 0 {
					t.Fatal("nothing is open, so this proves nothing")
				}
				c.state(w, a)
				attempts, began := w.os.count("Prepare"), time.Now()
				a.wantOp(a.op(c.take(a, id)), "ok", "")
				if took := time.Since(began); took > time.Second {
					t.Errorf("it took %v", took)
				}
				if got := w.lan(); len(got) != 0 {
					t.Errorf("state %s, still open: %v", say(a.snap()), got)
				}
				if name == "the whole local network while connected" && (w.os.count("Prepare") != attempts || a.snap().PendingConfirmation != nil) {
					t.Error("it was connected again, or it asks for a confirmation")
				}
				time.Sleep(time.Hour)
				if got := w.lan(); len(got) != 0 {
					t.Errorf("an hour later state %s, open again: %v", say(a.snap()), got)
				}
				if slices.Contains(w.os.flows()[1:], "open") {
					t.Errorf("a gap: %q", w.os.flows())
				}
			})
		})
	}
}

// Another change waits for its confirmation. Taking that one back must not
// bring the permission back.
func TestPermissionTakenBackWhileAChangeWaits(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(atHome(nil))
		a.until("OFF")
		a.connect("p1")
		a.op(a.apply(a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", atHome(set{"revision": 1, "failureMode": "strict"}))})))
		a.wantOp(a.op(a.apply(a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 2, "failureMode": "strict"})}))), "ok", "")
		if got := w.lan(); len(got) != 0 || a.snap().PendingConfirmation == nil {
			t.Errorf("open: %v, waiting: %v", got, a.snap().PendingConfirmation)
		}
		time.Sleep(2 * time.Minute)
		a.until("EXIT_ACTIVE")
		if got := w.lan(); len(got) != 0 || a.mode("p1") != "manual" {
			t.Errorf("after the other change was taken back: open %v, mode %s", got, a.mode("p1"))
		}
		w.restart()
		a = w.app(ann)
		a.until("EXIT_ACTIVE")
		if got := w.lan(); len(got) != 0 {
			t.Errorf("open after a restart: %v", got)
		}
	})
}

func TestRuleTakenBackWhileBlockedByItsUndo(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.0/24", "any-lan", nil)})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.hook(noRoute)
		w.os.emit(platform.EventTunnelLost)
		time.Sleep(2 * time.Second)
		a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": pv["changeId"]})), "ok", "")
		if got := w.lan(); len(got) != 0 {
			t.Errorf("state %s, the guard still lets through %v", say(a.snap()), got)
		}
	})
}

func TestConnectByItself(t *testing.T) {
	auto := func(login, wifi, ac bool, trusted ...string) set {
		return set{"autoConnect": set{"onLogin": login, "onUntrustedWifi": wifi, "trustedNetworkIds": append([]string{}, trusted...), "onlyOnAcPower": ac}}
	}
	cafe := platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"}
	t.Run("not without a rule", func(t *testing.T) {
		in(t, func(w *world) {
			a, _ := w.ready(auto(false, false, false))
			w.os.move(cafe)
			w.reboot()
			a = w.app(ann)
			a.watch(true)
			time.Sleep(time.Minute)
			a.until("OFF")
		})
	})
	t.Run("on another Wi-Fi", func(t *testing.T) {
		in(t, func(w *world) {
			a, _ := w.ready(auto(false, true, false, "net-home"))
			time.Sleep(time.Second)
			a.until("OFF") // trusted
			w.os.move(cafe)
			a.until("EXIT_ACTIVE")
			// The person knows better.
			a.op(a.ask("connection.disconnect", set{}))
			w.os.emit(platform.EventNetworkChanged)
			w.os.emit(platform.EventResume)
			time.Sleep(time.Minute)
			a.until("OFF")
			// Another network that only has a trusted name.
			w.os.move(platform.NetworkInfo{ID: "net-2", Label: "Home", Kind: "wifi"})
			a.until("EXIT_ACTIVE")
		})
	})
	t.Run("after signing in", func(t *testing.T) {
		in(t, func(w *world) {
			a, _ := w.ready(auto(true, false, false))
			a.until("OFF")
			w.reboot()
			b := w.app(bob)
			b.watch(true)
			time.Sleep(time.Second)
			b.until("OFF") // the rule is not theirs
			a = w.app(ann)
			a.watch(true)
			a.until("EXIT_ACTIVE")
			a.op(a.ask("connection.disconnect", set{}))
			a.c.Close()
			a = w.app(ann)
			a.watch(true)
			time.Sleep(time.Second)
			a.until("OFF") // opening the window again is not signing in
		})
	})
	t.Run("only with power", func(t *testing.T) {
		in(t, func(w *world) {
			yes, no := true, false
			a, _ := w.ready(auto(false, true, true))
			a.op(a.ask("connection.disconnect", set{}))
			n := cafe
			n.OnBattery = &yes
			w.os.move(n)
			time.Sleep(time.Minute)
			a.until("OFF")
			w.os.set(func(o *fakeOS) { o.net.OnBattery = &no })
			w.os.emit(platform.EventPowerChanged)
			a.until("EXIT_ACTIVE")
		})
	})
	t.Run("not into a sign-in page", func(t *testing.T) {
		in(t, func(w *world) {
			yes, no := true, false
			a, _ := w.ready(auto(false, true, false, "net-home"))
			n := cafe
			n.CaptivePortal = &yes
			w.os.move(n)
			time.Sleep(time.Second)
			a.until("OFF CAPTIVE_PORTAL")
			w.os.set(func(o *fakeOS) { o.net.CaptivePortal = &no })
			w.os.emit(platform.EventNetworkChanged)
			a.until("EXIT_ACTIVE")
		})
	})
}

// Strict protection does not open for a sign-in page. The person sees why.
// A Wi-Fi network without a router that can be recognised never gets an
// identity. It is no trusted one then.
func TestWifiWithoutAnIdentity(t *testing.T) {
	nameless := func(name string) platform.NetworkInfo { return platform.NetworkInfo{Label: name, Kind: "wifi"} }
	begin := func(w *world) *app {
		a, _ := w.ready(set{"autoConnect": set{"onLogin": false, "onUntrustedWifi": true, "trustedNetworkIds": []string{"net-home"}, "onlyOnAcPower": false}})
		time.Sleep(time.Second)
		return a
	}
	t.Run("protected after a few seconds", func(t *testing.T) {
		in(t, func(w *world) {
			a := begin(w)
			w.os.move(nameless("Free Wi-Fi"))
			time.Sleep(3 * time.Second)
			if s := say(a.snap()); s != "OFF" {
				t.Errorf("three seconds after joining: %s", s)
			}
			a.within(4*time.Second, "EXIT_ACTIVE")
		})
	})
	t.Run("a trusted one whose router answers late", func(t *testing.T) {
		in(t, func(w *world) {
			a := begin(w)
			w.os.move(nameless("Home"))
			time.Sleep(3 * time.Second)
			w.os.move(platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi"})
			time.Sleep(time.Minute)
			if s := say(a.snap()); s != "OFF" {
				t.Errorf("at home: %s", s)
			}
		})
	})
	t.Run("the person disconnects there", func(t *testing.T) {
		in(t, func(w *world) {
			a := begin(w)
			w.os.move(nameless("Free Wi-Fi"))
			time.Sleep(time.Minute)
			a.op(a.ask("connection.disconnect", set{}))
			w.os.emit(platform.EventPowerChanged)
			w.os.emit(platform.EventNetworkChanged)
			time.Sleep(time.Minute)
			if s := say(a.snap()); s != "OFF" {
				t.Errorf("behind the person's back: %s", s)
			}
			w.os.move(nameless("Airport"))
			time.Sleep(time.Minute)
			if s := say(a.snap()); s != "EXIT_ACTIVE" {
				t.Errorf("on the next one: %s", s)
			}
		})
	})
	t.Run("a cable without a router is none", func(t *testing.T) {
		in(t, func(w *world) {
			a := begin(w)
			w.os.move(platform.NetworkInfo{Kind: "wired"})
			time.Sleep(time.Minute)
			if s := say(a.snap()); s != "OFF" {
				t.Errorf("%s", s)
			}
		})
	})
}

func TestSignInPageDoesNotOpenAStrictProfile(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		yes, no := true, false
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		w.os.move(platform.NetworkInfo{ID: "net-hotel", Kind: "wifi", CaptivePortal: &yes})
		a.until("BLOCKED CAPTIVE_PORTAL")
		time.Sleep(10 * time.Minute)
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
		w.os.set(func(o *fakeOS) { delete(o.dead, athens); o.net.CaptivePortal = &no })
		w.os.emit(platform.EventNetworkChanged)
		a.until("EXIT_ACTIVE")
	})
}
