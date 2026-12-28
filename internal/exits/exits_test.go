package exits

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/wgconf"
)

var now = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func newKey(t testing.TB) (private, public wgconf.Key) {
	t.Helper()
	_, _ = rand.Read(private[:])
	public, err := PublicKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return private, public
}

func exitFile(t testing.TB, device wgconf.Key, change map[string]any) []byte {
	t.Helper()
	_, server := newKey(t)
	m := map[string]any{"schemaVersion": 1, "role": "exit", "endpoint": "203.0.113.7:51820", "exitPublicKey": Text(server), "devicePublicKey": Text(device),
		"deviceAddresses": []string{"10.9.0.2/32", "fd09::2/128"}, "allowedIps": []string{"0.0.0.0/0", "::/0"}, "label": "Paris", "tunnelDns": []string{"10.9.0.1"},
		"expectedEgressV4": "203.0.113.7", "mtu": 1420, "keepalive": 25, "validUntil": "2027-06-01T00:00:00Z"}
	for k, v := range change {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	b, _ := json.Marshal(m)
	return b
}

func TestExitFile(t *testing.T) {
	private, public := newKey(t)
	own := func(k wgconf.Key) (wgconf.Key, bool) { return private, k == public }
	good := exitFile(t, public, nil)
	reg, err := schema.Load()
	if err != nil {
		t.Fatal(err)
	}
	if v := reg.Files["exit-file.schema.json"].ValidateJSON(good); v != nil {
		t.Fatalf("the test file does not match the contract: %v", v)
	}
	c := Inspect(ExitFile, good, "x.json", now, own)
	if !c.Usable() || c.Kind != KindServer || c.Label != "Paris" || c.Spec.PrivateKey != private || c.Spec.ExpectedV4.String() != "203.0.113.7" || !reflect.DeepEqual(c.Warnings, []string{"EXPIRES"}) {
		t.Fatalf("%+v", c)
	}
	back, err := Decode(c.Spec.Encode())
	if err != nil || !reflect.DeepEqual(back, c.Spec) {
		t.Fatalf("stored form: %v", err)
	}
	_, other := newKey(t)
	for name, tc := range map[string]struct {
		file        []byte
		field, code string
	}{
		"for another computer": {exitFile(t, other, nil), "devicePublicKey", "OTHER_DEVICE"},
		"holds a private key":  {exitFile(t, public, map[string]any{"privateKey": Text(other)}), "file", "CONTAINS_SECRET"},
		"holds a shared key":   {exitFile(t, public, map[string]any{"PresharedKey": Text(other)}), "file", "CONTAINS_SECRET"},
		"unknown field":        {exitFile(t, public, map[string]any{"postUp": "x"}), "file", wgconf.Unknown},
		"expired":              {exitFile(t, public, map[string]any{"validUntil": "2026-01-01T00:00:00Z"}), "validUntil", "EXPIRED"},
		"newer":                {exitFile(t, public, map[string]any{"schemaVersion": 2}), "schemaVersion", "NEWER_VERSION"},
		"no address":           {exitFile(t, public, map[string]any{"deviceAddresses": []string{}}), "deviceAddresses", wgconf.Missing},
		"family mixed up":      {exitFile(t, public, map[string]any{"expectedEgressV4": "2001:db8::1"}), "expectedEgressV4", wgconf.BadAddress},
		"only part of traffic": {exitFile(t, public, map[string]any{"allowedIps": []string{"10.0.0.0/8"}}), "AllowedIPs", "NO_DEFAULT_ROUTE"},
		"not JSON":             {[]byte("[Interface]"), "file", wgconf.Malformed},
		"cut off":              {good[:len(good)/2], "file", wgconf.Malformed},
		"empty":                {nil, "file", wgconf.Empty},
	} {
		c := Inspect(ExitFile, tc.file, "", now, own)
		if len(c.Problems) != 1 || c.Problems[0].Field != tc.field || c.Problems[0].Code != tc.code {
			t.Errorf("%s: %v", name, c.Problems)
		}
		if d := c.Draft("h", now, nil); len(d.SupportedModes) != 0 {
			t.Errorf("%s: offers modes for a file that cannot be used", name)
		}
	}
}

// Nothing the app gets may identify the server or hold a key.
func TestDraftShowsNoSecrets(t *testing.T) {
	private, public := newKey(t)
	c := Inspect(ExitFile, exitFile(t, public, nil), "", now, func(wgconf.Key) (wgconf.Key, bool) { return private, true })
	b, _ := json.Marshal(c.Draft("handle", now, nil))
	reg, err := schema.Load()
	if err != nil {
		t.Fatal(err)
	}
	if v := reg.Commands["exits.inspect"].Response.ValidateJSON(b); v != nil {
		t.Fatalf("%v", v)
	}
	for _, s := range []string{Text(private), "203.0.113.7", "51820", "10.9.0", Text(c.Spec.PublicKey)} {
		if strings.Contains(string(b), s) {
			t.Error("the draft shows part of the configuration")
		}
	}
	if s := fmt.Sprintf("%v %+v %#v", c.Spec, c.Spec, &c.Spec); strings.Contains(s, "203.0") || strings.Contains(s, "51820") {
		t.Error("the configuration can be printed")
	}
}

func TestWireGuardWarnings(t *testing.T) {
	private, _ := newKey(t)
	_, server := newKey(t)
	text := func(addr, allowed, rest string) []byte {
		return []byte("[Interface]\nPrivateKey=" + Text(private) + "\nAddress=" + addr + "\n" + rest + "\n[Peer]\nPublicKey=" + Text(server) + "\nEndpoint=vpn.example.com:51820\nAllowedIPs=" + allowed + "\n")
	}
	for _, tc := range []struct {
		addr, allowed, rest string
		families, warnings  []string
	}{
		{"10.0.0.2", "0.0.0.0/0", "", []string{"ipv4"}, []string{"IPV6_BLOCKED", "NO_DNS", "ENDPOINT_BY_NAME"}},
		{"10.0.0.2,fd00::2", "0.0.0.0/1,128.0.0.0/1,::/1,8000::/1", "DNS=10.0.0.1", []string{"ipv4", "ipv6"}, []string{"ENDPOINT_BY_NAME"}},
		{"10.0.0.2", "0.0.0.0/0,::/0", "DNS=10.0.0.1", []string{"ipv4"}, []string{"IPV6_BLOCKED", "ENDPOINT_BY_NAME"}},
	} {
		c := Inspect(WireGuard, text(tc.addr, tc.allowed, tc.rest), `C:\Users\me\Αθήνα.conf`, now, nil)
		if c.Label != "Αθήνα" || !reflect.DeepEqual(c.Spec.Families(), tc.families) || !reflect.DeepEqual(c.Warnings, tc.warnings) {
			t.Errorf("%+v: %v %v %v", tc, c.Problems, c.Spec.Families(), c.Warnings)
		}
	}
	if c := Inspect(WireGuard, text("10.0.0.2", "0.0.0.0/1", ""), "", now, nil); c.Usable() {
		t.Error("half of the Internet outside the tunnel was accepted")
	}
}

func TestTagAndLabels(t *testing.T) {
	a := Spec{Endpoint: "A.example:1"}
	b := a
	b.Endpoint = "a.example:1"
	if a.Tag([]byte("k")) != b.Tag([]byte("k")) || a.Tag([]byte("k")) == a.Tag([]byte("other")) {
		t.Error("tag")
	}
	b.PublicKey[0] = 1
	if a.Tag([]byte("k")) == b.Tag([]byte("k")) {
		t.Error("two servers look the same")
	}
	if got := CleanLabel(" Pa\u202eris \n\t x\x00y "); got != "Pa ris x y" {
		t.Errorf("%q", got)
	}
	taken := map[string]bool{"Athens": true, "Athens (2)": true}
	if got := UniqueLabel("Athens", func(s string) bool { return taken[s] }); got != "Athens (3)" {
		t.Errorf("%q", got)
	}
}

func ms(n ...int) (out []time.Duration) {
	for _, x := range n {
		out = append(out, time.Duration(x)*time.Millisecond)
	}
	return out
}

func TestRankUsesOnlyMeasurements(t *testing.T) {
	r := Rank([]Option{
		{ID: "slow", Enabled: true, Samples: ms(90, 100, 110)}, {ID: "spike", Enabled: true, Samples: ms(20, 900, 21)},
		{ID: "unknown", Enabled: true}, {ID: "down", Enabled: true, Down: true, Samples: ms(1)}, {ID: "off", Samples: ms(1)},
		{ID: "old", Enabled: true, Expired: true, Samples: ms(1)}, {ID: "used", Enabled: true, InUse: true},
	})
	want := map[string]Place{"spike": {1, RankMeasured}, "slow": {2, RankMeasured}, "unknown": {0, RankNotMeasured}, "down": {0, RankUnreachable}, "off": {0, RankDisabled}, "old": {0, RankExpired}, "used": {0, RankInUse}}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("%v", r)
	}
	r = Rank([]Option{{ID: "a", Enabled: true, Samples: ms(20)}, {ID: "b", Enabled: true, InUse: true, Samples: ms(20)}})
	if r["b"].Position != 1 {
		t.Error("a tie moved the person to another exit")
	}
}

func TestChooseNeverLowersARequirement(t *testing.T) {
	all := []Option{{ID: "a", Enabled: true, HasDNS: true}, {ID: "b", Enabled: true, Samples: ms(10)}, {ID: "c", ExpectedIP: true, HasDNS: true}, {ID: "d", Enabled: true, InUse: true, HasDNS: true, Down: true}}
	for _, tc := range []struct {
		need    Need
		id      string
		missing []string
	}{
		{Need{}, "b", nil},
		{Need{DNS: true}, "a", nil},
		{Need{DNS: true, KeepInUse: true}, "d", nil},
		{Need{Allowed: []string{"a", "c"}}, "a", nil},
		{Need{ExpectedIP: true}, "", []string{Disabled, NoExpectedIP}},
		{Need{Allowed: []string{"zz"}}, "", []string{Disabled, NotAllowed}},
	} {
		id, missing := tc.need.Choose(all)
		if id != tc.id || !slices.Equal(missing, tc.missing) {
			t.Errorf("%+v: %q %v", tc.need, id, missing)
		}
	}
	if id, m := (Need{}).Choose(nil); id != "" || !slices.Equal(m, []string{NoExit}) {
		t.Errorf("%q %v", id, m)
	}
}
