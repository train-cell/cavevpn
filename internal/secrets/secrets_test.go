package secrets

import (
	"errors"
	"testing"
)

func TestE01_06LockedStoreRefusesFallbackAndE04_05OrphanReconcile(t *testing.T) {
	st := New(t.TempDir(), "macos-keychain")
	if err := st.Put("exit-1", "privkey-val-1"); err != nil {
		t.Fatal(err)
	}
	if err := st.Put("orphan-exit", "privkey-orphan"); err != nil {
		t.Fatal(err)
	}

	// One-time handle works once and disappears
	h, err := st.IssueHandle("exit-1")
	if err != nil {
		t.Fatal(err)
	}
	v, err := st.ConsumeHandle(h)
	if err != nil || v != "privkey-val-1" {
		t.Fatalf("consume handle failed: %q %v", v, err)
	}
	if _, err := st.ConsumeHandle(h); !errors.Is(err, ErrNotFound) {
		t.Fatal("handle must be single-use")
	}

	// E04-05 orphan cleanup after aborted DB save
	removed, err := st.ReconcileOrphans(map[string]bool{"exit-1": true})
	if err != nil || removed != 1 {
		t.Fatalf("expected 1 orphan removed, got %d (%v)", removed, err)
	}
	if _, err := st.Get("orphan-exit"); !errors.Is(err, ErrNotFound) {
		t.Fatal("orphan secret still present")
	}

	// E01-06 locked secret store returns ErrStoreLocked without creating plaintext files
	st.SetState(StateLocked)
	if _, err := st.Get("exit-1"); !errors.Is(err, ErrStoreLocked) {
		t.Fatalf("expected ErrStoreLocked, got %v", err)
	}
	if err := st.Put("exit-2", "val"); !errors.Is(err, ErrStoreLocked) {
		t.Fatalf("locked store must refuse writes, got %v", err)
	}
}
