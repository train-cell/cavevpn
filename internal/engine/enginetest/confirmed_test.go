package enginetest

import (
	"encoding/json"
	"testing"
)

// An exit declares an address for IPv4 and one for IPv6, and only one of them
// answers. A person confirms what was seen, and nothing about the other one.
func TestConfirmedOnlyWhatWasSeen(t *testing.T) {
	for name, c := range map[string]struct {
		six        string // the declared address
		exit, link string
	}{"nobody answered for IPv6": {ofExit6, "observed", "unreachable"}, "none is declared for IPv6": {"", "verified", "verified"}} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.start()
				a := w.app(ann)
				a.watch(true)
				a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
				_, server := key()
				file := set{"schemaVersion": 1, "role": "exit", "endpoint": athens, "exitPublicKey": server, "devicePublicKey": a.ask("exits.deviceKey", set{})["publicKey"],
					"deviceAddresses": []string{"10.9.0.2/32", "fd09::2/128"}, "allowedIps": []string{"0.0.0.0/0", "::/0"}, "tunnelDns": []string{"10.9.0.1"}}
				if c.six != "" {
					file["expectedEgressV6"] = c.six
				}
				b, _ := json.Marshal(file)
				d := a.ask("exits.inspect", set{"format": "cavevpn-exit", "content": string(b)})
				x := a.ask("exits.save", set{"handle": d["handle"], "label": "Two", "locationId": nil, "locationKind": "unknown", "costNote": nil})["exitId"].(string)
				a.addProfile("p1", nil)
				w.says(ofExit, nil)
				a.wantOp(a.connect("p1"), "ok", "")
				if got := a.ask("exits.confirmIp", set{"exitId": x})["exitIpStatus"]; got != c.exit {
					t.Errorf("the exit is %v", got)
				}
				if got := a.snap().ExitIP.Status; got != c.link {
					t.Errorf("the connection is %s", got)
				}
			})
		})
	}
}
