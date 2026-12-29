package enginetest

import (
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/engine"
)

const office = "managed:1"

// limit is the profile that the administrator puts in place for the next start.
func (w *world) limit(text string) {
	w.t.Helper()
	p, err := engine.ReadManaged(strings.NewReader(text))
	if err != nil {
		w.t.Fatal(err)
	}
	w.managed = p
}

const strictTunnel = `{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"tunnel","failureMode":"strict"}`

func (a *app) profile(id string) map[string]any {
	a.w.t.Helper()
	for _, p := range a.ask("profiles.list", set{})["items"].([]any) {
		if p := p.(map[string]any); p["profileId"] == id {
			return p
		}
	}
	return nil
}

func TestManagedProfileIsForEverybody(t *testing.T) {
	in(t, func(w *world) {
		w.limit(strictTunnel)
		a, x := w.ready(set{"failureMode": "strict"})
		b := w.app(bob)
		for _, one := range []*app{a, b} {
			p := one.profile(office)
			if p == nil || p["managed"] != true || p["displayName"] != "Office" {
				t.Fatalf("not there for everybody: %+v", p)
			}
			one.refused("profiles.remove", set{"profileId": office}, "POLICY_MANAGED")
			for _, managed := range []any{true, false, nil} {
				c := profile(office, set{"failureMode": "manual"})
				if managed == nil {
					delete(c, "managed")
				} else {
					c["managed"] = managed
				}
				one.refused("profiles.save", set{"profile": c}, "POLICY_MANAGED")
				one.refused("policy.preview", set{"kind": "profile", "profile": c}, "POLICY_MANAGED")
			}
		}
		// Everybody uses it with exits of their own.
		b.refused("connection.connect", set{"profileId": office}, "NO_SAFE_EXIT")
		b.refused("connection.connect", set{"profileId": office, "exitId": x}, "NOT_FOUND")
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": office})), "ok", "")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveProfileID != office || *s.ActiveExitID != x {
			t.Errorf("%+v", s)
		}
		// It is not a profile of a person, so it does not get into the database.
		w.restart()
		a = w.app(ann)
		if s := a.until("EXIT_ACTIVE"); *s.ActiveProfileID != office {
			t.Errorf("after a restart: %+v", s)
		}
		a.ask("connection.disconnect", set{})
		a.until("OFF")
		w.managed = nil
		w.restart()
		if a = w.app(ann); a.profile(office) != nil {
			t.Error("still there after the administrator took it away")
		}
	})
}

func TestNothingBelowTheManagedProfile(t *testing.T) {
	in(t, func(w *world) {
		w.limit(`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"local-filter","failureMode":"strict","blockWithoutExitIp":true}`)
		w.start()
		a := w.app(ann)
		a.addExit("one", "198.51.100.9:51820")
		good := set{"routingMode": "DIRECT", "dnsPolicy": "local-filter", "failureMode": "strict", "lanAccess": false, "blockWithoutExitIp": true, "preferredExitId": nil}
		a.addProfile("good", good)
		for field, change := range map[string]set{
			"routingMode":        {"routingMode": "LOCAL_FILTER", "failureMode": "manual", "blockWithoutExitIp": false},
			"dnsPolicy":          {"dnsPolicy": "tunnel"},
			"failureMode":        {"failureMode": "manual"},
			"lanAccess":          {"lanAccess": true},
			"blockWithoutExitIp": {"blockWithoutExitIp": false},
		} {
			c := profile("bad", good)
			for k, v := range change {
				c[k] = v
			}
			for cmd, req := range map[string]set{"profiles.save": {"profile": c}, "policy.preview": {"kind": "profile", "profile": c}} {
				if e := a.refused(cmd, req, "POLICY_MANAGED"); e != nil && e.SafeParams["field"] != field {
					t.Errorf("%s, %s: %v", cmd, field, e.SafeParams)
				}
			}
		}
		if a.profile("bad") != nil {
			t.Error("stored")
		}
		// The question whether the address is right cannot be skipped either.
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		if e := a.refused("connection.connect", set{"profileId": "good", "allowUnverifiedExitIp": true}, "POLICY_MANAGED"); e != nil && e.SafeParams["field"] != "blockWithoutExitIp" {
			t.Errorf("%v", e.SafeParams)
		}
	})
}

// The limit also counts for what was stored, wanted or open before it came. It
// asks for more protection, so it never opens what was closed.
func TestManagedProfileComesLater(t *testing.T) {
	home := set{"onLogin": false, "onUntrustedWifi": false, "trustedNetworkIds": []string{"net-home"}, "onlyOnAcPower": false}
	for name, had := range map[string]set{
		"a manual connection":                {"failureMode": "manual"},
		"a manual connection in a pause":     {"failureMode": "manual"},
		"a strict one with an open network":  {"failureMode": "strict", "lanAccess": true, "autoConnect": home},
		"a manual one with an open network":  {"failureMode": "manual", "lanAccess": true, "autoConnect": home},
		"a manual connection, then a reboot": {"failureMode": "manual"},
	} {
		in(t, func(w *world) {
			a, _ := w.ready(had)
			a.connect("p1")
			a.until("EXIT_ACTIVE")
			if strings.HasSuffix(name, "pause") {
				a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
			}
			w.stop()
			w.limit(strictTunnel)
			w.start()
			a = w.app(ann)
			time.Sleep(10 * time.Minute)
			if s := say(a.snap()); s != "BLOCKED POLICY_MANAGED" || w.os.now() != "closed" {
				t.Errorf("%s: it says %s, and applications reach %q", name, s, w.os.now())
			}
			if l := w.lan(); len(l) > 0 {
				t.Errorf("%s: the local network is open: %v", name, l)
			}
			if strings.HasSuffix(name, "reboot") {
				w.reboot()
				a = w.app(ann)
				if a.until("OFF POLICY_MANAGED"); w.os.now() != "open" {
					t.Errorf("%s: applications reach %q", name, w.os.now())
				}
			}
			a.refused("connection.connect", set{"profileId": "p1"}, "POLICY_MANAGED")
			a.refused("profiles.clone", set{"profileId": "p1", "displayName": "copy"}, "POLICY_MANAGED")
			// The way out is the managed profile, or no connection at all.
			a.wantOp(a.op(a.ask("connection.connect", set{"profileId": office})), "ok", "")
			a.until("EXIT_ACTIVE")
			a.ask("connection.disconnect", set{})
			if a.until("OFF"); w.os.now() != "open" {
				t.Errorf("%s: after disconnecting applications reach %q", name, w.os.now())
			}
		})
	}
}

func TestManagedProfileClosesTheLocalNetwork(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		a.until("EXIT_ACTIVE")
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.10", "any-lan", nil)})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		a.ask("policy.confirm", set{"changeId": pv["changeId"]})
		if len(w.lan()) == 0 {
			t.Fatal("the rule opens nothing, so this test proves nothing")
		}
		w.stop()
		w.limit(strictTunnel)
		w.start()
		a = w.app(ann)
		a.until("EXIT_ACTIVE")
		if l := w.lan(); len(l) != 0 {
			t.Errorf("open: %v", l)
		}
		if r := a.ownRule(); r["inactiveReason"] != "POLICY_MANAGED" {
			t.Errorf("%v", r)
		}
		a.refused("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.1.11", "any-lan", nil)}, "POLICY_MANAGED")
	})
}
