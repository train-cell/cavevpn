package secrets

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// Runs in the lab, against the real tool.
func TestSystemdCredentials(t *testing.T) {
	if os.Getenv("CAVEVPN_LAB") == "" {
		t.Skip("needs the lab")
	}
	const hostKey = "/var/lib/systemd/credential.secret"
	dir := filepath.Join(t.TempDir(), "secrets")
	s := New(dir)
	if s.State() != Ready {
		t.Fatalf("state %s", s.State())
	}
	ref, err := s.Put(ctx, "exit-key", []byte("secret"))
	if err != nil {
		t.Fatalf("%v %v", err, s.failed)
	}
	if b, err := New(dir).Get(ctx, ref); err != nil || string(b) != "secret" {
		t.Fatalf("a new process got %q, %v", b, err)
	}

	// The same folder on another computer.
	old, err := os.ReadFile(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(hostKey); err != nil {
		t.Fatal(err)
	}
	if st := New(dir).State(); st != Locked {
		t.Errorf("a copied folder is %s", st)
	}
	if _, err := New(dir).Get(ctx, ref); code(err) != "PERMISSION_DENIED" {
		t.Errorf("a copied folder gave %v", err)
	}
	if err := os.WriteFile(hostKey, old, 0o400); err != nil {
		t.Fatal(err)
	}
	if st := New(dir).State(); st != Ready {
		t.Errorf("back on this computer it is %s", st)
	}

	if st := newStore(dir, &credentials{dir: dir, tool: "/nonexistent"}).State(); st != Unavailable {
		t.Errorf("without the tool the store is %s", st)
	}
}

// Another account can read arguments and, for its own programs, variables.
func TestKeyTravelsOnlyThroughPipes(t *testing.T) {
	dir := t.TempDir()
	log, tool := filepath.Join(dir, "log"), filepath.Join(dir, "tool")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nenv >> " + log + "\nexec cat\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{0x41}, 32)
	c := &credentials{dir: dir, tool: tool}
	if err := c.create(ctx, key); err != nil {
		t.Fatal(err)
	}
	seen, err := os.ReadFile(log)
	if err != nil || len(seen) == 0 {
		t.Fatalf("the tool did not run: %v", err)
	}
	if bytes.Contains(seen, key) || bytes.Contains(seen, []byte(hex.EncodeToString(key))) {
		t.Error("the key is visible in the arguments or the environment")
	}
}
