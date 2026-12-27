package changes

import (
	"errors"
	"testing"
	"time"
)

func TestE08_05ConcurrentAdminConflictAndT09WatchdogRollback(t *testing.T) {
	cur := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	m := NewManager(60 * time.Second)
	m.now = func() time.Time { return cur }

	// Two admins preview against same revision 0 (E08-05)
	c1 := m.Preview("firewall", "policy-v1", 2, []string{"brief reconnect"}, "sess-1")
	c2 := m.Preview("firewall", "policy-v2", 2, []string{"brief reconnect"}, "sess-2")

	if _, err := m.Apply(c1.ID, 0); err != nil {
		t.Fatal(err)
	}
	// Second admin MUST receive STALE_REVISION conflict
	if _, err := m.Apply(c2.ID, 0); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("expected STALE_REVISION for concurrent admin, got %v", err)
	}
	// Single-use apply check
	if _, err := m.Apply(c1.ID, 1); !errors.Is(err, ErrAlreadyApplied) {
		t.Fatalf("expected ErrAlreadyApplied, got %v", err)
	}

	// T09: watchdog rolls back unconfirmed c1 after 60s
	fired := m.WatchdogFire(cur.Add(61 * time.Second))
	if len(fired) != 1 || fired[0] != c1.ID {
		t.Fatalf("expected watchdog to roll back %s, got %v", c1.ID, fired)
	}
	if m.CurrentState() != "baseline-safe" {
		t.Fatalf("state not restored to lastSafe: %q", m.CurrentState())
	}
}
