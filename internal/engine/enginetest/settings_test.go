package enginetest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	lists "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/resolver"
)

func TestStrangersAreTurnedAway(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app("4242")
		_, err := a.c.Do(context.Background(), contracts.Envelope{Command: "core.snapshot"})
		if err == nil {
			t.Error("a stranger got an answer")
		}
		// Right after the start the agent may still be looking at what was left.
		if s := w.app("0").snap().State; s != "OFF" && s != "RECOVERING" {
			t.Errorf("the administrator is told %q", s)
		}
	})
}

func TestPeopleSeeOnlyWhatIsTheirs(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		b := w.app(bob)
		for _, l := range []string{"exits.list", "profiles.list"} {
			if n := len(b.ask(l, set{})["items"].([]any)); n != 0 {
				t.Errorf("%s shows %d things of somebody else", l, n)
			}
		}
		b.refused("connection.connect", set{"profileId": "p1"}, "NOT_FOUND")
		b.refused("exits.remove", set{"exitId": x}, "NOT_FOUND")
		b.refused("exits.save", set{"replaceExitId": x, "label": "mine", "locationId": nil, "locationKind": "unknown", "costNote": nil}, "NOT_FOUND")
		b.refused("profiles.save", set{"profile": profile("p1", set{"revision": 1})}, "NOT_FOUND")
		b.refused("profiles.save", set{"profile": profile("p9", set{"allowedExitIds": []string{x}})}, "NOT_FOUND")
		// A file somebody else opened.
		d := a.ask("exits.inspect", set{"format": "wireguard", "content": wg(berlin, "")})
		b.refused("exits.save", set{"handle": d["handle"], "label": "x", "locationId": nil, "locationKind": "unknown", "costNote": nil}, "NOT_FOUND")
	})
}

func TestSameKeySameAnswer(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		base := a.snap().Revision
		fav := set{"exitId": x, "favorite": true}
		one := a.send("favorites.set", fav, "the-same-key-1", &base)
		two := a.send("favorites.set", fav, "the-same-key-1", &base)
		if one.Error != nil || string(one.Result) != string(two.Result) || a.snap().Revision != base+1 {
			t.Errorf("%s and %s, revision %d", one.Result, two.Result, a.snap().Revision)
		}
		if f := a.send("favorites.set", set{"exitId": x, "favorite": false}, "the-same-key-1", &base); f.Error == nil || f.Error.ReasonCode != "CONFLICT" {
			t.Errorf("another request with the same key: %+v", f)
		}
		w.restart()
		a = w.app(ann)
		if f := a.send("favorites.set", fav, "the-same-key-1", &base); string(f.Result) != string(one.Result) || a.snap().Revision != base+1 {
			t.Errorf("after a restart: %+v", f)
		}
		// Somebody else may use the same key for something else.
		b := w.app(bob)
		now := b.snap().Revision
		if f := b.send("preferences.patch", set{"theme": "dark"}, "the-same-key-1", &now); f.Error != nil {
			t.Errorf("%+v", f.Error)
		}
		if f := a.send("favorites.set", fav, "another-key-12", &base); f.Error == nil || f.Error.ReasonCode != "STALE_REVISION" {
			t.Errorf("an old picture was accepted: %+v", f)
		}
	})
}

// The answer to a request gets lost. Asking again does not do it twice.
func TestLostAnswer(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		base := a.snap().Revision
		ctx, cancel := context.WithCancel(context.Background())
		b, _ := json.Marshal(set{"profileId": "p1"})
		w.os.hook(func(context.Context, string) error { cancel(); return nil })
		_, _ = a.c.Do(ctx, contracts.Envelope{Command: "connection.connect", Payload: b, IdempotencyKey: "lost-answer-1", ExpectedRevision: &base})
		a.c.Close()
		a = w.app(ann)
		f := a.send("connection.connect", set{"profileId": "p1"}, "lost-answer-1", &base)
		if f.Error != nil {
			t.Fatalf("%+v", f.Error)
		}
		var m map[string]any
		_ = json.Unmarshal(f.Result, &m)
		a.wantOp(a.op(m), "ok", "")
		if n := w.os.count("Prepare"); n != 1 {
			t.Errorf("%d attempts", n)
		}
	})
}

// A slow answer does not keep the app waiting, and the same key finds it later.
// The change reaches the computer, but its answer does not reach the app. Asking
// again finds the same change, and it is made once.
func TestLostAnswerOfAChange(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		tunnels := w.os.count("Activate")
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"revision": 1, "failureMode": "strict"})})
		base := a.snap().Revision
		payload := set{"changeId": pv["changeId"], "draftHash": pv["draftHash"]}
		ctx, cancel := context.WithCancel(context.Background())
		w.os.hook(func(context.Context, string) error { cancel(); return nil })
		b, _ := json.Marshal(payload)
		_, _ = a.c.Do(ctx, contracts.Envelope{Command: "policy.apply", Payload: b, IdempotencyKey: "lost-change-1", ExpectedRevision: &base})
		a.c.Close()

		a = w.app(ann)
		s := a.snap()
		if s.Operation == nil || s.Operation.Type != "policy-apply" || s.PendingConfirmation == nil && s.Operation.Result != "pending" {
			t.Errorf("the new window does not see the change: %+v", s.Operation)
		}
		f := a.send("policy.apply", payload, "lost-change-1", &base)
		if f.Error != nil {
			t.Fatalf("%+v", f.Error)
		}
		var again map[string]any
		_ = json.Unmarshal(f.Result, &again)
		if o := a.op(again); o.OperationID != s.Operation.OperationID {
			t.Errorf("a second change: %s and %s", s.Operation.OperationID, o.OperationID)
		} else {
			a.wantOp(o, "ok", "")
		}
		a.ask("policy.confirm", set{"changeId": pv["changeId"]})
		a.until("EXIT_ACTIVE")
		for _, p := range a.ask("profiles.list", set{})["items"].([]any) {
			if p := p.(map[string]any); p["failureMode"] != "strict" || p["revision"] != 2.0 {
				t.Errorf("the profile is %v", p)
			}
		}
		if n := w.os.count("Activate"); n > tunnels+1 {
			t.Errorf("the tunnel was made %d times for one change", n-tunnels)
		}
	})
}

