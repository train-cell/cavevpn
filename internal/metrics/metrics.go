// Package metrics implements the closed Section 7 observability contract
// (P10-01..03, P10-06, T10, E10-01..06):
//   - Strictly allowlisted 16 metric names and closed label sets (NEVER peer ID,
//     IP, URL, DNS name, SSID, BSSID, MAC, hostname, app name, file path, key,
//     or raw error strings).
//   - Monotonic Mbps computation with counter-reset gap detection (E10-02).
//   - Safe DNS block ratio (divide-by-zero & missing RPZ protection — E10-04).
//   - Histogram bucket merging BEFORE p50/p95 computation with sample counts.
//   - RAM-only default session ring buffer; opt-in UTC aggregates + purge.
package metrics

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

var AllowedNames = map[string]string{
	"vpn_tunnel_up":                   "ratio",
	"vpn_handshake_age_seconds":       "seconds",
	"vpn_transfer_bytes_total":        "bytes",
	"vpn_connect_duration_seconds":    "seconds",
	"vpn_reconnects_total":            "count",
	"vpn_probe_duration_seconds":      "seconds",
	"vpn_probe_failures_total":        "count",
	"vpn_dns_queries_total":           "count",
	"vpn_dns_blocked_total":           "count",
	"vpn_dns_lookup_duration_seconds": "seconds",
	"vpn_firewall_drops_total":        "count",
	"vpn_protection_check":            "ratio",
	"vpn_policy_rollbacks_total":      "count",
	"vpn_filter_age_seconds":          "seconds",
	"vpn_process_cpu_seconds_total":   "seconds",
	"vpn_memory_bytes":                "bytes",
}

var allowedLabelValues = map[string]map[string]bool{
	"direction": {"rx": true, "tx": true},
	"leg":       {"local": true, "exit": true},
	"family":    {"v4": true, "v6": true},
	"outcome":   {"ok": true, "error": true, "timeout": true},
}

type Sample struct {
	Name   string            `json:"name"`
	Value  *float64          `json:"value"` // nil = unknown / gap (never fake 0)
	Unit   string            `json:"unit"`
	Labels map[string]string `json:"labels,omitempty"`
	AtUTC  time.Time         `json:"atUtc"`
}

func Validate(s Sample) error {
	if _, ok := AllowedNames[s.Name]; !ok {
		return fmt.Errorf("unknown metric %q", s.Name)
	}
	for k, v := range s.Labels {
		vals, ok := allowedLabelValues[k]
		if !ok {
			return fmt.Errorf("forbidden label key %q (privacy allowlist)", k)
		}
		if !vals[v] {
			return fmt.Errorf("forbidden label value %q for %q", v, k)
		}
	}
	return nil
}

// ComputeMbps calculates 8 * deltaBytes / deltaSeconds / 1_000_000 on a monotonic
// clock. Returns (0, false) on counter reset (cur < prev) or invalid dt (E10-02).
func ComputeMbps(prevBytes, curBytes uint64, deltaSec float64) (float64, bool) {
	if curBytes < prevBytes || deltaSec <= 0 || math.IsNaN(deltaSec) || math.IsInf(deltaSec, 0) {
		return 0, false // gap sample: never negative or huge wraparound spike
	}
	delta := float64(curBytes - prevBytes)
	return (8.0 * delta) / deltaSec / 1_000_000.0, true
}

// BlockRatio returns blocked/total percentage ONLY when both counters are present
// and total > 0 (E10-04: avoids divide-by-zero and distinguishes N/A from 0%).
func BlockRatio(queries, blocked *uint64) (float64, bool) {
	if queries == nil || blocked == nil || *queries == 0 || *blocked > *queries {
		return 0, false
	}
	return (float64(*blocked) / float64(*queries)) * 100.0, true
}

type Histogram struct {
	Bounds []float64 // upper inclusive bounds (sorted ascending)
	Counts []uint64  // len == len(Bounds)+1 (last is +Inf)
}

func MergeHistograms(hists ...Histogram) (Histogram, error) {
	if len(hists) == 0 {
		return Histogram{}, fmt.Errorf("no histograms")
	}
	out := Histogram{
		Bounds: append([]float64(nil), hists[0].Bounds...),
		Counts: make([]uint64, len(hists[0].Counts)),
	}
	for _, h := range hists {
		if len(h.Counts) != len(out.Counts) {
			return Histogram{}, fmt.Errorf("incompatible bucket schemas")
		}
		for i, c := range h.Counts {
			out.Counts[i] += c
		}
	}
	return out, nil
}

// Quantile estimates p (e.g. 0.50 or 0.95) over merged buckets and returns total count.
func (h Histogram) Quantile(p float64) (val float64, total uint64, ok bool) {
	for _, c := range h.Counts {
		total += c
	}
	if total == 0 {
		return 0, 0, false
	}
	target := uint64(math.Ceil(p * float64(total)))
	var cum uint64
	for i, c := range h.Counts {
		cum += c
		if cum >= target {
			if i < len(h.Bounds) {
				return h.Bounds[i], total, true
			}
			return h.Bounds[len(h.Bounds)-1], total, true
		}
	}
	return 0, total, false
}

type Buffer struct {
	mu      sync.Mutex
	samples []Sample
	optIn   bool
	max     int
}

func NewBuffer(max int) *Buffer {
	if max <= 0 {
		max = 256
	}
	return &Buffer{max: max}
}

func (b *Buffer) SetOptIn(on bool) {
	b.mu.Lock()
	b.optIn = on
	b.mu.Unlock()
}

func (b *Buffer) OptIn() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.optIn
}

func (b *Buffer) Push(s Sample) error {
	if err := Validate(s); err != nil {
		return err
	}
	s.Unit = AllowedNames[s.Name]
	s.AtUTC = s.AtUTC.UTC()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.samples = append(b.samples, s)
	if len(b.samples) > b.max {
		b.samples = b.samples[1:]
	}
	return nil
}

func (b *Buffer) All() []Sample {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Sample(nil), b.samples...)
}

func (b *Buffer) Purge() {
	b.mu.Lock()
	b.samples = nil
	b.mu.Unlock()
}

// ExportSanitizedJSON returns strictly allowlisted JSON for user preview/export (E10-05).
func (b *Buffer) ExportSanitizedJSON() ([]byte, error) {
	samples := b.All()
	sort.Slice(samples, func(i, j int) bool { return samples[i].AtUTC.Before(samples[j].AtUTC) })
	return json.MarshalIndent(map[string]any{
		"schemaVersion": 1,
		"historyOptIn":  b.OptIn(),
		"sampleCount":   len(samples),
		"samples":       samples,
	}, "", "  ")
}
