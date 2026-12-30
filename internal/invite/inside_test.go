package invite

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestOnlyTheGatewayAnswers(t *testing.T) {
	key := func() (*ecdsa.PrivateKey, string) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		spki, err := x509.MarshalPKIXPublicKey(k.Public())
		if err != nil {
			t.Fatal(err)
		}
		return k, ChannelKey(spki)
	}
	k, pin := key()
	stranger, _ := key()
	own := []netip.Addr{netip.MustParseAddr("10.80.1.32"), netip.MustParseAddr("fd00::32")}
	q := Ask{SchemaVersion: 1, ID: "one-question"}
	end := time.Now().UTC()
	a := Answer{SchemaVersion: 1, ID: q.ID, Device: own[0], Status: "active", Mode: "GATEWAY_EXIT", Gate: "open", ExpiresAt: &end,
		Group: strings.Repeat("Ω", 64), Expected: []netip.Addr{netip.MustParseAddr("203.0.113.254"), netip.MustParseAddr("2001:db8:ffff:ffff:ffff:ffff:ffff:ffff")},
		Filters: []string{"malware", "phishing", "trackers", "ads"}}
	b, err := Seal(k, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > MaxInside {
		t.Fatalf("the largest answer has %d bytes", len(b))
	}
	got, err := Open(b, pin, q, own)
	if err != nil || got.Group != a.Group || got.Mode != a.Mode {
		t.Fatal(got, err)
	}

	foreign, _ := Seal(stranger, a)
	other := a
	other.Device = netip.MustParseAddr("10.80.1.33")
	neighbour, _ := Seal(k, other)
	var s sealed
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	s.Answer = bytes.Replace(s.Answer, []byte("GATEWAY_EXIT"), []byte("HOME_GATEWAY"), 1)
	changed, _ := json.Marshal(s)
	plain, _ := json.Marshal(a)
	for name, c := range map[string][]byte{
		"signed by somebody else": foreign, "about another device": neighbour, "changed on the way": changed, "not signed": plain, "empty": nil, "cut": b[:len(b)-9],
	} {
		if _, err := Open(c, pin, q, own); err == nil {
			t.Errorf("an answer that is %s was accepted", name)
		}
	}
	if _, err := Open(b, pin, Ask{SchemaVersion: 1, ID: "a-later-question"}, own); err == nil {
		t.Error("an old answer was accepted")
	}
}