func TestSlowSystem(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.os.hook(func(context.Context, string) error { time.Sleep(3 * time.Second); return nil })
		begin := time.Now()
		a.refused("recovery.inspect", set{}, "TIMEOUT")
		if took := time.Since(begin); took >= 2*time.Second {
			t.Errorf("it took %v", took)
		}
		if s := a.snap(); s.State != "OFF" {
			t.Errorf("state %s", s.State)
		}
	})
}

func TestFullDisk(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		a = w.limitDisk()
		a.until("EXIT_ACTIVE")
		// Fill it with rules until nothing more fits.
		for i := 0; ; i++ {
			f := a.try("personalRules.add", set{"domain": strings.Repeat("a", 50) + "." + strings.Repeat("b", 50) + "." + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676)) + ".example", "includeSubdomains": true})
			if f.Error != nil {
				if f.Error.ReasonCode != "STORAGE_FULL" {
					t.Fatalf("%+v", f.Error)
				}
				break
			}
			if i > 3000 {
				t.Fatal("the disk does not get full")
			}
		}
		for on := true; a.try("favorites.set", set{"exitId": x, "favorite": on}).Error == nil; on = !on {
		}
		rev := a.snap().Revision
		a.refused("favorites.set", set{"exitId": x, "favorite": true}, "STORAGE_FULL")
		if s := a.snap(); s.State != "EXIT_ACTIVE" || s.Revision != rev {
			t.Errorf("%s at revision %d", s.State, s.Revision)
		}
		if st := a.ask("service.status", set{})["service"].(map[string]any); st["storage"] != "full" {
			t.Errorf("status %v", st)
		}
		// Getting the network back works all the same.
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		a.until("OFF")
		if w.os.now() != "open" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

func TestLockedSecretStore(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		d := a.ask("exits.inspect", set{"format": "wireguard", "content": wg(berlin, "")})
		n := w.secrets.len()
		w.secrets.mu.Lock()
		w.secrets.state = "locked"
		w.secrets.mu.Unlock()
		save := set{"handle": d["handle"], "label": "Berlin", "locationId": nil, "locationKind": "unknown", "costNote": nil}
		a.refused("exits.save", save, "PERMISSION_DENIED", "SECRET_STORE_LOCKED")
		a.refused("exits.deviceKey", set{}, "PERMISSION_DENIED")
		a.wantOp(a.connect("p1"), "error", "SECRET_STORE_LOCKED")
		a.until("OFF SECRET_STORE_LOCKED")
		if w.secrets.len() != n || w.os.count("Prepare") != 0 {
			t.Error("something happened without the store")
		}
		w.secrets.mu.Lock()
		w.secrets.state = "ready"
		w.secrets.mu.Unlock()
		a.ask("exits.save", save) // the file is still there
		a.wantOp(a.connect("p1"), "ok", "")
	})
}

func TestImportLeavesNoSecretsBehind(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		file := wg("vpn.secret-host.example:51820", "")
		private := strings.Fields(strings.SplitAfter(file, "PrivateKey = ")[1])[0]
		raw, _ := base64.StdEncoding.DecodeString(private)
		d := a.ask("exits.inspect", set{"format": "wireguard", "content": file})
		b, _ := json.Marshal(d)
		for _, s := range []string{private, "secret-host"} {
			if strings.Contains(string(b), s) {
				t.Errorf("the draft shows %s", s)
			}
		}
		save := set{"handle": d["handle"], "label": "Two", "locationId": nil, "locationKind": "unknown", "costNote": nil}
		x := a.ask("exits.save", save)
		a.refused("exits.save", save, "NOT_FOUND", "DRAFT_EXPIRED") // it works once
		w.nowhere(private, string(raw), "secret-host", athens)

		// The process ended between storing the key and storing the exit.
		orphan, err := w.secrets.Put(context.Background(), "exit", append([]byte("CVE1x"), "left over"...))
		foreign, _ := w.secrets.Put(context.Background(), "gateway", []byte("not ours"))
		if err != nil {
			t.Fatal(err)
		}
		w.restart()
		a = w.app(ann)
		a.until("OFF")
		time.Sleep(time.Second)
		if _, err := w.secrets.Get(context.Background(), orphan); err == nil {
			t.Error("the orphan is still there")
		}
		if _, err := w.secrets.Get(context.Background(), foreign); err != nil {
			t.Error("a secret of a module was deleted")
		}
		n := w.secrets.len()
		if r := a.ask("exits.remove", set{"exitId": x["exitId"], "dryRun": true}); r["removed"] != false || w.secrets.len() != n {
			t.Errorf("%v", r)
		}
		a.ask("exits.remove", set{"exitId": x["exitId"]})
		if w.secrets.len() != n-1 {
			t.Error("the key of a removed exit is still there")
		}
	})
}

func TestDraftsExpire(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		file, keys := wg(berlin, ""), w.secrets.len()
		d := a.ask("exits.inspect", set{"format": "wireguard", "content": file})
		// Whoever looks at a file and leaves it at that leaves no trace.
		if n := len(a.ask("exits.list", set{})["items"].([]any)); n != 1 || w.secrets.len() != keys {
			t.Errorf("%d exits and %d keys after a look at a file", n, w.secrets.len())
		}
		w.nowhere(strings.Fields(strings.SplitAfter(file, "PrivateKey = ")[1])[0], berlin)
		time.Sleep(11 * time.Minute)
		a.refused("exits.save", set{"handle": d["handle"], "label": "x", "locationId": nil, "locationKind": "unknown", "costNote": nil}, "NOT_FOUND", "DRAFT_EXPIRED")
	})
}

