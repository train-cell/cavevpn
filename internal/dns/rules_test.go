package dns

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizationIDNExactSuffixWildcardAndCNAME(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Real IDNA / Punycode normalization for Greek domain
	norm := Normalize("  Παράδειγμα.TEST. ")
	if !strings.HasPrefix(norm, "xn--") || !strings.HasSuffix(norm, ".test") {
		t.Fatalf("expected Punycode normalization, got %q", norm)
	}

	rules := []Rule{
		{Domain: "exact.test", Kind: Exact, Category: "ads", Source: "test"},
		{Domain: "tracker.test", Kind: Suffix, Category: "trackers", Source: "test"},
		{Domain: "*.wild.test", Kind: Wildcard, Category: "phishing", Source: "test"},
		{Domain: "Παράδειγμα.test", Kind: Exact, Category: "ads", Source: "idn"},
	}

	if cat, ok := Blocked(rules, "EXACT.TEST.", now); !ok || cat != "ads" {
		t.Fatalf("exact match failed: %v %q", ok, cat)
	}
	if _, ok := Blocked(rules, "sub.exact.test", now); ok {
		t.Fatal("exact rule must not match subdomain")
	}
	if cat, ok := Blocked(rules, "a.b.tracker.test", now); !ok || cat != "trackers" {
		t.Fatalf("suffix match failed: %v %q", ok, cat)
	}
	if cat, ok := Blocked(rules, "sub.wild.test", now); !ok || cat != "phishing" {
		t.Fatalf("wildcard match failed: %v %q", ok, cat)
	}
	if cat, ok := Blocked(rules, norm, now); !ok || cat != "ads" {
		t.Fatalf("IDN punycode match failed: %v %q", ok, cat)
	}
	// CNAME cloaking detection
	exp := Evaluate(rules, nil, "firstparty.example", []string{"metrics.tracker.test"}, now)
	if !exp.Blocked || exp.Category != "trackers" {
		t.Fatalf("expected CNAME block, got %+v", exp)
	}
}

func TestE06_04AllowlistNeverBypassesMalwareAndExpiryWorks(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rules := []Rule{
		{Domain: "dual.test", Kind: Suffix, Category: "ads", Source: "ads-list"},
		{Domain: "dual.test", Kind: Suffix, Category: "malware", Source: "urlhaus"},
		{Domain: "adonly.test", Kind: Suffix, Category: "ads", Source: "ads-list"},
	}
	excs := []Exception{
		{ID: "e1", Domain: "dual.test", Category: "ads", ExpiresAt: now.Add(15 * time.Minute)},
		{ID: "e2", Domain: "adonly.test", Category: "ads", ExpiresAt: now.Add(15 * time.Minute)},
	}

	// dual.test has ads exception, MUST STILL BE BLOCKED by malware with clear explanation
	eDual := Evaluate(rules, excs, "dual.test", nil, now)
	if !eDual.Blocked || eDual.Category != "malware" || len(eDual.Notes) == 0 {
		t.Fatalf("E06-04 failed: malware was bypassed or note missing: %+v", eDual)
	}

	// adonly.test is temporarily allowed before expiry, re-blocked immediately after expiry
	eAdBefore := Evaluate(rules, excs, "adonly.test", nil, now.Add(5*time.Minute))
	if eAdBefore.Blocked {
		t.Fatalf("expected adonly.test temporarily allowed: %+v", eAdBefore)
	}
	eAdAfter := Evaluate(rules, excs, "adonly.test", nil, now.Add(16*time.Minute))
	if !eAdAfter.Blocked || eAdAfter.Category != "ads" {
		t.Fatalf("expected adonly.test re-blocked after 15m expiry: %+v", eAdAfter)
	}
}

func TestE06_07LoadBundledAndMissingCategoryNeedsDownload(t *testing.T) {
	bundledDir := filepath.Join("..", "..", "data", "filters", "bundled")
	statuses, rules, err := LoadBundled(bundledDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 4 {
		t.Fatalf("expected 4 bundled categories, got %d", len(statuses))
	}
	for _, st := range statuses {
		if !st.Enabled || st.ListState != "bundled" || st.RuleCount < 50 {
			t.Fatalf("category not properly bundled: %+v", st)
		}
	}
	if len(rules) < 300 {
		t.Fatalf("expected >300 bundled rules across 4 categories, got %d", len(rules))
	}

	// Copy to temp dir and remove ads.txt -> ads MUST show needs-download & Enabled=false (E06-07)
	tmp := t.TempDir()
	entries, _ := os.ReadDir(bundledDir)
	for _, ent := range entries {
		if ent.Name() == "ads.txt" {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(bundledDir, ent.Name()))
		_ = os.WriteFile(filepath.Join(tmp, ent.Name()), b, 0o600)
	}
	st2, _, err := LoadBundled(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range st2 {
		if st.Category == "ads" && (st.Enabled || st.ListState != "needs-download") {
			t.Fatalf("E06-07 failed: missing ads list reported %+v", st)
		}
		if st.Category == "malware" && (!st.Enabled || st.ListState != "bundled") {
			t.Fatalf("other bundled categories must stay bundled: %+v", st)
		}
	}

	// RenderRPZ includes malware even if ads exception exists
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	rpz := RenderRPZ("rpz.local", rules[:5], nil, now)
	if !strings.Contains(rpz, "CNAME .") {
		t.Fatalf("unexpected RPZ output: %s", rpz)
	}
}
