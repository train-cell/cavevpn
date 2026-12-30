package enginetest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A person can type an exit instead of picking a file. The window writes that as
// the text of a file and compares it with the same cases, and here is what the
// service says about them. It decides alone, and never repeats a key.
func TestWhatAPersonTypesIsReadLikeAFile(t *testing.T) {
	var f struct {
		Cases []struct {
			Name, Format, Text string
			Values             map[string]string
			Problems           []string
		}
	}
	ofTheWindow(t, "typed-exit", &f)
	fields := map[string]string{"Endpoint": "server", "PublicKey": "serverKey", "PrivateKey": "ownKey", "PresharedKey": "presharedKey", "Address": "addresses", "DNS": "dns", "AllowedIPs": "networks",
		"MTU": "mtu", "PersistentKeepalive": "keepalive", "endpoint": "server", "exitPublicKey": "serverKey", "devicePublicKey": "ownKey", "deviceAddresses": "addresses", "tunnelDns": "dns", "allowedIps": "networks"}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			in(t, func(w *world) {
				w.start()
				a := w.app(ann)
				device, _ := a.ask("exits.deviceKey", set{})["publicKey"].(string)
				private, _ := key()
				_, public := key()
				shared, other := key()
				text := strings.NewReplacer("{private}", private, "{public}", public, "{shared}", shared, "{device}", device, "{other}", other).Replace(c.Text)
				draft := a.ask("exits.inspect", set{"format": c.Format, "content": text})
				got := []string{}
				for _, p := range draft["problems"].([]any) {
					p := p.(map[string]any)
					field := p["field"].(string)
					if name, ok := fields[field]; ok {
						field = name
					}
					got = append(got, field+" "+p["code"].(string))
				}
				slices.Sort(got)
				if !slices.Equal(got, c.Problems) {
					t.Fatalf("problems %q instead of %q", got, c.Problems)
				}
				said, _ := json.Marshal(draft)
				for _, key := range []string{private, public, shared, device, other} {
					if strings.Contains(string(said), key) {
						t.Errorf("the draft repeats a key: %s", said)
					}
				}
				if len(got) > 0 {
					return
				}
				if x := a.ask("exits.save", set{"handle": draft["handle"], "label": "By hand", "locationId": nil, "locationKind": "unknown", "costNote": nil}); x["label"] != "By hand" || x["providesDns"] != (c.Values["dns"] != "") {
					t.Errorf("saved as %v", x)
				}
			})
		})
	}
}