func TestBadFiles(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		n, rev := w.secrets.len(), a.snap().Revision
		for name, file := range map[string]string{
			"hook": strings.Replace(wg(berlin, ""), "[Peer]", "PostUp = touch /tmp/x\n[Peer]", 1), "cut": wg(berlin, "")[:60], "empty": "", "words": "hello there",
		} {
			d := a.ask("exits.inspect", set{"format": "wireguard", "content": file + " "})
			if len(d["problems"].([]any)) == 0 {
				t.Errorf("%s: no problem found", name)
			}
			a.refused("exits.save", set{"handle": d["handle"], "label": "x", "locationId": nil, "locationKind": "unknown", "costNote": nil}, "NOT_FOUND")
		}
		if w.secrets.len() != n || a.snap().Revision != rev {
			t.Error("a bad file left something")
		}
	})
}

func TestNamesOfExits(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		y := a.addExit("Athens", berlin)
		labels := map[string]string{}
		for _, i := range a.ask("exits.list", set{})["items"].([]any) {
			m := i.(map[string]any)
			labels[m["exitId"].(string)] = m["label"].(string)
		}
		if labels[x] != "Athens" || labels[y] == "Athens" || !strings.HasPrefix(labels[y], "Athens") {
			t.Errorf("labels %v", labels)
		}
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1", "exitId": y})), "ok", "")
		if a.snap(); *a.snap().ActiveExitID != y {
			t.Error("the wrong one of two with a similar name")
		}
		// An exit that somebody deleted in another window.
		a.op(a.ask("connection.disconnect", set{}))
		old := a.snap().Revision
		w.app(ann).ask("exits.remove", set{"exitId": y})
		a.rev = &old
		a.refused("connection.connect", set{"profileId": "p1", "exitId": y}, "STALE_REVISION")
		a.rev = nil
		a.refused("connection.connect", set{"profileId": "p1", "exitId": y}, "NOT_FOUND")
	})
}

func TestNoSilentReplacementOfAnExit(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		d := a.ask("exits.inspect", set{"format": "wireguard", "content": strings.Replace(wg(berlin, ""), "DNS = 10.7.0.1\n", "", 1)})
		y := a.ask("exits.save", set{"handle": d["handle"], "label": "No names", "locationId": nil, "locationKind": "unknown", "costNote": nil})["exitId"].(string)
		a.addProfile("p2", set{"preferredExitId": y})
		a.refused("connection.connect", set{"profileId": "p2"}, "NO_SAFE_EXIT", "no-dns")
		a.addProfile("p3", set{"allowedExitIds": []string{y}})
		a.refused("connection.connect", set{"profileId": "p3"}, "NO_SAFE_EXIT", "no-dns")

		// The one place somebody pointed at does not have what a strict profile
		// needs. They hear what is missing, and no other place is used instead.
		a.addProfile("p4", set{"failureMode": "strict"})
		a.refused("connection.connect", set{"profileId": "p4", "exitId": y}, "NO_SAFE_EXIT", "no-dns")
		if a.until("OFF"); w.os.count("Prepare") != 0 {
			t.Error("something was changed")
		}
		a.wantOp(a.connect("p4"), "ok", "")
		a.refused("connection.switch", set{"exitId": y}, "NO_SAFE_EXIT", "no-dns")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID == y || s.RequestedExitID != nil || a.mode("p4") != "strict" {
			t.Errorf("exit %v, asked for %v, profile %s", *s.ActiveExitID, s.RequestedExitID, a.mode("p4"))
		}
	})
}

func TestProfilesThatContradictThemselves(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		for rule, change := range map[string]set{
			"STRICT_NEEDS_TUNNEL":        {"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter", "failureMode": "strict"},
			"DNS_DOES_NOT_FIT_ROUTE":     {"dnsPolicy": "gateway"},
			"GATEWAY_MISSING":            {"routingMode": "HOME_GATEWAY", "dnsPolicy": "gateway"},
			"COMBINED_IS_STRICT":         {"preset": "combined", "dnsPolicy": "local-filter"},
			"COMBINED_HAS_NO_LAN":        {"preset": "combined", "failureMode": "strict", "lanAccess": true, "dnsPolicy": "local-filter"},
			"GATEWAY_DOES_NOT_FIT_ROUTE": {"gatewayId": "g1"},
		} {
			a.refused("profiles.save", set{"profile": profile("bad", change)}, "PROFILE_UNSUPPORTED", rule)
		}
		a.refused("profiles.save", set{"profile": profile("p1", nil)}, "STALE_REVISION")
		a.refused("profiles.save", set{"profile": profile("p7", set{"managed": true})}, "POLICY_MANAGED")
		a.connect("p1")
		a.refused("profiles.save", set{"profile": profile("p1", set{"revision": 1, "lanAccess": true})}, "CONFLICT", "PROFILE_IN_USE")
		a.ask("profiles.save", set{"profile": profile("p1", set{"revision": 1, "displayName": "New name"})})
		c := a.ask("profiles.clone", set{"profileId": "p1", "displayName": "Copy"})
		a.ask("profiles.save", set{"profile": profile(c["profileId"].(string), set{"revision": 1, "preferredExitId": x})})
		if u := a.ask("exits.list", set{})["items"].([]any)[0].(map[string]any)["usedByProfileIds"].([]any); len(u) != 1 {
			t.Errorf("used by %v", u)
		}
		a.ask("profiles.remove", set{"profileId": c["profileId"]})
	})
}

