package enginetest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The comparison says what is another one, and nothing about what is in it.
func TestVersionsOfAnExitAreCompared(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		private, _ := key()
		_, server := key()
		extra, _ := key()
		file := "[Interface]\nPrivateKey = " + private + "\nAddress = 10.7.0.2/32, fd00::2/128\nDNS = 10.7.0.1\n[Peer]\nPublicKey = " + server + "\nEndpoint = vpn.example.com:51820\nAllowedIPs = 0.0.0.0/0, ::/0\n"
		x := a.addExitWith("Named", file)
		other, _ := key()
		_, others := key()
		for name, c := range map[string]struct {
			file string
			want []string
		}{
			"the same file":      {file, nil},
			"another order":      {strings.Replace(strings.Replace(file, "10.7.0.2/32, fd00::2/128", "fd00::2/128, 10.7.0.2/32", 1), "vpn.example.com", "VPN.example.com", 1), nil},
			"another server":     {strings.Replace(file, "vpn.example.com", "new.example.com", 1), []string{"server"}},
			"another port":       {strings.Replace(file, ":51820", ":51821", 1), []string{"server"}},
			"its key":            {strings.Replace(file, server, others, 1), []string{"serverKey"}},
			"our key":            {strings.Replace(file, private, other, 1), []string{"ownKey"}},
			"an extra key":       {file + "PresharedKey = " + extra + "\n", []string{"presharedKey"}},
			"an address":         {strings.Replace(file, "10.7.0.2", "10.7.0.3", 1), []string{"addresses"}},
			"names":              {strings.Replace(file, "10.7.0.1", "10.7.0.9", 1), []string{"dns"}},
			"networks":           {strings.Replace(file, ", ::/0", "", 1), []string{"networks"}},
			"size and keepalive": {strings.Replace(file, "[Peer]", "MTU = 1300\n[Peer]", 1) + "PersistentKeepalive = 25\n", []string{"mtu", "keepalive"}},
		} {
			d := a.ask("exits.inspect", set{"format": "wireguard", "content": c.file, "replaceExitId": x})
			var got []string
			for _, one := range d["changes"].([]any) {
				if m := one.(map[string]any); m["same"] != true {
					got = append(got, m["field"].(string))
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("%s: %v instead of %v", name, got, c.want)
			}
			b, _ := json.Marshal(d)
			for _, secret := range []string{private, server, extra, other, others, "example.com", "10.7.0", "fd00"} {
				if strings.Contains(string(b), secret) {
					t.Errorf("%s: the answer holds what is in the file", name)
				}
			}
		}
		if d := a.ask("exits.inspect", set{"format": "wireguard", "content": file}); d["changes"] != nil {
			t.Error("a comparison that nobody asked for")
		}
		w.app(bob).refused("exits.inspect", set{"format": "wireguard", "content": file, "replaceExitId": x}, "NOT_FOUND")
		w.secrets.mu.Lock()
		w.secrets.state = "locked"
		w.secrets.mu.Unlock()
		if d := a.ask("exits.inspect", set{"format": "wireguard", "content": file, "replaceExitId": x}); d["changes"] != nil {
			t.Error("it compared with a key that nobody can read")
		}
	})
}
