package invite

import (
	"encoding/base64"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func sample() Invite {
	k := make([]byte, 32)
	k[0], k[31] = 3, 5
	return Invite{
		EnrollmentID: "dev-1", GatewayID: "gw-1", Label: "Σπίτι", GatewayKey: base64.StdEncoding.EncodeToString(k), ChannelKey: ChannelKey([]byte("spki")),
		Endpoints: []netip.AddrPort{netip.MustParseAddrPort("192.168.1.5:51820")}, Addresses: []netip.Addr{netip.MustParseAddr("10.83.100.33"), netip.MustParseAddr("fd83:100::21")},
		DNS: []netip.Addr{netip.MustParseAddr("10.83.100.1")}, Confirm: netip.MustParseAddrPort("10.83.100.1:7880"), MTU: 1420, Group: "Home", ExpiresAt: time.Now().Add(time.Minute).UTC().Truncate(time.Second),
	}
}

func TestRoundTrip(t *testing.T) {
	want := sample()
	text, err := want.Encode()
	if err != nil {
		t.Fatal(err)
	}
	broken := text[:40] + "\r\n  " + text[40:] + "\n"
	got, err := Parse(broken)
	if err != nil || got.Label != want.Label || got.Code() != want.Code() || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestDamagedTextIsRefused(t *testing.T) {
	text, _ := sample().Encode()
	for name, bad := range map[string]string{
		"cut": text[:len(text)-3], "changed": strings.Replace(text, text[60:62], "zz", 1), "other": "hello", "empty": "", "long": text + strings.Repeat("A", 10000), "bare": prefix,
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestDangerousContentIsRefused(t *testing.T) {
	for name, change := range map[string]func(*Invite){
		"public confirmation address": func(i *Invite) { i.Confirm = netip.MustParseAddrPort("8.8.8.8:80") },
		"public resolver":             func(i *Invite) { i.DNS[0] = netip.MustParseAddr("8.8.8.8") },
		"loopback endpoint":           func(i *Invite) { i.Endpoints[0] = netip.MustParseAddrPort("127.0.0.1:51820") },
		"terminal control in a name":  func(i *Invite) { i.Label = "a\x1b[2J" },
		"text direction trick":        func(i *Invite) { i.Label = "a\u202eb" },
		"one address family":          func(i *Invite) { i.Addresses = i.Addresses[:1] },
		"weak key":                    func(i *Invite) { i.GatewayKey = "AAAA" },
		"path in the id":              func(i *Invite) { i.GatewayID = "../x" },
	} {
		i := sample()
		change(&i)
		if _, err := i.Encode(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestCodeCoversEveryIdentity(t *testing.T) {
	i := sample()
	code := i.Code()
	for _, change := range []func(*Invite){
		func(i *Invite) { i.GatewayID = "gw-2" },
		func(i *Invite) { i.ChannelKey = ChannelKey([]byte("other")) },
		func(i *Invite) { i.GatewayKey = strings.Replace(i.GatewayKey, "A", "B", 1) },
	} {
		o := sample()
		change(&o)
		if o.Code() == code {
			t.Error("another gateway has the same code")
		}
	}
	if GatewayCode("ab", "c", "d") == GatewayCode("a", "bc", "d") {
		t.Error("parts can move between fields")
	}
}

func FuzzParse(f *testing.F) {
	text, _ := sample().Encode()
	f.Add(text)
	f.Add(prefix + "AAAA")
	f.Fuzz(func(t *testing.T, s string) {
		i, err := Parse(s)
		if err != nil {
			return
		}
		if _, err := i.Encode(); err != nil {
			t.Fatalf("accepted but not writable: %v", err)
		}
	})
}