// Of all combinations only those below can be saved. Nothing else is stored, not
// even in a weaker form.
func TestEveryCombinationOfAProfile(t *testing.T) {
	type combination struct {
		route, dns, failure, preset string
		lan, gateway                bool
	}
	both, all := []bool{false, true}, []string{"strict", "manual"}
	allowed := map[combination]bool{}
	add := func(route string, gateway bool, dns, failures, presets []string, lans []bool) {
		for _, d := range dns {
			for _, f := range failures {
				for _, p := range presets {
					for _, l := range lans {
						allowed[combination{route, d, f, p, l, gateway}] = true
					}
				}
			}
		}
	}
	plain := []string{"none", "movie"}
	add("LOCAL_FILTER", false, []string{"local-filter"}, []string{"manual"}, []string{"none"}, both)
	add("DIRECT", false, []string{"tunnel", "local-filter"}, all, plain, both)
	add("DIRECT", false, []string{"local-filter"}, []string{"strict"}, []string{"combined"}, []bool{false})
	add("HOME_GATEWAY", true, []string{"gateway"}, all, plain, both)
	add("GATEWAY_EXIT", true, []string{"gateway"}, all, plain, both)
	add("GATEWAY_EXIT", true, []string{"gateway"}, []string{"strict"}, []string{"combined"}, []bool{false})

	in(t, func(w *world) {
		a, _ := w.ready(nil)
		saved := 0
		for _, route := range []string{"LOCAL_FILTER", "DIRECT", "HOME_GATEWAY", "GATEWAY_EXIT"} {
			for _, dns := range []string{"gateway", "local-filter", "tunnel"} {
				for _, failure := range all {
					for _, preset := range []string{"none", "movie", "combined"} {
						for _, lan := range both {
							for _, gateway := range both {
								c := combination{route, dns, failure, preset, lan, gateway}
								change := set{"routingMode": route, "dnsPolicy": dns, "failureMode": failure, "preset": preset, "lanAccess": lan}
								if gateway {
									change["gatewayId"] = "home"
								}
								p := profile("tried", change)
								if !allowed[c] {
									a.refused("profiles.save", set{"profile": p}, "PROFILE_UNSUPPORTED")
									continue
								}
								got := a.ask("profiles.save", set{"profile": p})
								saved++
								for k, v := range change {
									if got[k] != v {
										t.Errorf("%+v: %s was saved as %v", c, k, got[k])
									}
								}
								a.ask("profiles.remove", set{"profileId": "tried"})
							}
						}
					}
				}
			}
		}
		if saved != len(allowed) || saved != 36 {
			t.Errorf("%d of %d were saved", saved, len(allowed))
		}
	})
}

func TestPages(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		for i := range 6 {
			a.addProfile("q"+string(rune('0'+i)), nil)
		}
		var got []string
		var cursor any
		for range 10 {
			r := a.ask("profiles.list", set{"cursor": cursor, "limit": 3})
			for _, p := range r["items"].([]any) {
				got = append(got, p.(map[string]any)["profileId"].(string))
			}
			if cursor = r["nextCursor"]; cursor == nil {
				break
			}
		}
		if len(got) != 7 || len(slices.Compact(slices.Sorted(slices.Values(got)))) != 7 {
			t.Errorf("pages %v", got)
		}
	})
}

// filtering is a running agent that answers names itself.
func (w *world) filtering() *app {
	w.t.Helper()
	a, _ := w.ready(set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
	a.refused("connection.connect", set{"profileId": "p1"}, "PROFILE_UNSUPPORTED", "dns-provider")
	a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
	a.wantOp(a.connect("p1"), "ok", "")
	s := a.until("LOCAL_FILTERS")
	if !slices.Equal(s.FiltersActive, []string{"trackers", "ads"}) && !slices.Equal(slices.Sorted(slices.Values(s.FiltersActive)), []string{"ads", "trackers"}) {
		w.t.Errorf("active filters %v", s.FiltersActive)
	}
	return a
}

func TestLocalFilters(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		if !w.dns.blocks("doubleclick.net") || w.dns.blocks("example.org") {
			t.Error("the lists are not in use")
		}
		// Local filters are not a VPN and never claim to stop traffic.
		if w.os.now() != "open" {
			t.Errorf("applications reach %q", w.os.now())
		}
		r := a.ask("filters.list", set{})
		for _, c := range r["categories"].([]any) {
			m := c.(map[string]any)
			if on := m["category"] == "ads" || m["category"] == "trackers" || m["category"] == "personal"; m["enabled"] != on {
				t.Errorf("category %v", m)
			}
		}
		if r["answeredBy"] != "local" || len(r["providers"].([]any)) != 3 {
			t.Errorf("%v", r)
		}
		a.refused("filters.setCategory", set{"category": "malware", "enabled": true}, "CONFLICT", "LIST_NEEDED")
		if c := a.ask("filters.setCategory", set{"category": "ads", "enabled": false}); c["enabled"] != false || w.dns.blocks("doubleclick.net") {
			t.Errorf("still on: %v", c)
		}
		a.ask("filters.setCategory", set{"category": "ads", "enabled": true})
		w.dns.set(func(d *fakeDNS) { d.rulesErr = errors.New("no") })
		a.refused("filters.setCategory", set{"category": "ads", "enabled": false}, "DNS_UNAVAILABLE")
		w.dns.set(func(d *fakeDNS) { d.rulesErr = nil })
		if !slices.Contains(a.snap().FiltersActive, "ads") {
			t.Error("a change that failed is shown")
		}
		w.restart()
		w.app(ann).until("LOCAL_FILTERS")
	})
}

func TestResolverTroubleIsTold(t *testing.T) {
	for err, want := range map[error]string{
		resolver.ErrMissing: "DNS_PROGRAM_MISSING", resolver.ErrUntrusted: "DNS_PROVIDER_UNTRUSTED",
	} {
		t.Run(want, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
				a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
				w.dns.set(func(d *fakeDNS) { d.startErr = err })
				a.wantOp(a.connect("p1"), "error", want)
				a.until("OFF " + want)
				if w.os.has("dns") || w.os.count("Prepare") != 1 {
					t.Error("the system points at a resolver that does not run")
				}
				if w.dns.now().reserved {
					t.Error("the port was not given back")
				}
			})
		})
	}
}

