package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMigrateFromZeroAndIdempotent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "home.db")
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(migrations) {
		t.Fatalf("migrations %d != %d", n, len(migrations))
	}
	d.Close()

	d2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	d2.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n)
	if n != len(migrations) {
		t.Fatalf("second run changed migrations: %d", n)
	}
}

func TestRejectNewerSchemaVersion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "home.db")
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO schema_migrations(v) VALUES(99)`); err != nil {
		t.Fatal(err)
	}
	d.Close()

	if _, err := Open(p); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("expected ErrNewerSchema, got %v", err)
	}
}

func TestE01_04CorruptedDBPreservedAndRestored(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "home.db")
	bkp := filepath.Join(dir, "backup.db")

	d, err := Open(live)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO settings(key,value,schema_version) VALUES('theme','dark',1)`); err != nil {
		t.Fatal(err)
	}
	digest, err := d.Backup(bkp)
	if err != nil || len(digest) != 64 {
		t.Fatalf("backup failed: %v %q", err, digest)
	}
	d.Close()

	// Corrupt the live DB file
	if err := os.WriteFile(live, []byte("not a valid sqlite database!!!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(live); !errors.Is(err, ErrCorruptDB) {
		t.Fatalf("expected ErrCorruptDB, got %v", err)
	}
	// Corrupted file must NOT have been deleted
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("corrupted file was deleted: %v", err)
	}

	// Explicit restore from verified backup succeeds
	if err := RestoreFromBackup(bkp, live); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	d2, err := Open(live)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	var val string
	if err := d2.QueryRow(`SELECT value FROM settings WHERE key='theme'`).Scan(&val); err != nil || val != "dark" {
		t.Fatalf("restored value mismatch: %q (%v)", val, err)
	}
}

func TestE01_05QuotaEnforced(t *testing.T) {
	p := filepath.Join(t.TempDir(), "quota.db")
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	// Re-open with tiny quota below current DB size
	d2, err := OpenWithQuota(p, 1024)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if err := d2.SaveExit("e1", "Exit 1", "DE-FRA", "wireguard", "keychain:cavevpn/e1", true); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("expected ErrStorageFull, got %v", err)
	}
}

func TestRejectsRawWireGuardKeyInSecretRef(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sec.db")
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// The example key in the manual of WireGuard, wg(8). It protects nothing.
	rawWGKey := "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk="
	if err := d.SaveExit("e1", "Exit 1", "DE-FRA", "wireguard", rawWGKey, true); !errors.Is(err, ErrSecretLeaked) {
		t.Fatalf("expected ErrSecretLeaked, got %v", err)
	}
	if err := d.SaveExit("e1", "Exit 1", "DE-FRA", "wireguard", "keychain:cavevpn/e1", true); err != nil {
		t.Fatalf("opaque handle should succeed: %v", err)
	}
}

func TestSeparateHistoryStoreQuotaRetentionAndPurge(t *testing.T) {
	dir := t.TempDir()
	h, err := OpenHistory(filepath.Join(dir, "history.db"), 1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	oldMin := now.Add(-25 * time.Hour).Format(time.RFC3339)
	freshMin := now.Add(-1 * time.Hour).Format(time.RFC3339)
	oldHour := now.Add(-8 * 24 * time.Hour).Format(time.RFC3339)

	_ = h.Record(oldMin, "minute", "vpn_tunnel_up", "leg=exit", 1)
	_ = h.Record(freshMin, "minute", "vpn_tunnel_up", "leg=exit", 1)
	_ = h.Record(oldHour, "hour", "vpn_transfer_bytes_total", "direction=rx", 100)

	if err := h.Prune(now); err != nil {
		t.Fatal(err)
	}
	var count int
	h.QueryRow(`SELECT COUNT(*) FROM metric_buckets`).Scan(&count)
	if count != 1 {
		t.Fatalf("expected 1 surviving bucket after prune, got %d", count)
	}
	if err := h.Purge(); err != nil {
		t.Fatal(err)
	}
	h.QueryRow(`SELECT COUNT(*) FROM metric_buckets`).Scan(&count)
	if count != 0 {
		t.Fatalf("expected 0 after purge, got %d", count)
	}
}
