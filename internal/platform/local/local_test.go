package local

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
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
