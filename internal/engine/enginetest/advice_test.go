package enginetest

import (
	"slices"
	"strings"
	"testing"
)

func TestAdviceWithoutAModel(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		off := a.ask("advice.ask", set{"topic": "state", "language": "en"})
		if off["rules"] != "There is no active connection." || off["waiting"] != false || off["reasonCode"] != "MODEL_OFF" {
			t.Errorf("switched off: %v", off)
		}
		a.connect("p1")
		a.until("EXIT_ACTIVE")
		if r := a.ask("advice.ask", set{"topic": "state", "language": "el"}); !strings.HasPrefix(r["rules"].(string), "Υπάρχει σύνδεση με έξοδο VPN.") {
			t.Errorf("connected: %v", r)
		}
		before := a.snap()
		other := a.addExit("Zürich secret name", "198.51.100.9:51820")
		r := a.ask("advice.ask", set{"topic": "exits", "language": "en"})
		ids := r["exitIds"].([]any)
		text := r["rules"].(string)
		if len(ids) != 2 || !slices.Contains(ids, any(x)) || !slices.Contains(ids, any(other)) || !strings.Contains(text, "Exit 2: ") {
			t.Errorf("both exits: %v", r)
		}
		for _, private := range []string{"Zürich", "198.51.100", x, other} {
			if strings.Contains(text, private) {
				t.Errorf("%q in the text:\n%s", private, text)
			}
		}
		if after := a.snap(); after.State != before.State || after.Generation != before.Generation {
			t.Errorf("asking changed the connection: %s", after.State)
		}
	})
}

// An exit that the profile refuses must not be recommended.
func TestAdviceComparesOnlyWhatFits(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		other := a.addExit("other", "198.51.100.9:51820")
		a.addProfile("p2", set{"allowedExitIds": []string{other}, "preferredExitId": nil})
		r := a.ask("advice.ask", set{"topic": "exits", "language": "en", "profileId": "p2"})
		if ids := r["exitIds"].([]any); len(ids) != 1 || ids[0] != any(other) {
			t.Errorf("compared %v, %s is not allowed", ids, x)
		}
		a.addProfile("p3", set{"allowedExitIds": []string{other}, "preferredExitId": nil, "blockWithoutExitIp": true})
		r = a.ask("advice.ask", set{"topic": "exits", "language": "en", "profileId": "p3"})
		if len(r["exitIds"].([]any)) != 0 || r["reasonCode"] != "NO_SAFE_EXIT" || !strings.Contains(r["rules"].(string), "No exit meets the profile.") {
			t.Errorf("nothing fits: %v", r)
		}
		a.refused("advice.ask", set{"topic": "exits", "language": "en", "profileId": "nobody"}, "NOT_FOUND")
		if b := w.app(bob); len(b.ask("advice.ask", set{"topic": "exits", "language": "en"})["exitIds"].([]any)) != 0 {
			t.Error("somebody else's exits are compared")
		}
	})
}
