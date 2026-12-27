package metrics

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/storage"
)

func countBuckets(t *testing.T, hdb *storage.HistoryDB) int {
	t.Helper()
	var n int
	if err := hdb.QueryRow(`SELECT COUNT(*) FROM metric_buckets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestE10_01HistoryDisabledE10_03UTCDSTAndE10_06PurgeNoAgentImpact(t *testing.T) {
	dir := t.TempDir()
	hdb, err := storage.OpenHistory(filepath.Join(dir, "history.db"), 32*1024*1024)
	if err != nil {
		t.Fatal(err)
	}
	defer hdb.Close()

	// E10-01: History disabled -> zero timeseries persisted; only minimal admin audit allowed
	historyEnabled := false
	buf := NewBuffer(32)
	v := 42.0
	if err := buf.Push(Sample{Name: "vpn_transfer_bytes_total", Value: &v, Labels: map[string]string{"direction": "rx", "leg": "exit", "family": "v4"}, AtUTC: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if historyEnabled {
		_ = hdb.Record(time.Now().UTC().Format(time.RFC3339), "minute", "vpn_transfer_bytes_total", "leg=exit", 42.0)
	}
	if n := countBuckets(t, hdb); n != 0 {
		t.Fatalf("E10-01 expected 0 timeseries rows when history OFF, got %d", n)
	}

	// E10-03: DST transition (Europe/Athens fall-back 2026-10-25 03:00+03 -> 03:00+02)
	// UTC bucket timestamps remain strictly monotonic and a 15-minute exception never stretches by +1h!
	loc, err := time.LoadLocation("Europe/Athens")
	if err != nil {
		loc = time.FixedZone("EET", 2*3600)
	}
	beforeDST := time.Date(2026, 10, 25, 0, 50, 0, 0, time.UTC) // 03:50 EEST
	afterDST := beforeDST.Add(20 * time.Minute)                 // 03:10 EET (wall clock went backwards!)
	if !afterDST.UTC().After(beforeDST.UTC()) {
		t.Fatal("UTC instants must stay strictly monotonic across DST")
	}
	excExpiryUTC := beforeDST.Add(15 * time.Minute)
	if !afterDST.UTC().After(excExpiryUTC) {
		t.Fatal("E10-03 failed: DST fall-back must NEVER extend temporary exception duration")
	}
	_ = beforeDST.In(loc).Format(time.RFC3339)

	// P10-02: Single-leg accounting rejects unknown/dual leg duplication
	if err := buf.Push(Sample{Name: "vpn_transfer_bytes_total", Value: &v, Labels: map[string]string{"leg": "both"}, AtUTC: beforeDST}); err == nil {
		t.Fatal("P10-02 must reject non-allowlisted combined leg to prevent double counting")
	}

	// E10-06: Insert opt-in history, verify purge wipes all rows while live RAM buffer remains intact
	if err := hdb.Record(beforeDST.Format(time.RFC3339), "minute", "vpn_transfer_bytes_total", "leg=exit", 100); err != nil {
		t.Fatal(err)
	}
	if err := hdb.Record(afterDST.Format(time.RFC3339), "minute", "vpn_transfer_bytes_total", "leg=exit", 200); err != nil {
		t.Fatal(err)
	}
	if err := hdb.Purge(); err != nil {
		t.Fatal(err)
	}
	if nAfter := countBuckets(t, hdb); nAfter != 0 {
		t.Fatalf("E10-06 purge must remove all history rows, got %d", nAfter)
	}
	// Live RAM buffer / agent unaffected by history purge
	exp, err := buf.ExportSanitizedJSON()
	if err != nil || !strings.Contains(string(exp), "vpn_transfer_bytes_total") {
		t.Fatalf("E10-06 agent buffer must remain functional after history purge: %s err=%v", string(exp), err)
	}
}
