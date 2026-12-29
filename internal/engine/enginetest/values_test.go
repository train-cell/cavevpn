//go:build !windows

package enginetest

import (
	"context"
	"encoding/json"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// stored is everything a person can read that has to survive a restart.
func (a *app) stored() map[string]string {
	a.w.t.Helper()
	out := map[string]string{}
	keep := func(name string, v any) {
		b, _ := json.Marshal(v)
		out[name] = string(b)
	}
	for _, cmd := range []string{"exits.list", "exceptions.list", "personalRules.list", "profiles.list"} {
		for _, it := range a.ask(cmd, set{})["items"].([]any) {
			m := it.(map[string]any)
			for _, k := range []string{"health", "lastCheckedAt", "rttMs", "rank", "rankReason"} {
				delete(m, k) // measured since the start
			}
			id := ""
			for _, k := range []string{"exitId", "id", "profileId"} {
				if s, ok := m[k].(string); ok && id == "" {
					id = s
				}
			}
			keep(cmd+" "+id, m)
		}
	}
	for _, c := range a.ask("filters.list", set{})["categories"].([]any) {
		m := c.(map[string]any)
		keep("filters.list "+m["category"].(string), m["enabled"])
	}
	keep("preferences", a.ask("service.status", set{})["preferences"])
	return out
}

func differences(before, after map[string]string) (out []string) {
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if before[k] != after[k] {
			out = append(out, k+"\n  was "+before[k]+"\n  is  "+orElse(after[k], "gone"))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[k]; !ok {
			out = append(out, k+" is new: "+after[k])
		}
	}
	return out
}

// Every change of a setting, tried in four ways: refused because the disk is
// full, refused because somebody else changed something in the meantime, wrong in
// itself, and accepted. Only the last one may change anything, and what it
// changes has to be the same after a restart.
func TestOnlyWhatIsStoredIsInUse(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		a.until("OFF") // while the service still starts, another provider is refused as busy
		x := a.addExit("Athens", athens)
		y := a.addExit("Berlin", berlin)
		a.addProfile("p1", set{"preferredExitId": x, "allowedExitIds": []string{x, y}, "autoConnect": set{"onLogin": false, "onUntrustedWifi": false, "trustedNetworkIds": []string{"net-a", "net-b"}, "onlyOnAcPower": false}})
		a.addProfile("p2", set{"preferredExitId": y, "allowedExitIds": []string{y}})
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service, "localModelUrl": "http://127.0.0.1:1001", "localModelName": "small", "resolverId": "quad9-secured", "homeLocationId": "place-a"})
		exc := a.ask("exceptions.add", set{"domain": "one.example.com", "includeSubdomains": false, "categories": []string{"ads", "trackers"}, "minutes": 600})["id"]
		rule := a.ask("personalRules.add", set{"domain": "two.example.com", "includeSubdomains": false})["id"]
		saved := func(id string, change set) set {
			for _, it := range a.ask("profiles.list", set{})["items"].([]any) {
				if m := it.(map[string]any); m["profileId"] == id {
					maps.Copy(m, change)
					return set{"profile": m}
				}
			}
			t.Fatalf("no profile %s", id)
			return nil
		}
		type step struct {
			cmd   string
			good  func() set
			wrong set
		}
		fixed := func(s set) func() set { return func() set { return s } }
		for _, s := range []step{
			{"favorites.set", fixed(set{"exitId": x, "favorite": true}), set{"exitId": "nobody", "favorite": true}},
			{"exits.save", fixed(set{"replaceExitId": x, "label": "Kavala", "locationId": "place-k", "locationKind": "declared", "costNote": "five a month"}), set{"replaceExitId": x, "label": "  ", "locationId": nil, "locationKind": "unknown", "costNote": nil}},
			{"profiles.save", func() set {
				return saved("p1", set{"allowedExitIds": []string{y}, "preferredExitId": y, "displayName": "other", "lanAccess": true})
			}, set{"profile": profile("p1", set{"allowedExitIds": []string{"nobody"}, "revision": 1})}},
			{"profiles.save", func() set {
				return saved("p2", set{"autoConnect": set{"onLogin": false, "onUntrustedWifi": false, "trustedNetworkIds": []string{"net-c"}, "onlyOnAcPower": true}})
			}, nil},
			{"profiles.clone", fixed(set{"profileId": "p1", "displayName": "copy"}), set{"profileId": "p1", "displayName": " "}},
			{"filters.setCategory", fixed(set{"category": "ads", "enabled": false}), nil},
			{"resolver.setUpstream", fixed(set{"resolverId": "mullvad-dns"}), set{"resolverId": "nobody"}},
			{"preferences.patch", fixed(set{"exitIpVerifierUrl": "https://b.example/", "homeLocationId": "place-b"}), set{"exitIpVerifierUrl": "http://b.example/", "homeLocationId": "place-c"}},
			{"preferences.patch", fixed(set{"localModelUrl": "http://127.0.0.1:1002", "localModelName": "large", "theme": "dark"}), set{"localModelUrl": "https://b.example/", "theme": "light"}},
			{"preferences.patch", fixed(set{"resolverId": "quad9-secured"}), set{"resolverId": "nobody", "language": "el"}},
			{"exceptions.add", fixed(set{"domain": "three.example.com", "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 700}), set{"domain": "com", "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 5}},
			{"exceptions.remove", fixed(set{"id": exc}), set{"id": "nobody"}},
			{"personalRules.add", fixed(set{"domain": "four.example.com", "includeSubdomains": true}), set{"domain": "two.example.com", "includeSubdomains": false}},
			{"personalRules.remove", fixed(set{"id": rule}), set{"id": "nobody"}},
			{"exits.remove", fixed(set{"exitId": y, "dryRun": true}), set{"exitId": "nobody"}},
			{"exits.remove", fixed(set{"exitId": y}), nil},
			{"profiles.remove", fixed(set{"profileId": "p2"}), set{"profileId": "nobody"}},
		} {
			good := s.good()
			b, _ := json.Marshal(good)
			name := s.cmd + " " + string(b)
			before := a.stored()
			same := func(how string) {
				t.Helper()
				if d := differences(before, a.stored()); d != nil {
					t.Errorf("%s changed something although it %s:\n%s", name, how, strings.Join(d, "\n"))
				}
			}
			dry := good["dryRun"] == true
			if !dry {
				free := w.full()
				f := a.try(s.cmd, good)
				free()
				if f.Error == nil {
					t.Errorf("%s worked on a full disk", name)
				}
				same("could not be stored")
				old := int64(0)
				a.rev = &old
				if f := a.try(s.cmd, good); f.Error == nil {
					t.Errorf("%s worked on top of something else", name)
				}
				a.rev = nil
				same("was too late")
			}
			if s.wrong != nil {
				if f := a.try(s.cmd, s.wrong); f.Error == nil {
					t.Errorf("%s accepted %v", s.cmd, s.wrong)
				}
				same("was refused")
			}
			a.ask(s.cmd, good)
			after := a.stored()
			if d := differences(before, after); (d == nil) != dry {
				t.Errorf("%s changed %v", name, d)
			}
			w.restart()
			a = w.app(ann)
			if d := differences(after, a.stored()); d != nil {
				t.Errorf("after %s and a restart:\n%s", name, strings.Join(d, "\n"))
			}
		}
	})
}

// An exit is measured while the person accepts its address, and both end at the
// same moment. Neither may undo the other.
func TestMeasuredWhileItIsAccepted(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.wronged()
		w.says("", errSilent)
		a.op(a.ask("connection.disconnect", set{}))
		w.mu.Lock()
		w.handshake = func(context.Context, netip.AddrPort) (time.Duration, error) { return 7 * time.Millisecond, nil }
		w.mu.Unlock()
		w.secrets.mu.Lock()
		w.secrets.slow = 200 * time.Millisecond // as long as three samples
		w.secrets.mu.Unlock()
		op := a.ask("exits.measure", set{"exitIds": []string{x}})
		a.ask("exits.confirmIp", set{"exitId": x})
		a.wantOp(a.op(op), "ok", "")
		for _, it := range a.ask("exits.list", set{})["items"].([]any) {
			if m := it.(map[string]any); m["exitId"] == x && (m["rttMs"] != 7.0 || m["exitIpStatus"] != "verified") {
				t.Errorf("one of the two was lost: %v", m)
			}
		}
	})
}
