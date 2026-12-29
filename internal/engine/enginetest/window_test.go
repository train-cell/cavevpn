package enginetest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
)

// request is something that the window sends. The names in it that start with a
// dollar sign stand for what an earlier answer brought.
type request struct {
	Command string
	Payload json.RawMessage
	Until   string
}

// ofTheWindow reads one of the files that both sides test themselves with.
func ofTheWindow(t *testing.T, name string, into any) {
	t.Helper()
	b, err := os.ReadFile("../../../packages/contracts/v1/flows/" + name + ".json")
	if err == nil {
		err = json.Unmarshal(b, into)
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// filled puts what is known into a request.
func (a *app) filled(r request, known map[string]string) json.RawMessage {
	a.w.t.Helper()
	payload := string(r.Payload)
	if strings.Contains(payload, `"$handle"`) {
		// The program reads the file that the person picked, and the window gets only the handle.
		known["$handle"], _ = a.ask("exits.inspect", set{"format": "wireguard", "content": wg("192.0.2.10:51820", "")})["handle"].(string)
	}
	for from, to := range known {
		payload = strings.ReplaceAll(payload, `"`+from+`"`, `"`+to+`"`)
	}
	return json.RawMessage(payload)
}

// play sends the requests of the window and nothing else.
func (a *app) play(requests []request, known map[string]string) {
	a.w.t.Helper()
	for _, r := range requests {
		answer := a.ask(r.Command, a.filled(r, known))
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

func names() map[string]string {
	return map[string]string{"$provider": "quad9-secured", "$profile": "home", "$gateway": "g1"}
}

// A flow is what the window sends for one purpose. Its own tests compare the
// same file with what it really sends, so neither side can move away alone.
type flow struct{ Requests []request }

// A new installation has no profile and no exit, and nobody but the window
// makes them. What it sends has to be enough.
func TestTheWindowConnectsFromAnEmptyDatabase(t *testing.T) {
	for _, name := range []string{"first-connection", "first-filters"} {
		t.Run(name, func(t *testing.T) {
			var f flow
			ofTheWindow(t, name, &f)
			in(t, func(w *world) {
				w.start()
				a := w.app(ann)
				for _, list := range []string{"profiles.list", "exits.list"} {
					if items := a.ask(list, set{})["items"].([]any); len(items) != 0 {
						t.Fatalf("%s has %v", list, items)
					}
				}
				a.play(f.Requests, names())
			})
		})
	}
}

// The way through the gateway has no exit of this computer. The window once
// sent one, and nobody could connect through a gateway from it.
func TestTheWindowConnectsThroughTheGateway(t *testing.T) {
	var f flow
	ofTheWindow(t, "home-gateway", &f)
	in(t, func(w *world) {
		w.gateway()
		w.app(ann).play(f.Requests, names())
	})
}

// The demo stands in for the service in the tests of the window. Where it
// allowed more, those tests were green and people were refused.
func TestWhatTheDemoHasToRefuseToo(t *testing.T) {
	var f struct {
		Cases []struct {
			Name     string
			After    []request
			ExitGone bool
			Refusal  contracts.ApiError
			request
		}
	}
	ofTheWindow(t, "refusals", &f)
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			in(t, func(w *world) {
				if c.ExitGone {
					w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified"}
				}
				w.gateway()
				a, known := w.app(ann), names()
				a.play(c.After, known)
				synctest.Wait() // a service that has just started may still be busy with itself
				if c.ExitGone {
					w.os.set(func(o *fakeOS) { o.dead["192.0.2.10:51820"] = true })
					w.os.emit(platform.EventTunnelLost)
					// The profile is still named as the active one, and nothing can be paused.
					if s := a.until("DEGRADED TUNNEL_LOST"); s.ActiveProfileID == nil {
						t.Fatal("no profile is active")
					}
				}
				got := a.try(c.Command, a.filled(c.request, known)).Error
				if got == nil {
					t.Fatal("it was accepted")
				}
				want, _ := json.Marshal(c.Refusal.SafeParams)
				said, _ := json.Marshal(got.SafeParams)
				if got.ReasonCode != c.Refusal.ReasonCode || string(want) != string(said) {
					t.Errorf("%s %s instead of %s %s", got.ReasonCode, said, c.Refusal.ReasonCode, want)
				}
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
