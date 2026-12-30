package enginetest

import (
	"slices"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// here is what the preview says about the network of now.
func (a *app) here(change set) (notes, missing []string) {
	a.w.t.Helper()
	pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("new", change)})
	var h struct{ Notes, Missing []string }
	into(a.w.t, pv["here"], &h)
	return h.Notes, h.Missing
}

func TestWhatAProfileDoesOnThisNetwork(t *testing.T) {
	yes, cafe, home := true, "net-cafe", "net-home" // alone trusts the second one
	for name, c := range map[string]struct {
		network platform.NetworkInfo
		change  set
		want    []string
	}{
		"by hand":         {platform.NetworkInfo{ID: cafe, Kind: "wifi"}, nil, []string{"HERE_ONLY_BY_HAND", "HERE_LAN_CLOSED"}},
		"unknown Wi-Fi":   {platform.NetworkInfo{ID: cafe, Kind: "wifi"}, set{"autoConnect": alone(false, true)}, []string{"HERE_BY_ITSELF", "HERE_LAN_CLOSED"}},
		"without a name":  {platform.NetworkInfo{Kind: "wifi"}, set{"autoConnect": alone(false, true)}, []string{"HERE_BY_ITSELF", "HERE_LAN_CLOSED"}},
		"trusted":         {platform.NetworkInfo{ID: home, Kind: "wifi"}, set{"autoConnect": alone(true, true)}, []string{"HERE_TRUSTED", "HERE_LAN_CLOSED"}},
		"a cable":         {platform.NetworkInfo{ID: cafe, Kind: "wired"}, set{"autoConnect": alone(false, true)}, []string{"HERE_NO_WIFI", "HERE_LAN_CLOSED"}},
		"at the sign-in":  {platform.NetworkInfo{ID: cafe, Kind: "wired"}, set{"autoConnect": alone(true, false)}, []string{"HERE_WHEN_YOU_SIGN_IN", "HERE_LAN_CLOSED"}},
		"on battery":      {platform.NetworkInfo{ID: cafe, Kind: "wifi", OnBattery: &yes}, set{"autoConnect": set{"onLogin": false, "onUntrustedWifi": true, "trustedNetworkIds": []string{}, "onlyOnAcPower": true}}, []string{"HERE_ON_BATTERY", "HERE_LAN_CLOSED"}},
		"a hotel":         {platform.NetworkInfo{ID: cafe, Kind: "wifi", CaptivePortal: &yes}, nil, []string{"HERE_ONLY_BY_HAND", "HERE_PORTAL_FIRST", "HERE_LAN_CLOSED"}},
		"a hotel, strict": {platform.NetworkInfo{ID: cafe, Kind: "wifi", CaptivePortal: &yes}, set{"failureMode": "strict"}, []string{"HERE_ONLY_BY_HAND", "HERE_PORTAL_CLOSED", "HERE_LAN_CLOSED"}},
		"a printer":       {platform.NetworkInfo{ID: home, Kind: "wifi"}, set{"lanAccess": true, "autoConnect": alone(false, true)}, []string{"HERE_TRUSTED", "HERE_LAN_OPEN"}},
		"no such printer": {platform.NetworkInfo{ID: cafe, Kind: "wifi"}, set{"lanAccess": true, "autoConnect": alone(false, true)}, []string{"HERE_BY_ITSELF", "HERE_LAN_CLOSED"}},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(nil)
				w.os.move(c.network)
				time.Sleep(20 * time.Second)
				notes, missing := a.here(c.change)
				if !slices.Equal(notes, c.want) || missing != nil {
					t.Errorf("it says %q and misses %q", notes, missing)
				}
			})
		})
	}
}

// What the preview says is what the rule does.
func TestThePreviewAndTheRuleAgree(t *testing.T) {
	for _, network := range []string{"net-cafe", "net-home"} {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			w.os.move(platform.NetworkInfo{ID: network, Kind: "wifi"})
			time.Sleep(20 * time.Second)
			rule := set{"autoConnect": alone(false, true)}
			notes, _ := a.here(rule)
			a.addProfile("new", rule)
			w.os.move(platform.NetworkInfo{ID: "net-wire", Kind: "wired"})
			time.Sleep(20 * time.Second)
			w.os.move(platform.NetworkInfo{ID: network, Kind: "wifi"})
			time.Sleep(20 * time.Second)
			if said, does := slices.Contains(notes, "HERE_BY_ITSELF"), a.snap().State == "EXIT_ACTIVE"; said != does {
				t.Errorf("%s: it says %q, and the state is %s", network, notes, say(a.snap()))
			}
			if a.snap().State != "EXIT_ACTIVE" {
				return
			}
			a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
			rule["revision"] = 1
			if notes, _ := a.here(rule); notes[0] != "HERE_ENDED_BY_YOU" {
				t.Errorf("after a disconnect it says %q", notes)
			}
		})
	}
}

// What a profile lacks is said before anybody keeps it.
func TestThePreviewNamesWhatIsMissing(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		time.Sleep(time.Second) // until then it can be busy with its own start
		a := w.app(ann)
		if _, missing := a.here(set{"blockWithoutExitIp": true}); !slices.Equal(missing, []string{"exit-ip-verifier"}) {
			t.Errorf("without an address service it misses %q", missing)
		}
		_, missing := a.here(set{"preset": "combined", "dnsPolicy": "local-filter", "failureMode": "strict", "blockWithoutExitIp": true})
		for _, want := range []string{"dns-provider", "exit-ip-verifier", "filter-malware", "filter-phishing"} {
			if !slices.Contains(missing, want) {
				t.Errorf("%s is not named: %q", want, missing)
			}
		}
	})
}
