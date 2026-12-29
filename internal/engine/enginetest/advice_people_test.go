package enginetest

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

// ownModel is what the settings show this person as the model.
func (a *app) ownModel() (url, name any) {
	a.w.t.Helper()
	p := a.ask("service.status", set{})["preferences"].(map[string]any)
	return p["localModelUrl"], p["localModelName"]
}

// lastPreferences is what the last event told this person, nil without one.
func (a *app) lastPreferences() *contracts.Preferences {
	a.w.t.Helper()
	ev := a.events("preferences.changed")
	if len(ev) == 0 {
		return nil
	}
	var p contracts.Preferences
	if err := json.Unmarshal(ev[len(ev)-1], &p); err != nil {
		a.w.t.Fatal(err)
	}
	return &p
}

// Two people use one computer. The answer about the exits of one is not for the
// other, and neither chooses who gets the facts of the other.
func TestAModelBelongsToOnePerson(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		b.watch(true)
		b.ask("preferences.patch", set{"localModelUrl": "http://127.0.0.1:4444", "localModelName": "of-bob"})
		if ev := a.lastPreferences(); ev != nil {
			t.Errorf("Ann is told about the model of Bob: %+v", ev)
		}
		if ev := b.lastPreferences(); ev == nil || val(ev.LocalModelName) != "of-bob" {
			t.Errorf("Bob is not told: %+v", ev)
		}
		if url, name := a.ownModel(); url != nil || name != nil {
			t.Errorf("Ann sees %v %v", url, name)
		}
		w.modelSays("STATE OFF\nThere is no connection.", time.Second)
		if r := a.ask("advice.ask", set{"topic": "state", "language": "en"}); r["reasonCode"] != "MODEL_OFF" || r["waiting"] != false {
			t.Errorf("Ann set no model: %v", r)
		}
		w.mu.Lock()
		if len(w.prompts) != 0 {
			t.Errorf("the model of Bob got a question of Ann: %q", w.prompts)
		}
		w.mu.Unlock()

		// Each with their own, at the same time.
		a.ask("preferences.patch", set{"localModelUrl": "http://127.0.0.1:5555", "localModelName": "of-ann"})
		if url, name := b.ownModel(); url != "http://127.0.0.1:4444" || name != "of-bob" {
			t.Errorf("Bob sees %v %v", url, name)
		}
		about := set{"topic": "state", "language": "en"}
		for _, one := range []*app{a, b} {
			if r := one.ask("advice.ask", about); r["waiting"] != true {
				t.Errorf("an open question of somebody else: %v", r)
			}
			if r := one.ask("advice.ask", about); r["reasonCode"] != "BUSY" {
				t.Errorf("two questions of one person: %v", r)
			}
		}
		if got := a.answered(3 * time.Second); len(got) != 1 || val(got[0].Model) != "of-ann" {
			t.Errorf("Ann gets %+v", got)
		}
		if got := b.answered(0); len(got) != 1 || val(got[0].Model) != "of-bob" {
			t.Errorf("Bob gets %+v", got)
		}
	})
}

// What everybody shares still reaches everybody, and nobody loses the own part.
func TestSharedPreferencesKeepTheOwnModel(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		b.watch(true)
		b.ask("preferences.patch", set{"localModelUrl": "http://127.0.0.1:4444", "localModelName": "of-bob"})
		for name, change := range map[string]func(){
			"theme":    func() { a.ask("preferences.patch", set{"theme": "dark"}) },
			"resolver": func() { a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"}) },
			"policy": func() {
				pv := a.ask("policy.preview", set{"kind": "resolver", "resolverId": "mullvad-dns"})
				a.op(a.apply(pv))
			},
		} {
			n := len(b.events("preferences.changed"))
			change()
			if ev := b.lastPreferences(); len(b.events("preferences.changed")) != n+1 || val(ev.LocalModelName) != "of-bob" {
				t.Errorf("%s: Bob is told %+v", name, ev)
			}
			if ev := a.lastPreferences(); ev == nil || ev.LocalModelURL != nil || ev.LocalModelName != nil {
				t.Errorf("%s: Ann is told %+v", name, ev)
			}
		}
		w.restart()
		a, b = w.app(ann), w.app(bob)
		if _, name := b.ownModel(); name != "of-bob" {
			t.Errorf("after a restart Bob has %v", name)
		}
		if url, name := a.ownModel(); url != nil || name != nil {
			t.Errorf("after a restart Ann has %v %v", url, name)
		}
		// Only the own one can be cleared.
		a.ask("preferences.patch", set{"localModelUrl": nil, "localModelName": nil})
		if _, name := b.ownModel(); name != "of-bob" {
			t.Errorf("Ann cleared the model of Bob: %v", name)
		}
		b.ask("preferences.patch", set{"localModelUrl": nil, "localModelName": nil})
		if url, name := b.ownModel(); url != nil || name != nil {
			t.Errorf("Bob still has %v %v", url, name)
		}
	})
}

// A question of one person goes on when another one changes a setting.
func TestOnlyTheOwnChangeEndsAQuestion(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		b.watch(true)
		for _, one := range []*app{a, b} {
			one.ask("preferences.patch", set{"localModelUrl": "http://127.0.0.1:4444", "localModelName": "small"})
		}
		w.modelSays("STATE OFF\nThere is no connection.", 2*time.Second)
		a.ask("advice.ask", set{"topic": "state", "language": "en"})
		b.ask("advice.ask", set{"topic": "state", "language": "en"})
		b.ask("preferences.patch", set{"localModelUrl": nil})
		if got := b.answered(time.Second); len(got) != 1 || val(got[0].ReasonCode) != "MODEL_OFF" {
			t.Errorf("Bob gets %+v", got)
		}
		if got := a.answered(3 * time.Second); len(got) != 1 || !strings.Contains(val(got[0].Text), "no connection") {
			t.Errorf("Ann gets %+v", got)
		}
	})
}
