package exitrole

import (
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

func host() netstate.Host {
	h := nettest.Host()
	h.Role, h.Name = netstate.RoleExit, "Server"
	h.Endpoints = []netip.Addr{netip.MustParseAddr("203.0.113.9")}
	h.Public4 = h.Endpoints[0]
	return h
}

func TestSameKeyKeepsItsPlace(t *testing.T) {
	r, now := Roster{SchemaVersion: 1}, time.Now()
	server := nettest.Key(200)
	a, err := r.Add(host(), server, nettest.Key(1), "Laptop", now)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.Add(host(), server, nettest.Key(2), "Desktop", now)
	again, _ := r.Add(host(), server, nettest.Key(1), "", now)
	if again.ID != a.ID || again.Label != "Laptop" || b.Index == a.Index || len(r.Devices) != 2 {
		t.Fatalf("%+v", r)
	}
	if d, ok := r.Find(strings.ToLower(strings.ReplaceAll(b.Code(), "-", " "))); !ok || d.ID != b.ID {
		t.Fatal("not found by its code")
	}
	if _, ok := r.Find(""); ok {
		t.Fatal("an empty code matches")
	}
	r.Remove(a.ID)
	if c, _ := r.Add(host(), server, nettest.Key(3), "", now); c.Index != a.Index {
		t.Fatal("the free address is not used")
	}
	if _, err := r.Add(host(), server, server, "", now); !errors.Is(err, ErrOwnKey) {
		t.Fatal(err)
	}
	if _, err := r.Add(host(), server, "abc", "", now); !errors.Is(err, ErrBadKey) {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("the rest needs Unix permissions, and an exit server runs only on Linux")
	}
	path := filepath.Join(t.TempDir(), "devices.json")
	if err := r.Save(path); err != nil {
		t.Fatal(err)
	}
	if i, _ := os.Stat(path); i.Mode().Perm() != 0o600 {
		t.Fatal(i.Mode())
	}
	if l, err := Load(path); err != nil || len(l.Devices) != 2 {
		t.Fatal(l, err)
	}
}

// The file has to match the shared contract, which refuses unknown fields.
func TestFileFollowsTheContract(t *testing.T) {
	raw, err := os.ReadFile("../../packages/contracts/v1/exit-file.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Required   []string
		Properties map[string]any
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	r := Roster{}
	d, _ := r.Add(host(), nettest.Key(200), nettest.Key(1), "Laptop", time.Now())
	b, err := d.File(host(), nettest.Key(200), true, false).Encode()
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for k := range f {
		if _, ok := s.Properties[k]; !ok {
			t.Errorf("%s is not in the contract", k)
		}
	}
	for _, k := range s.Required {
		if _, ok := f[k]; !ok {
			t.Errorf("%s is missing", k)
		}
	}
	if _, ok := f["expectedEgressV6"]; ok || slices.Contains(f["allowedIps"].([]any), any("::/0")) {
		t.Error("promises IPv6 without having it")
	}
	if strings.Contains(strings.ToLower(string(b)), "private") || strings.Contains(string(b), "preshared") {
		t.Error("the file mentions a secret")
	}
	if p, err := Parse(b); err != nil || p.Endpoint != "203.0.113.9:51820" {
		t.Fatal(p, err)
	}
	if _, err := Parse([]byte(strings.Replace(string(b), `"role"`, `"privateKey":"x","role"`, 1))); err == nil {
		t.Error("unknown field accepted")
	}
}