// The port is taken before anything on the system changes, so a connection that
// works is not touched when another program has it.
// While the agent goes on trying, the exact reason stands next to the general one.
func TestReasonOfTheProviderIsKeptWhileTrying(t *testing.T) {
	for err, want := range map[error]string{
		resolver.ErrValidation: "DNSSEC_FAILED", resolver.ErrUnreachable: "DNS_PROVIDER_UNREACHABLE",
	} {
		for _, change := range []set{{"routingMode": "LOCAL_FILTER"}, {"failureMode": "strict"}} {
			in(t, func(w *world) {
				change["dnsPolicy"] = "local-filter"
				a, _ := w.ready(change)
				a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
				w.dns.set(func(d *fakeDNS) { d.checkErr = err })
				a.ask("connection.connect", set{"profileId": "p1"})
				a.until("CONNECTING DNS_UNAVAILABLE")
				got := ""
				for _, e := range a.snap().Evidence {
					if e.Check == "dns" && e.ReasonCode != nil {
						got = e.Status + " " + *e.ReasonCode
					}
				}
				if got != "fail "+want {
					t.Errorf("%v: %q instead of %s", change, got, want)
				}
				w.dns.set(func(d *fakeDNS) { d.checkErr = nil })
				time.Sleep(10 * time.Second)
				if s := a.snap(); s.ReasonCode != nil || s.Checks.DNS != "pass" {
					t.Errorf("%v: afterwards %s, dns %s", change, say(s), s.Checks.DNS)
				}
			})
		}
	}
}

// What was found about one exit says nothing about the next one.
func TestNextExitStartsWithoutOldFindings(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		y := a.addExit("Berlin", berlin)
		failures := func() (out []string) {
			for _, e := range a.snap().Evidence {
				if e.Status == "fail" {
					out = append(out, e.Check)
				}
			}
			return out
		}
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		a.ask("connection.connect", set{"profileId": "p1", "exitId": x})
		a.until("CONNECTING NO_HANDSHAKE")
		if got := failures(); len(got) == 0 {
			t.Error("nothing is known about the first exit, so this proves nothing")
		}
		w.holdAt("Activate")
		a.ask("connection.connect", set{"profileId": "p1", "exitId": y})
		time.Sleep(time.Second)
		if s := a.snap(); s.RequestedExitID == nil || *s.RequestedExitID != y || len(failures()) != 0 {
			t.Errorf("%s: %v", say(s), failures())
		}
	})
}

func TestDNSPortInUse(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.addProfile("p2", set{"dnsPolicy": "local-filter"})
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		w.dns.set(func(d *fakeDNS) { d.portErr = resolver.ErrPortInUse })
		a.wantOp(a.connect("p2"), "error", "DNS_PORT_IN_USE")
		a.until("OFF DNS_PORT_IN_USE")
		if w.os.count("Prepare") != 0 {
			t.Error("the system was asked although the port is taken")
		}
		a.wantOp(a.connect("p1"), "ok", "")
		from := len(w.os.flows())
		a.wantOp(a.connect("p2"), "error", "DNS_PORT_IN_USE")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveProfileID != "p1" || len(w.os.flows()) != from {
			t.Errorf("the working connection was touched: %v", w.os.flows()[from:])
		}
		w.dns.set(func(d *fakeDNS) { d.portErr = nil })
		a.wantOp(a.connect("p2"), "ok", "")
		a.wantOp(a.connect("p1"), "ok", "")
		if w.dns.now().reserved {
			t.Error("the port was not given back")
		}
	})
}

func TestResolverStopsAndComesBack(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrNotRunning })
		w.dns.changed <- struct{}{}
		a.until("ERROR DNS_UNAVAILABLE")
		if len(w.os.c.DNS) == 0 {
			t.Error("names went to somebody else")
		}
		w.dns.set(func(d *fakeDNS) { d.checkErr = nil })
		w.dns.changed <- struct{}{}
		a.until("LOCAL_FILTERS")
	})
}

func TestAnotherProfileGetsAFreshResolver(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		a.addProfile("p2", set{"dnsPolicy": "local-filter"})
		n := w.dns.now().fresh
		a.wantOp(a.connect("p2"), "ok", "")
		a.until("EXIT_ACTIVE")
		if w.dns.now().fresh != n+1 {
			t.Error("the answers of the old profile are still there")
		}
	})
}

func TestChangeOfProvider(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		a.ask("resolver.setUpstream", set{"resolverId": "mullvad-dns"})
		time.Sleep(time.Second)
		a.until("LOCAL_FILTERS")
		if w.dns.now().provider != "mullvad-dns" {
			t.Errorf("provider %s", w.dns.now().provider)
		}
		// A provider that does not work is not kept.
		var once bool
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Prepare" && !once {
				once = true
				w.dns.set(func(d *fakeDNS) { d.startErr = resolver.ErrUntrusted })
			} else if step == "Prepare" {
				w.dns.set(func(d *fakeDNS) { d.startErr = nil })
			}
			return nil
		})
		a.ask("resolver.setUpstream", set{"resolverId": "cloudflare-1111"})
		time.Sleep(5 * time.Second)
		a.until("LOCAL_FILTERS")
		synctest.Wait()
		if r := a.ask("filters.list", set{}); w.dns.now().provider != "mullvad-dns" || r["resolverId"] != "mullvad-dns" {
			t.Errorf("provider %s, setting %v", w.dns.now().provider, r["resolverId"])
		}
	})
}

