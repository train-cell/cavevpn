package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

func (w *world) signOut(uid string, out bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.away == nil {
		w.away = map[string]bool{}
	}
	w.away[uid] = out
}

// two is a connection of Ann, and Bob with an exit and a profile of his own.
func (w *world) two(change set) (a, b *app, his string) {
	w.t.Helper()
	a, _ = w.ready(change)
	b = w.app(bob)
	b.watch(true)
	his = b.addExit("of Bob", berlin)
	b.addProfile("b1", nil)
	a.wantOp(a.connect("p1"), "ok", "")
	return a, b, his
}

func (a *app) controls() string { a.w.t.Helper(); return val(a.snap().ControlledBy) }

// touching is every command that changes the connection.
func touching(his string) map[string]set {
	return map[string]set{
		"connection.connect":    {"profileId": "b1"},
		"connection.switch":     {"profileId": "b1", "exitId": his},
		"connection.pause":      {"minutes": 5},
		"connection.disconnect": {},
		"recovery.restore":      {"resourceIds": []string{}, "overrideConflicts": false},
	}
}

// The programs of Ann go on behind the connection while Bob uses the computer.
// Nothing he does may put them in the open.
func TestSomebodyElseLeavesTheConnectionAlone(t *testing.T) {
	in(t, func(w *world) {
		a, b, his := w.two(nil)
		if x, y := a.controls(), b.controls(); x != "you" || y != "other" {
			t.Errorf("Ann sees %q, Bob sees %q", x, y)
		}
		for _, ev := range b.events("connection.state") {
			if strings.Contains(string(ev), `"`+ann+`"`) {
				t.Errorf("Bob is told who it is: %s", ev)
			}
		}
		before := w.os.count("Guard")
		for command, payload := range touching(his) {
			b.refused(command, payload, "CONFLICT", "CONTROLLED_BY_OTHER")
		}
		if s := a.snap(); say(s) != "EXIT_ACTIVE" || val(s.ActiveProfileID) != "p1" || !strings.HasPrefix(w.os.now(), "tunnel") || w.os.count("Guard") != before {
			t.Errorf("%s, traffic goes %s", say(s), w.os.now())
		}
		// The pause of Ann is hers as well.
		a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
		b.refused("connection.resume", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
		b.refused("connection.connect", set{"profileId": "b1"}, "CONFLICT", "CONTROLLED_BY_OTHER")
		a.wantOp(a.op(a.ask("connection.resume", set{})), "ok", "")
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		if a.controls() != "" || b.controls() != "" {
			t.Errorf("nothing is up, and %q controls it", a.controls())
		}
		b.wantOp(b.connect("b1"), "ok", "")
		a.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
	})
}

// The attempt belongs to the one who began it, before anything is up.
func TestSomebodyElseDoesNotCancel(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		slow := make(chan struct{})
		w.os.hook(func(ctx context.Context, step string) error {
			if step != "Prepare" {
				return nil
			}
			select {
			case <-slow:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		op := a.ask("connection.connect", set{"profileId": "p1"})
		b.refused("connection.cancel", set{"operationId": op["operationId"]}, "CONFLICT", "CONTROLLED_BY_OTHER")
		b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
		close(slow)
		a.wantOp(a.op(op), "ok", "")
	})
}

// A computer that people share: Ann has gone home and left it connected.
func TestTheNextPersonIsNotLockedOut(t *testing.T) {
	for command := range touching("") {
		t.Run(command, func(t *testing.T) {
			in(t, func(w *world) {
				a, b, his := w.two(nil)
				w.signOut(ann, true)
				b.wantOp(b.op(b.ask(command, touching(his)[command])), "ok", "")
				w.signOut(ann, false)
				if command == "connection.connect" || command == "connection.switch" {
					if b.controls() != "you" {
						t.Errorf("Bob connected, and he sees %q", b.controls())
					}
					a.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
				}
			})
		})
	}
}

// One question without an answer may not open a strict connection to everybody.
func TestUnknownSessionsKeepTheOwner(t *testing.T) {
	in(t, func(w *world) {
		a, b, _ := w.two(nil)
		w.mu.Lock()
		w.unsaid = true
		w.mu.Unlock()
		b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
	})
}

func TestTheAdministratorIsNeverLockedOut(t *testing.T) {
	for command, payload := range touching("") {
		if payload["profileId"] != nil {
			continue
		}
		t.Run(command, func(t *testing.T) {
			in(t, func(w *world) {
				w.two(nil)
				root := w.app(admin)
				if root.controls() != "other" {
					t.Errorf("the administrator sees %q", root.controls())
				}
				root.wantOp(root.op(root.ask(command, payload)), "ok", "")
			})
		})
	}
	// What the administrator connected is there for everybody.
	in(t, func(w *world) {
		a, b, _ := w.two(nil)
		root := w.app(admin)
		root.wantOp(root.connect("p1"), "ok", "")
		if x, y, z := root.controls(), a.controls(), b.controls(); x != "you" || y != "administrator" || z != "administrator" {
			t.Errorf("%q, %q and %q", x, y, z)
		}
		b.wantOp(b.op(b.ask("connection.disconnect", set{})), "ok", "")
	})
}

// Whose it is must outlive the service, or a restart would be the way around.
func TestTheOwnerStaysAfterARestart(t *testing.T) {
	for name, again := range map[string]func(w *world){"restart": (*world).restart, "killed": (*world).crash, "new start": (*world).reboot} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.two(set{"failureMode": "strict"})
				again(w)
				a, b := w.app(ann), w.app(bob)
				b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER") // also while it looks around
				a.until("EXIT_ACTIVE")
				if a.controls() != "you" || b.controls() != "other" {
					t.Errorf("Ann sees %q, Bob sees %q", a.controls(), b.controls())
				}
				b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
				w.signOut(ann, true)
				b.wantOp(b.op(b.ask("connection.disconnect", set{})), "ok", "")
			})
		})
	}
}

