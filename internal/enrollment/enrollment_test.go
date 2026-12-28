package enrollment

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

const (
	pub1 = "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg="
	pub2 = "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="
	pub3 = "2v7x3dY3d2b9z6s4f8g1h2j3k4l5m6n7o8p9q0r1s2U="
)

func TestT02AndE08_01To03EnrollmentLifecycleAndRestartPersistence(t *testing.T) {
	store := filepath.Join(t.TempDir(), "enroll.json")
	cur := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	h, err := OpenHub(store, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return cur }

	// Enroll dev1 + dev2
	d1, err := h.Enroll("dev1", "Laptop 1", pub1, "home")
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate public key MUST be rejected (T02)
	if _, err := h.Enroll("dev-dup", "Dup", pub1, "home"); !errors.Is(err, ErrDuplicateKey) {
		t.Fatalf("expected ErrDuplicateKey, got %v", err)
	}
	// E08-02 wrong fingerprint rejected
	if _, err := h.Confirm("dev1", "sha256:wrong"); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("expected ErrFingerprint, got %v", err)
	}
	// Correct fingerprint activates dev1
	if _, err := h.Confirm("dev1", d1.Fingerprint); err != nil {
		t.Fatal(err)
	}
	d2, err := h.Enroll("dev2", "Laptop 2", pub2, "home")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Confirm("dev2", d2.Fingerprint); err != nil {
		t.Fatal(err)
	}

	// E08-01 expired pending enrollment fails cleanly
	d3, err := h.Enroll("dev3", "Expired", pub3, "home")
	if err != nil {
		t.Fatal(err)
	}
	cur = cur.Add(6 * time.Minute)
	if _, err := h.Confirm("dev3", d3.Fingerprint); !errors.Is(err, ErrExpired) {
		t.Fatalf("expected ErrExpired, got %v", err)
	}

	// E08-03 revoke dev1 while dev2 stays active -> persists across restart
	if err := h.Revoke("dev1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.ActiveByTunnelIP("10.77.100.2"); ok {
		t.Fatal("revoked dev1 must lose active tunnel mapping immediately")
	}
	if _, ok := h.ActiveByTunnelIP("10.77.100.3"); !ok {
		t.Fatal("dev2 must remain active")
	}

	// Simulate gateway restart by re-opening from disk
	h2, err := OpenHub(store, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h2.Enroll("dev1", "Rejoin", pub3, "home"); !errors.Is(err, ErrRevokedCannotJoin) {
		t.Fatalf("revoked device ID must not re-enroll after restart: %v", err)
	}
	if _, err := h2.Enroll("dev-new", "OldKey", pub1, "home"); !errors.Is(err, ErrRevokedCannotJoin) {
		t.Fatalf("revoked public key must not re-enroll after restart: %v", err)
	}
}
