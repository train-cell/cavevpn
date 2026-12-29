package enginetest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// flow is what the window sends for one purpose. Its own tests compare the
// same file with what it really sends, so neither side can move away alone.
type flow struct {
	Requests []struct {
		Command string
		Payload json.RawMessage
		Until   string
	}
}

// play sends the requests of the window and nothing else. The names in it
// that start with a dollar sign stand for what an earlier answer brought.
func (a *app) play(name string) {
	a.w.t.Helper()
	b, err := os.ReadFile("../../../packages/contracts/v1/flows/" + name + ".json")
	if err != nil {
		a.w.t.Fatal(err)
	}
	var f flow
	if err := json.Unmarshal(b, &f); err != nil || len(f.Requests) == 0 {
		a.w.t.Fatalf("%s: %v", name, err)
	}
	known := map[string]string{"$provider": "quad9-secured"}
	for _, r := range f.Requests {
		payload := string(r.Payload)
		if strings.Contains(payload, `"$handle"`) {
			// The program reads the file that the person picked, and the window gets only the handle.
			known["$handle"], _ = a.ask("exits.inspect", set{"format": "wireguard", "content": wg("192.0.2.10:51820", "")})["handle"].(string)
		}
		for from, to := range known {
			payload = strings.ReplaceAll(payload, `"`+from+`"`, `"`+to+`"`)
		}
		answer := a.ask(r.Command, json.RawMessage(payload))
		for from, key := range map[string]string{"$exit": "exitId", "$change": "changeId", "$hash": "draftHash"} {
			if s, ok := answer[key].(string); ok {
				known[from] = s
			}
		}
		if r.Until != "" {
			a.until(r.Until)
		}
	}
}

// A new installation has no profile and no exit, and nobody but the window
// makes them. What it sends has to be enough.
func TestTheWindowConnectsFromAnEmptyDatabase(t *testing.T) {
	for _, name := range []string{"first-connection", "first-filters"} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.start()
				a := w.app(ann)
				for _, list := range []string{"profiles.list", "exits.list"} {
					if items := a.ask(list, set{})["items"].([]any); len(items) != 0 {
						t.Fatalf("%s has %v", list, items)
					}
				}
				a.play(name)
			})
		})
	}
}

// The window gives the first profiles always the same names and reads from the
// refusal whether they are there already or belong to somebody else.
func TestTheFirstProfilesAreMadeOnce(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a, b := w.app(ann), w.app(bob)
		first := set{"profile": profile("vpn", nil)}
		a.ask("profiles.save", first)
		a.refused("profiles.save", first, "STALE_REVISION", `"revision":1`)
		b.refused("profiles.save", first, "NOT_FOUND")
		b.ask("profiles.save", set{"profile": profile("vpn-2", nil)})
		if n := len(a.ask("profiles.list", set{})["items"].([]any)); n != 1 {
			t.Fatalf("%d profiles", n)
		}
	})
}
