package journal

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestTwoConsecutiveCrashesNoDuplicateAndRevocationPersists(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent.journal.json")

	// Crash 1: write intent + revocation, never mark done
	j1, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := j1.Append(Entry{
		OpID: "op-1", ResourceKey: "nft:cavevpn", Intent: "guard",
		Owner: "cavevpn", PrevValue: "absent", AppliedValue: "table-v1", Undo: "nft delete table inet cavevpn",
	}); err != nil {
		t.Fatal(err)
	}
	if err := j1.RecordRevocation("stolen-laptop-01"); err != nil {
		t.Fatal(err)
	}

	// Crash 2: reopen, repeat same OpID (crash during recovery)
	j2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := j2.Append(Entry{
		OpID: "op-1", ResourceKey: "nft:cavevpn", Intent: "guard",
		Owner: "cavevpn", PrevValue: "absent", AppliedValue: "table-v1", Undo: "nft delete table inet cavevpn",
	}); err != nil {
		t.Fatal(err)
	}

	// Recovery 3: reconcile -> exactly 1 owned resource, 1 undo, revocation intact
	j3, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(j3.Pending()) != 1 {
		t.Fatalf("expected 1 pending entry after 2 crashes, got %d", len(j3.Pending()))
	}
	if !j3.IsRevoked("stolen-laptop-01") {
		t.Fatal("revoked peer was lost across crash/recovery")
	}
	undo, conflicts := j3.Reconcile(map[string]string{"nft:cavevpn": "table-v1"})
	if len(undo) != 1 || len(conflicts) != 0 {
		t.Fatalf("expected 1 undo / 0 conflicts, got %d / %d", len(undo), len(conflicts))
	}

	// External OS modification causes RESTORE_CONFLICT instead of clobbering
	undo2, conflicts2 := j3.Reconcile(map[string]string{"nft:cavevpn": "modified-by-user-firewall"})
	if len(undo2) != 0 || len(conflicts2) != 1 || conflicts2[0] != "nft:cavevpn" {
		t.Fatalf("expected conflict on externally modified resource, got undo=%v conflicts=%v", undo2, conflicts2)
	}
}

func TestQuotaExceededAndWatchdog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tiny.journal.json")
	j, err := OpenWithLimit(p, 16)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Append(Entry{OpID: "op-1", ResourceKey: "wg:wg0", Intent: "tunnel"}); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("expected ErrStorageFull, got %v", err)
	}

	fired := make(chan string, 1)
	wd := NewWatchdog(func(op string) { fired <- op })
	wd.Arm("op-watch", 25*time.Millisecond)
	select {
	case op := <-fired:
		if op != "op-watch" {
			t.Fatalf("unexpected op %q", op)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("watchdog did not fire")
	}
}