func TestExceptionsAndRulesOfOnesOwn(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		x := a.ask("exceptions.add", set{"domain": "https://doubleclick.net/page", "includeSubdomains": false, "categories": []string{"ads"}, "minutes": 5})
		if x["domain"] != "doubleclick.net" || w.dns.blocks("doubleclick.net") || !w.dns.blocks("www.doubleclick.net") {
			t.Errorf("exception %v", x)
		}
		e := a.ask("dns.explain", set{"name": "doubleclick.net"})
		if e["decision"] != "allowed" || e["exceptionId"] != x["id"] {
			t.Errorf("explained as %v", e)
		}
		time.Sleep(5*time.Minute + time.Second)
		if !w.dns.blocks("doubleclick.net") || len(a.ask("exceptions.list", set{})["items"].([]any)) != 0 {
			t.Error("the exception is not over")
		}
		if e := a.ask("dns.explain", set{"name": "DoubleClick.net."}); e["decision"] != "blocked" || e["category"] != "ads" || e["matchedRule"] == nil || e["listSource"] == nil {
			t.Errorf("explained as %v", e)
		}

		// Time that a sleeping computer spends counts as well.
		a.ask("exceptions.add", set{"domain": "doubleclick.net", "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 30})
		w.sleep(time.Hour)
		synctest.Wait() // the end of the exception is a new revision
		if n := len(a.ask("exceptions.list", set{})["items"].([]any)); n != 0 {
			t.Error("the exception outlived the sleep")
		}

		r := a.ask("personalRules.add", set{"domain": "news.example", "includeSubdomains": true})
		if !w.dns.blocks("www.news.example") {
			t.Error("the rule does nothing")
		}
		a.refused("personalRules.add", set{"domain": "news.example", "includeSubdomains": true}, "CONFLICT", "ALREADY_THERE")
		a.refused("personalRules.add", set{"domain": "com", "includeSubdomains": true}, "INVALID_REQUEST")
		a.refused("exceptions.add", set{"domain": "co.uk", "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 5}, "INVALID_REQUEST")
		w.restart()
		a = w.app(ann)
		a.until("LOCAL_FILTERS")
		if !w.dns.blocks("www.news.example") {
			t.Error("the rule is gone after a restart")
		}
		a.ask("personalRules.remove", set{"id": r["id"]})
		if w.dns.blocks("www.news.example") {
			t.Error("the rule is still active")
		}
	})
}

// Weeks go by and nobody presses "Update". The person is told, and neither the
// filters nor the connection look any different. Nothing is downloaded.
func TestOldListIsNoFault(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		w.serve("malware", "old.example\n")
		update := func() {
			t.Helper()
			a.wantOp(a.op(a.ask("filters.update", set{"category": "malware", "sourceId": "hagezi-tif-medium"})), "ok", "")
		}
		update()
		a.ask("filters.setCategory", set{"category": "malware", "enabled": true})
		list := func() map[string]any {
			t.Helper()
			return a.ask("filters.list", set{})["categories"].([]any)[3].(map[string]any)
		}
		fresh, before := list(), a.snap()
		if _, old := fresh["oldSince"]; old || fresh["listState"] != "downloaded" {
			t.Fatalf("%v", fresh)
		}
		serve := w.download
		asked := 0
		w.download = func(s filters.Source, etag string) (*filters.List, error) { asked++; return serve(s, etag) }
		time.Sleep(8 * 24 * time.Hour)
		a.until("LOCAL_FILTERS")
		old := list()
		if old["oldSince"] == nil {
			t.Error("nobody says that the list is old")
		}
		delete(old, "oldSince")
		if !reflect.DeepEqual(old, fresh) {
			t.Errorf("%v became %v", fresh, old)
		}
		if s := a.snap(); s.State != before.State || s.ReasonCode != nil || !slices.Equal(s.FiltersActive, before.FiltersActive) {
			t.Errorf("the state is %s %v with %v", s.State, s.ReasonCode, s.FiltersActive)
		}
		if asked != 0 || !w.dns.blocks("old.example") {
			t.Errorf("%d downloads without the person", asked)
		}
		update()
		if x := list(); x["oldSince"] != nil || asked != 1 {
			t.Errorf("after an update: %v", x)
		}
	})
}

// An exception for ads does not open a name that is blocked as dangerous.
func TestExceptionDoesNotCoverMalware(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		w.serve("malware", "doubleclick.net\n")
		a.wantOp(a.op(a.ask("filters.update", set{"category": "malware", "sourceId": "hagezi-tif-medium"})), "ok", "")
		a.ask("filters.setCategory", set{"category": "malware", "enabled": true})
		x := a.ask("exceptions.add", set{"domain": "doubleclick.net", "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 5})
		e := a.ask("dns.explain", set{"name": "doubleclick.net"})
		if !w.dns.blocks("doubleclick.net") || e["decision"] != "blocked" || e["category"] != "malware" || e["exceptionId"] != x["id"] || !slices.Contains(e["reasonCodes"].([]any), any("EXCEPTION_DOES_NOT_COVER_CATEGORY")) {
			t.Errorf("explained as %v", e)
		}
	})
}

// serve makes the download of a category work.
func (w *world) serve(category, text string) {
	w.download = func(s filters.Source, _ string) (*filters.List, error) {
		var b dns.Builder
		n := 0
		for _, name := range strings.Fields(text) {
			b.Add(name, true)
			n++
		}
		if s.Category != category || n == 0 {
			return nil, &filters.Error{Reason: filters.ReasonBroken}
		}
		return &filters.List{Index: b.Build(), Entries: s.Approx, Hash: "h" + text, Version: "v1"}, nil
	}
}

func (a *app) category(name string) map[string]any {
	a.w.t.Helper()
	for _, c := range a.ask("filters.list", set{})["categories"].([]any) {
		if c := c.(map[string]any); c["category"] == name {
			return c
		}
	}
	a.w.t.Fatalf("no category %s", name)
	return nil
}

