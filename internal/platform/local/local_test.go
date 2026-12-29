package local

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/train-cell/cavevpn/internal/platform"
)

func TestNetworkIDNeedsMoreThanTheName(t *testing.T) {
	k := []byte("0123456789abcdef0123456789abcdef")
	home := NetworkID(k, "wifi", "Home", "02:00:00:00:00:01")
	if home == "" || home != NetworkID(k, "wifi", "Home", "02:00:00:00:00:01") {
		t.Fatal("the same network must keep its ID")
	}
	if home == NetworkID(k, "wifi", "Home", "02:00:00:00:00:02") {
		t.Error("a copied name behind another router must not look like home")
	}
	if home == NetworkID([]byte("another key another key another "), "wifi", "Home", "02:00:00:00:00:01") {
		t.Error("the ID must depend on the local key")
	}
	if NetworkID(k, "wifi", "Home", "") != "" {
		t.Error("an unknown router must not produce an ID")
	}
}

func TestSameTunnel(t *testing.T) {
	pair := func() (private, public []byte) {
		k, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k.Bytes(), k.PublicKey().Bytes()
	}
	private, own := pair()
	_, exit := pair()
	_, other := pair()
	plan := &platform.Tunnel{PrivateKey: private, PublicKey: exit}
	for name, c := range map[string]struct {
		own   []byte
		peers [][]byte
		want  bool
	}{
		"as planned":              {own, [][]byte{exit}, true},
		"own key not told":        {nil, [][]byte{exit}, true},
		"another exit":            {own, [][]byte{other}, false},
		"another exit beside it":  {own, [][]byte{exit, other}, false},
		"and in the other order":  {own, [][]byte{other, exit}, false},
		"the same one twice":      {own, [][]byte{exit, exit}, false},
		"no exit":                 {own, nil, false},
		"the key for another one": {other, [][]byte{exit}, false},
		"no key of its own":       {[]byte{}, [][]byte{exit}, false},
		"another, key not told":   {nil, [][]byte{other}, false},
	} {
		if got := SameTunnel(plan, c.own, c.peers...); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestFiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", "network-key")
	k, err := NetworkKey(p)
	if err != nil || len(k) != 32 {
		t.Fatal(err)
	}
	if again, _ := NetworkKey(p); !bytes.Equal(k, again) {
		t.Error("the key changed, so every known network would look new")
	}
	if err := os.WriteFile(p, []byte("cut"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, _ := NetworkKey(p); len(again) != 32 {
		t.Error("a damaged key was used")
	}
	if left, _ := os.ReadDir(filepath.Dir(p)); len(left) != 1 {
		t.Errorf("temporary files stayed: %v", left)
	}
	if RemoveFile(p) != nil || RemoveFile(p) != nil {
		t.Error("removing twice is fine")
	}
}
