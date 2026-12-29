package enginetest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const admin = "0"

// asked is the change this app shows buttons for.
func (a *app) asked() any {
	a.w.t.Helper()
	if p := a.snap().PendingConfirmation; p != nil {
		return p.ChangeID
	}
	return nil
}

// raisedBy is a change of Ann to the connection everybody uses, which now waits
// for her answer.
func (w *world) raisedBy() (a, b *app, change any) {
	w.t.Helper()
	a, _ = w.ready(set{"failureMode": "manual"})
	b = w.app(bob)
	b.watch(true)
	a.wantOp(a.connect("p1"), "ok", "")
	pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"failureMode": "strict", "revision": 1})})
	a.wantOp(a.op(a.apply(pv)), "ok", "")
	return a, b, pv["changeId"]
}

// To confirm means "I still have access". Nobody else can say that, and nobody
// else may lower what somebody has raised.
func TestOnlyTheMakerAnswersAChange(t *testing.T) {
	in(t, func(w *world) {
		a, b, change := w.raisedBy()
		if n := len(a.events("policy.pending")); n != 1 {
			t.Errorf("Ann is asked %d times", n)
		}
		if ev := b.events("policy.pending"); len(ev) != 0 {
			t.Errorf("Bob is asked: %s", ev)
		}
		if a.asked() != change || b.asked() != nil {
			t.Errorf("Ann is asked for %v, Bob for %v", a.asked(), b.asked())
		}
		for _, x := range []*app{a, b} {
			s := x.ask("health.run", set{"checks": []string{"tunnel"}, "revealExitIp": false})["snapshot"].(map[string]any)
			if (s["pendingConfirmation"] != nil) != (x == a) {
				t.Errorf("a check tells %v", s["pendingConfirmation"])
			}
		}
		for _, ev := range b.events("connection.state") {
			if strings.Contains(string(ev), change.(string)) {
				t.Errorf("Bob is told: %s", ev)
			}
		}
		b.refused("policy.confirm", set{"changeId": change}, "NOT_FOUND")
		b.refused("policy.rollback", set{"changeId": change}, "NOT_FOUND")
		if a.profile("p1")["failureMode"] != "strict" || !w.strict() {
			t.Error("Bob changed something")
		}
		a.ask("policy.confirm", set{"changeId": change})
		if x, y := len(a.events("policy.settled")), len(b.events("policy.settled")); x != 1 || y != 0 {
			t.Errorf("the end is told to Ann %d times and to Bob %d times", x, y)
		}
		// Also later, and after a restart.
		b.refused("policy.rollback", set{"changeId": change}, "NOT_FOUND")
		w.restart()
		a, b = w.app(ann), w.app(bob)
		a.until("EXIT_ACTIVE")
		b.refused("policy.rollback", set{"changeId": change}, "NOT_FOUND")
		if !w.strict() {
			t.Error("the guard is not strict any more")
		}
		a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": change})), "ok", "")
	})
}

func TestTheAdministratorAnswersForEverybody(t *testing.T) {
	for _, command := range []string{"policy.confirm", "policy.rollback"} {
		in(t, func(w *world) {
			a, _, change := w.raisedBy()
			root := w.app(admin)
			if root.asked() != change {
				t.Errorf("the administrator sees %v", root.asked())
			}
			root.ask(command, set{"changeId": change})
			a.until("EXIT_ACTIVE")
			time.Sleep(2 * time.Minute)
			if got, want := a.profile("p1")["failureMode"] == "strict", command == "policy.confirm"; got != want {
				t.Errorf("%s: strict is %v", command, got)
			}
		})
	}
}

// Somebody else has to wait and is told for how long, but not for what.
func TestAnotherChangeWaits(t *testing.T) {
	in(t, func(w *world) {
		a, b, change := w.raisedBy()
		a.addProfile("p9", nil)
		b.addExit("of Bob", berlin)
		b.addProfile("b1", nil)
		pv := func(x *app, id string) map[string]any {
			return x.ask("policy.preview", set{"kind": "profile", "profile": profile(id, set{"failureMode": "strict", "revision": x.profile(id)["revision"]})})
		}
		own, other := pv(a, "p9"), pv(b, "b1")
		apply := func(x *app, p map[string]any, reason string) {
			t.Helper()
			e := x.refused("policy.apply", set{"changeId": p["changeId"], "draftHash": p["draftHash"]}, "CONFLICT", reason)
			until, err := time.Parse(time.RFC3339, e.SafeParams["expiresAt"].(string))
			if left := time.Until(until); err != nil || left < 50*time.Second || left > time.Minute {
				t.Errorf("%s: until %v, %v left", reason, e.SafeParams["expiresAt"], left)
			}
			for _, private := range []any{change, "p1", "strict"} {
				told, _ := json.Marshal(e)
				if x == b && strings.Contains(string(told), `"`+private.(string)+`"`) {
					t.Errorf("it tells %v: %s", private, told)
				}
			}
		}
		apply(a, own, "WAITS_FOR_CONFIRMATION")
		apply(b, other, "OTHER_CHANGE_WAITS")
		a.ask("policy.confirm", set{"changeId": change})
		other = pv(b, "b1")
		b.wantOp(b.op(b.apply(other)), "ok", "")
	})
}

// The place somebody declares as home is for nobody else.
func TestTheHomePlaceBelongsToOnePerson(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		b.watch(true)
		place := func(x *app) any {
			return x.ask("service.status", set{})["preferences"].(map[string]any)["homeLocationId"]
		}
		if p := a.ask("preferences.patch", set{"homeLocationId": "gr-athens"}); p["homeLocationId"] != "gr-athens" {
			t.Errorf("Ann gets %v", p["homeLocationId"])
		}
		if ev := b.lastPreferences(); ev != nil {
			t.Errorf("Bob is told %+v", ev)
		}
		if place(b) != nil {
			t.Errorf("Bob sees %v", place(b))
		}
		a.ask("preferences.patch", set{"theme": "dark"})
		if ev := b.lastPreferences(); ev == nil || ev.Theme != "dark" || ev.HomeLocationID != nil {
			t.Errorf("Bob is told %+v", ev)
		}
		b.ask("preferences.patch", set{"homeLocationId": "de-berlin"})
		w.restart()
		a, b = w.app(ann), w.app(bob)
		if place(a) != "gr-athens" || place(b) != "de-berlin" {
			t.Errorf("after a restart: %v and %v", place(a), place(b))
		}
	})
}

// Nobody has answered when the minute ends. The modules count that, although
// the event is not for everybody.
func TestTheEndOfAChangeReachesTheModules(t *testing.T) {
	in(t, func(w *world) {
		m := &module{name: "count"}
		w.modules = append(w.modules, m)
		a, b, _ := w.raisedBy()
		time.Sleep(2 * time.Minute)
		a.until("EXIT_ACTIVE")
		if x, y := len(a.events("policy.settled")), len(b.events("policy.settled")); x != 1 || y != 0 {
			t.Errorf("told to Ann %d times and to Bob %d times", x, y)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if !slices.Contains(m.saw, "policy.settled rolled-back") {
			t.Errorf("the module saw %v", m.saw)
		}
	})
}