// A new computer that was never online has the lists of the package, with their
// date. A category without a list says so and stays off.
func TestFirstStartWithoutInternet(t *testing.T) {
	in(t, func(w *world) {
		w.lists = fstest.MapFS{}
		if err := fs.WalkDir(lists.Files, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.HasSuffix(p, "trackers.txt") {
				b, _ := fs.ReadFile(lists.Files, p)
				w.lists.(fstest.MapFS)[p] = &fstest.MapFile{Data: b}
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		a, _ := w.ready(set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
		c := a.category("ads")
		if _, err := time.Parse("2006.01.02", c["version"].(string)); err != nil || c["listState"] != "bundled" || c["enabled"] != true || c["license"] == nil || c["hash"] == nil {
			t.Errorf("the list of the package: %v", c)
		}
		for _, name := range []string{"trackers", "phishing", "malware"} {
			if c := a.category(name); c["enabled"] != false || c["listState"] == "bundled" || len(c["availableSources"].([]any)) == 0 {
				t.Errorf("%s: %v", name, c)
			}
			a.refused("filters.setCategory", set{"category": name, "enabled": true}, "CONFLICT", "LIST_NEEDED")
		}
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.wantOp(a.connect("p1"), "ok", "")
		if s := a.until("LOCAL_FILTERS"); !slices.Equal(s.FiltersActive, []string{"ads"}) {
			t.Errorf("active %v", s.FiltersActive)
		}
	})
}

func TestListUpdates(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		up := set{"category": "ads", "sourceId": "hagezi-light"}
		a.wantOp(a.op(a.ask("filters.update", up)), "error", "LIST_UNREACHABLE")
		if !w.dns.blocks("doubleclick.net") {
			t.Error("the old list is gone")
		}
		if n := len(w.dirs("lists")); n != 0 {
			t.Errorf("%d files of a failed download", n)
		}
		for _, why := range []string{filters.ReasonBroken, filters.ReasonIncomplete, filters.ReasonChecksum, filters.ReasonUntrusted} {
			w.download = func(filters.Source, string) (*filters.List, error) { return nil, &filters.Error{Reason: why} }
			a.wantOp(a.op(a.ask("filters.update", up)), "error", why)
			c := a.category("ads")
			if !w.dns.blocks("doubleclick.net") || c["enabled"] != true || c["listState"] != "bundled" || c["reasonCode"] != why {
				t.Errorf("after %s: %v", why, c)
			}
		}
		w.serve("ads", "fresh-ads.example")
		a.wantOp(a.op(a.ask("filters.update", up)), "ok", "")
		if c := a.category("ads"); c["listState"] != "downloaded" || c["reasonCode"] != nil {
			t.Errorf("after the good one: %v", c)
		}
		if !w.dns.blocks("fresh-ads.example") || w.dns.blocks("doubleclick.net") {
			t.Error("the new list is not in use")
		}
		w.serve("ads", "")
		a.wantOp(a.op(a.ask("filters.update", up)), "error", "LIST_BROKEN")
		w.restart()
		a = w.app(ann)
		a.until("LOCAL_FILTERS")
		if !w.dns.blocks("fresh-ads.example") {
			t.Error("the last good list is not in use after a restart")
		}
		a.refused("filters.update", set{"category": "ads", "sourceId": "nobody"}, "NOT_FOUND")
	})
}

func TestDisconnectAndKeepTheFilters(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		a.refused("connection.disconnect", set{"keepFilters": true}, "PROFILE_UNSUPPORTED", "dns-provider")
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.wantOp(a.op(a.ask("connection.disconnect", set{"keepFilters": true})), "ok", "")
		a.until("LOCAL_FILTERS")
		if w.os.has("tunnel") || w.os.has("route") {
			t.Error("the tunnel is still there")
		}
	})
}

func TestPreferences(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		p := a.ask("preferences.patch", set{"theme": "dark", "exitIpVerifierUrl": service})
		if p["theme"] != "dark" || p["language"] != "system" {
			t.Errorf("%v", p)
		}
		p = a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
		if p["theme"] != "dark" || p["exitIpVerifierUrl"] != nil {
			t.Errorf("%v", p)
		}
		a.refused("preferences.patch", set{"exitIpVerifierUrl": "http://ip.example.org"}, "INVALID_REQUEST")
		a.refused("preferences.patch", set{"localModelUrl": "http://192.168.1.5:11434"}, "INVALID_REQUEST")
		a.refused("preferences.patch", set{"localModelName": "a b"}, "INVALID_REQUEST")
		a.refused("resolver.setUpstream", set{"resolverId": "nobody"}, "NOT_FOUND")
		if n := len(a.events("preferences.changed")); n != 2 {
			t.Errorf("%d events", n)
		}
	})
}

func TestWhichResolverRuns(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		for want, p := range map[string]resolver.Program{
			`{"origin":"bundled","state":"ready","version":"1.26.3"}`: {State: resolver.ProgramReady, Bundled: true, Version: "1.26.3"},
			`{"origin":"system","state":"ready","version":"1.19.2"}`:  {State: resolver.ProgramReady, Version: "1.19.2"},
			`{"origin":"bundled","state":"checking","version":null}`:  {State: resolver.ProgramChecking, Bundled: true},
			`{"origin":"system","state":"broken","version":null}`:     {State: resolver.ProgramBroken},
			`null`: {State: resolver.ProgramMissing},
		} {
			w.dns.set(func(d *fakeDNS) { d.program = p })
			if got, _ := json.Marshal(a.ask("service.status", set{})["service"].(map[string]any)["resolverProgram"]); string(got) != want {
				t.Errorf("got %s instead of %s", got, want)
			}
		}
	})
}

