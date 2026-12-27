package metrics

import (
	"strings"
	"testing"
	"time"
)

func TestPrivacyAllowlistCanariesResetGapAndHistogramMerge(t *testing.T) {
	b := NewBuffer(16)
	v := 1024.0

	// E10-05 canaries MUST be rejected before entering buffer or exports
	canaries := []struct {
		k, val string
	}{
		{"peer_id", "CANARY_PEER_9981"},
		{"domain", "canary-secret-site.test"},
		{"ip", "203.0.113.77"},
		{"ssid", "CANARY_HOME_WIFI"},
		{"error", "CANARY_RAW_ERR"},
	}
	for _, c := range canaries {
		if err := b.Push(Sample{Name: "vpn_tunnel_up", Value: &v, Labels: map[string]string{c.k: c.val}, AtUTC: time.Now()}); err == nil {
			t.Fatalf("canary label %s=%s MUST be rejected", c.k, c.val)
		}
	}

	// Valid sample accepted
	if err := b.Push(Sample{Name: "vpn_transfer_bytes_total", Value: &v, Labels: map[string]string{"direction": "rx", "leg": "exit", "family": "v4"}, AtUTC: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	exp, err := b.ExportSanitizedJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range canaries {
		if strings.Contains(string(exp), c.val) {
			t.Fatalf("E10-05 canary leaked into export: %s", c.val)
		}
	}

	// E10-02 counter reset returns gap (ok=false), NEVER negative or huge Mbps
	if _, ok := ComputeMbps(500000, 100, 5.0); ok {
		t.Fatal("counter reset must yield gap sample")
	}
	if mbps, ok := ComputeMbps(1_000_000, 2_000_000, 2.0); !ok || mbps != 4.0 {
		t.Fatalf("expected 4.0 Mbps, got %v (ok=%v)", mbps, ok)
	}

	// E10-04 missing / zero denominator DNS block ratio returns ok=false
	zero := uint64(0)
	if _, ok := BlockRatio(&zero, &zero); ok {
		t.Fatal("zero queries must not divide by zero")
	}
	if _, ok := BlockRatio(nil, &zero); ok {
		t.Fatal("missing RPZ counter must report N/A")
	}

	// Histogram merge before quantile
	h1 := Histogram{Bounds: []float64{10, 50, 100}, Counts: []uint64{4, 4, 2, 0}}
	h2 := Histogram{Bounds: []float64{10, 50, 100}, Counts: []uint64{6, 2, 2, 0}}
	m, err := MergeHistograms(h1, h2)
	if err != nil {
		t.Fatal(err)
	}
	p50, total, ok := m.Quantile(0.50)
	if !ok || total != 20 || p50 != 10 {
		t.Fatalf("unexpected merged p50: val=%v total=%d ok=%v", p50, total, ok)
	}
}