// Filters that stay on after a disconnect have no profile that would tell whose
// they are.
func TestTheOwnerOfFiltersStaysAfterARestart(t *testing.T) {
	in(t, func(w *world) {
		a, b, _ := w.two(nil)
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.wantOp(a.op(a.ask("connection.disconnect", set{"keepFilters": true})), "ok", "")
		a.until("LOCAL_FILTERS")
		b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
		w.restart()
		a, b = w.app(ann), w.app(bob)
		a.until("LOCAL_FILTERS")
		b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
		if a.controls() != "you" {
			t.Errorf("Ann sees %q", a.controls())
		}
	})
}

// A block that stays because the exit is gone protects Ann as well.
func TestSomebodyElseDoesNotOpenTheBlock(t *testing.T) {
	in(t, func(w *world) {
		a, b, _ := w.two(set{"failureMode": "strict"})
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Prepare" {
				return errors.New("some text")
			}
			return nil
		})
		w.os.set(func(o *fakeOS) { o.broken["tunnel"] = platform.Finding{Status: "fail", ReasonCode: "NO_HANDSHAKE"} })
		for a.snap().State != "BLOCKED" {
			time.Sleep(time.Second)
		}
		b.refused("connection.disconnect", set{}, "CONFLICT", "CONTROLLED_BY_OTHER")
		b.refused("recovery.restore", set{"resourceIds": []string{}, "overrideConflicts": true}, "CONFLICT", "CONTROLLED_BY_OTHER")
		if w.os.now() != "closed" {
			t.Errorf("traffic goes %s", w.os.now())
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
	})
}

// The settings are shared. What the connection of Ann works with stays, and
// everything else is open to Bob.
func TestSharedSettingsBehindAConnection(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": "https://address.example"})
		a.everyList()
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.addProfile("p2", set{"dnsPolicy": "local-filter"})
		b.ask("filters.setCategory", set{"category": "ads", "enabled": false}) // nothing is up
		b.ask("filters.setCategory", set{"category": "ads", "enabled": true})
		a.wantOp(a.connect("p2"), "ok", "")
		b.refused("filters.setCategory", set{"category": "ads", "enabled": false}, "CONFLICT", "CONTROLLED_BY_OTHER")
		b.refused("resolver.setUpstream", set{"resolverId": "mullvad-dns"}, "CONFLICT", "CONTROLLED_BY_OTHER")
		b.refused("preferences.patch", set{"exitIpVerifierUrl": "https://other.example"}, "CONFLICT", "CONTROLLED_BY_OTHER")
		b.ask("filters.setCategory", set{"category": "ads", "enabled": true})
		b.ask("preferences.patch", set{"homeLocationId": "gr-athens"})
		a.ask("filters.setCategory", set{"category": "ads", "enabled": false})
		w.signOut(ann, true)
		b.ask("filters.setCategory", set{"category": "trackers", "enabled": false})
	})
}

// A rule of Bob connects by itself. The filters that Ann asked for stay while
// she is there.
func TestARuleRespectsTheOwner(t *testing.T) {
	cafe := platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"}
	for _, gone := range []bool{false, true} {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			b := w.app(bob)
			b.addExit("of Bob", berlin)
			b.addProfile("b1", set{"failureMode": "strict", "autoConnect": alone(false, true)})
			a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
			a.addProfile("f1", set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
			a.wantOp(a.connect("f1"), "ok", "")
			w.signOut(ann, gone)
			w.os.move(cafe)
			time.Sleep(time.Minute)
			want, who := "f1", "other"
			if gone {
				want, who = "b1", "you"
			}
			if s := b.snap(); val(s.ActiveProfileID) != want || b.controls() != who {
				t.Errorf("signed out %v: %s, %v is up and Bob sees %q", gone, say(s), val(s.ActiveProfileID), b.controls())
			}
		})
	}
}

// Only the people who may see it are told, and everybody is told at once.
func TestTheChangeOfTheOwnerIsAnEvent(t *testing.T) {
	in(t, func(w *world) {
		_, b, _ := w.two(nil)
		seen := []string{}
		for _, ev := range b.events("connection.state") {
			var s struct {
				ControlledBy string `json:"controlledBy"`
			}
			_ = json.Unmarshal(ev, &s)
			seen = append(seen, s.ControlledBy)
		}
		if got := slices.Compact(seen); len(got) == 0 || got[len(got)-1] != "other" || slices.Contains(got, "you") {
			t.Errorf("Bob was told %q", got)
		}
	})
}