// The system can allow local filters while nothing is there that answers names, as
// after an installation on macOS or Windows.
func TestLocalFiltersNeedTheirProgram(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		local := func() map[string]any {
			for _, it := range a.ask("capabilities.get", set{})["items"].([]any) {
				if it := it.(map[string]any); it["name"] == "local-filters" {
					return it
				} else if it["supported"] != true {
					t.Errorf("%v has nothing to do with it", it)
				}
			}
			t.Fatal("not named at all")
			return nil
		}
		for state, there := range map[string]bool{resolver.ProgramReady: true, resolver.ProgramChecking: true, resolver.ProgramMissing: false} {
			w.dns.set(func(d *fakeDNS) { d.program = resolver.Program{State: state} })
			it := local()
			if it["supported"] != there || (it["reasonCode"] == "DNS_PROGRAM_MISSING") == there {
				t.Errorf("%s: %v", state, it)
			}
		}
		// What the system lacks comes first. Installing the program would not help.
		why := "MISSING_REQUIREMENT"
		w.os.mu.Lock()
		w.os.caps["local-filters"] = contracts.CapabilitiesItemsItem{Name: "local-filters", Requirements: []string{"systemd-resolved"}, ReasonCode: &why}
		w.os.mu.Unlock()
		w.dns.set(func(d *fakeDNS) { d.program = resolver.Program{State: resolver.ProgramMissing} })
		if it := local(); it["reasonCode"] != why || !reflect.DeepEqual(it["requirements"], []any{"systemd-resolved"}) {
			t.Errorf("%v", it)
		}
	})
}

// What a person removes is in no copy and in no remembered reply either.
func TestRemovedThingsAreInNoFile(t *testing.T) {
	const mark = "canary-5c02e7"
	first := func(a *app, list string) any {
		return a.ask(list, set{})["items"].([]any)[0].(map[string]any)["id"]
	}
	for name, c := range map[string]struct{ add, remove func(a *app) }{
		"an exit": {
			func(a *app) { a.addExit(mark, "203.0.113.2:51820") },
			func(a *app) {
				for _, x := range a.ask("exits.list", set{})["items"].([]any) {
					if x := x.(map[string]any); x["label"] == mark {
						a.ask("exits.remove", set{"exitId": x["exitId"]})
					}
				}
			}},
		"a name of one's own": {
			func(a *app) {
				a.ask("personalRules.add", set{"domain": mark + ".example", "includeSubdomains": true})
			},
			func(a *app) { a.ask("personalRules.remove", set{"id": first(a, "personalRules.list")}) }},
		"an exception": {
			func(a *app) {
				a.ask("exceptions.add", set{"domain": mark + ".example", "includeSubdomains": true, "categories": []string{"ads"}, "minutes": 60})
			},
			func(a *app) { a.ask("exceptions.remove", set{"id": first(a, "exceptions.list")}) }},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				found := func() (files []string) {
					_ = filepath.WalkDir(w.dir, func(path string, d fs.DirEntry, err error) error {
						if err != nil || d.IsDir() {
							return nil
						}
						if b, _ := os.ReadFile(path); bytes.Contains(b, []byte(mark)) {
							files = append(files, filepath.Base(path))
						}
						return nil
					})
					return files
				}
				a := w.filtering()
				c.add(a)
				w.stop()
				// The copy of the day and the one from before an update are made while
				// it is still there.
				if err := os.Remove(w.file(engine.BackupFile)); err != nil {
					t.Fatal(err)
				}
				b, err := os.ReadFile(w.file(engine.DatabaseFile))
				if err != nil {
					t.Fatal(err)
				}
				before := w.file(engine.DatabaseFile) + ".before-update"
				if err := os.WriteFile(before, b, 0o600); err != nil {
					t.Fatal(err)
				}
				w.start()
				a = w.app(ann)
				time.Sleep(time.Second) // the copy is made after the connection is back
				if f := found(); !slices.Contains(f, engine.BackupFile) || !slices.Contains(f, filepath.Base(before)) {
					t.Fatalf("only in %v, so this proves nothing", f)
				}
				c.remove(a)
				synctest.Wait()
				if f := found(); len(f) != 0 {
					t.Errorf("still in %v", f)
				}
				if _, err := os.Stat(w.file(engine.BackupFile)); err != nil {
					t.Error("there is no copy to go back to")
				}
			})
		})
	}
}

// A change that is refused changes nothing, and one that is accepted is noticed.
// Both compare with what was set before, so that must still be the old value.
func TestFromOneValueToAnother(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		a.until("OFF") // while the service still starts, another provider is refused as busy
		first := set{"exitIpVerifierUrl": "https://a.example/", "localModelUrl": "http://127.0.0.1:1001", "localModelName": "small", "resolverId": "quad9-secured", "homeLocationId": "place-a"}
		a.ask("preferences.patch", first)
		now := func(want set, when string) {
			t.Helper()
			p := a.ask("preferences.patch", set{"theme": "dark"})
			for k, v := range want {
				if p[k] != v {
					t.Errorf("%s %s is %v instead of %v", when, k, p[k], v)
				}
			}
		}
		for field, bad := range map[string]any{"exitIpVerifierUrl": "http://b.example/", "localModelUrl": "https://b.example/", "localModelName": "a\nb", "resolverId": "nobody"} {
			a.refused("preferences.patch", set{field: bad, "homeLocationId": "place-b"}, "INVALID_REQUEST")
		}
		now(first, "after refusals")
		second := set{"exitIpVerifierUrl": "https://b.example/", "localModelUrl": "http://127.0.0.1:1002", "localModelName": "large", "resolverId": "mullvad-dns", "homeLocationId": "place-b"}
		a.ask("preferences.patch", second)
		now(second, "after the change")
		w.restart()
		a = w.app(ann)
		now(second, "after a restart")
	})
}

// Whoever takes another provider gets it at once, also from one that was chosen
// before.
func TestAnotherProviderWhileFiltersRun(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		a.until("OFF")
		a.ask("preferences.patch", set{"resolverId": "quad9-secured"})
		a.addProfile("f1", set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
		a.wantOp(a.connect("f1"), "ok", "")
		a.ask("preferences.patch", set{"resolverId": "mullvad-dns"})
		time.Sleep(10 * time.Second)
		a.until("LOCAL_FILTERS")
		if got := w.dns.now().provider; got != "mullvad-dns" {
			t.Errorf("the resolver asks %q", got)
		}
	})
}
