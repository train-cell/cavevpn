// Package dns implements DNS filter list loading, domain normalization
// (lowercase, trailing dot, real IDNA/Punycode), exact/suffix/wildcard/CNAME
// matching, non-bypassable malware precedence (E06-04), temporary exceptions
// with strict UTC expiry, bundled manifest verification with needs-download
// fallback (E06-07), Unbound RPZ generation, and local "Why blocked?" Explain().
package dns

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

type Kind string

const (
	Exact    Kind = "exact"
	Suffix   Kind = "suffix"
	Wildcard Kind = "wildcard"
)

type Rule struct {
	Domain   string
	Kind     Kind
	Category string // ads | trackers | phishing | malware | personal
	Source   string
	Expires  time.Time // zero = permanent
}

type Exception struct {
	ID        string
	Domain    string
	Category  string // e.g. "ads" (NEVER bypasses "malware" — E06-04)
	ExpiresAt time.Time
}

type CategoryStatus struct {
	Category      string `json:"category"`
	Enabled       bool   `json:"enabled"`
	ListState     string `json:"listState"` // bundled | downloaded | needs-download | failed
	Source        string `json:"source,omitempty"`
	License       string `json:"license,omitempty"`
	Version       string `json:"version,omitempty"`
	Hash          string `json:"hash,omitempty"`
	RuleCount     int    `json:"ruleCount"`
	LastGoodFetch string `json:"lastGoodFetch,omitempty"`
}

type ManifestEntry struct {
	Category  string `json:"category"`
	File      string `json:"file"`
	Source    string `json:"source"`
	License   string `json:"license"`
	Version   string `json:"version"`
	UpdatedAt string `json:"updatedAt"`
	RuleCount int    `json:"ruleCount"`
	SHA256    string `json:"sha256"`
}

type Manifest struct {
	SchemaVersion int             `json:"schemaVersion"`
	Bundled       []ManifestEntry `json:"bundled"`
}

type Explanation struct {
	Query       string   `json:"query"`
	Normalized  string   `json:"normalized"`
	Blocked     bool     `json:"blocked"`
	Category    string   `json:"category,omitempty"`
	Source      string   `json:"source,omitempty"`
	MatchedRule string   `json:"matchedRule,omitempty"`
	Notes       []string `json:"notes,omitempty"`
	Action      string   `json:"action"`
}

// Normalize canonicalizes domains: trims whitespace, strips trailing dot,
// lowercases, and converts Unicode IDNs to ASCII Punycode (RFC 5891).
func Normalize(d string) string {
	d = strings.TrimSpace(d)
	d = strings.TrimSuffix(d, ".")
	d = strings.ToLower(d)
	if d == "" {
		return ""
	}
	if ascii, err := idna.Lookup.ToASCII(d); err == nil && ascii != "" {
		return strings.ToLower(ascii)
	}
	return d
}

// Match checks whether query q matches rule r (exact, suffix, or wildcard).
func Match(r Rule, q string) bool {
	qn := Normalize(q)
	dn := Normalize(r.Domain)
	if qn == "" || dn == "" {
		return false
	}
	switch r.Kind {
	case Exact:
		return qn == dn
	case Suffix:
		return qn == dn || strings.HasSuffix(qn, "."+dn)
	case Wildcard:
		dn = strings.TrimPrefix(dn, "*.")
		return qn == dn || strings.HasSuffix(qn, "."+dn)
	default:
		return false
	}
}

// Evaluate checks a domain (plus optional CNAME chain targets) against rules
// and temporary allowlist exceptions at time `now` (UTC).
// Precedence:
//  1. Malware ALWAYS wins — an `ads` or other category allowlist NEVER bypasses malware (E06-04).
//  2. Phishing > Personal > Trackers > Ads.
//  3. Active (unexpired) allowlist exceptions exempt matching non-malware categories.
func Evaluate(rules []Rule, exceptions []Exception, query string, cnames []string, now time.Time) Explanation {
	norm := Normalize(query)
	candidates := append([]string{norm}, cnames...)
	exp := Explanation{Query: query, Normalized: norm, Action: "allow"}

	priority := map[string]int{
		"malware":  5,
		"phishing": 4,
		"personal": 3,
		"trackers": 2,
		"ads":      1,
	}

	var matched []Rule
	for _, cand := range candidates {
		for _, r := range rules {
			if !r.Expires.IsZero() && now.After(r.Expires) {
				continue
			}
			if Match(r, cand) {
				matched = append(matched, r)
			}
		}
	}
	if len(matched) == 0 {
		return exp
	}

	// Check if any matched rule is malware -> NON-BYPASSABLE (E06-04)
	var malwareRule *Rule
	for i := range matched {
		if matched[i].Category == "malware" {
			malwareRule = &matched[i]
			break
		}
	}
	if malwareRule != nil {
		// Check if user had an ads exception so we explain why malware still won
		for _, ex := range exceptions {
			if now.Before(ex.ExpiresAt) && Normalize(ex.Domain) == norm {
				exp.Notes = append(exp.Notes, fmt.Sprintf("exception(%s) ignored: malware protection cannot be bypassed", ex.Category))
			}
		}
		exp.Blocked = true
		exp.Category = "malware"
		exp.Source = malwareRule.Source
		exp.MatchedRule = malwareRule.Domain
		exp.Action = "keep_blocked_malware"
		return exp
	}

	// Filter out rules exempted by active allowlist exceptions
	var remaining []Rule
	for _, r := range matched {
		exempt := false
		for _, ex := range exceptions {
			if !ex.ExpiresAt.IsZero() && now.After(ex.ExpiresAt) {
				continue
			}
			exDom := Normalize(ex.Domain)
			if (exDom == norm || strings.HasSuffix(norm, "."+exDom)) && (ex.Category == r.Category || ex.Category == "all") {
				exempt = true
				exp.Notes = append(exp.Notes, fmt.Sprintf("allowed by temporary exception %s (expires %s)", ex.ID, ex.ExpiresAt.UTC().Format(time.RFC3339)))
				break
			}
		}
		if !exempt {
			remaining = append(remaining, r)
		}
	}
	if len(remaining) == 0 {
		exp.Blocked = false
		exp.Action = "allowed_by_exception"
		return exp
	}

	best := remaining[0]
	for _, r := range remaining[1:] {
		if priority[r.Category] > priority[best.Category] {
			best = r
		}
	}
	exp.Blocked = true
	exp.Category = best.Category
	exp.Source = best.Source
	exp.MatchedRule = best.Domain
	exp.Action = "temporary_exception_15m_available"
	return exp
}

// Blocked is a convenience wrapper returning (category, isBlocked).
func Blocked(rules []Rule, q string, now time.Time) (string, bool) {
	e := Evaluate(rules, nil, q, nil, now)
	return e.Category, e.Blocked
}

// LoadBundled loads and SHA-256 verifies all bundled category snapshots from dir.
// If any category file is missing or corrupt (E06-07), that category is marked
// `needs-download` with Enabled=false — NEVER falsely marked active.
func LoadBundled(dir string) ([]CategoryStatus, []Rule, error) {
	manPath := filepath.Join(dir, "manifest.json")
	rawMan, err := os.ReadFile(manPath)
	if err != nil {
		return nil, nil, err
	}
	var man Manifest
	if err := json.Unmarshal(rawMan, &man); err != nil {
		return nil, nil, err
	}

	var statuses []CategoryStatus
	var allRules []Rule
	for _, entry := range man.Bundled {
		st := CategoryStatus{
			Category:      entry.Category,
			Source:        entry.Source,
			License:       entry.License,
			Version:       entry.Version,
			Hash:          entry.SHA256,
			LastGoodFetch: entry.UpdatedAt,
		}
		fp := filepath.Join(dir, entry.File)
		data, err := os.ReadFile(fp)
		if err != nil {
			st.Enabled = false
			st.ListState = "needs-download"
			statuses = append(statuses, st)
			continue
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != entry.SHA256 {
			st.Enabled = false
			st.ListState = "failed"
			statuses = append(statuses, st)
			continue
		}
		count := 0
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			dom := Normalize(line)
			if dom == "" {
				continue
			}
			allRules = append(allRules, Rule{
				Domain:   dom,
				Kind:     Suffix,
				Category: entry.Category,
				Source:   entry.Source,
			})
			count++
		}
		if count == 0 {
			st.Enabled = false
			st.ListState = "needs-download"
		} else {
			st.Enabled = true
			st.ListState = "bundled"
			st.RuleCount = count
		}
		statuses = append(statuses, st)
	}
	return statuses, allRules, nil
}

// RenderRPZ renders active rules (excluding active non-malware exceptions) to
// an Unbound-compatible Response Policy Zone (RPZ) file.
func RenderRPZ(zoneName string, rules []Rule, exceptions []Exception, now time.Time) string {
	var b strings.Builder
	b.WriteString("$TTL 60\n")
	b.WriteString(fmt.Sprintf("@ IN SOA localhost. root.localhost. %d 3600 900 86400 60\n", now.UTC().Unix()))
	b.WriteString("@ IN NS localhost.\n")
	seen := map[string]bool{}
	for _, r := range rules {
		if !r.Expires.IsZero() && now.After(r.Expires) {
			continue
		}
		d := Normalize(r.Domain)
		if d == "" || seen[d] {
			continue
		}
		// Check if exempted (only for non-malware)
		if r.Category != "malware" {
			exempt := false
			for _, ex := range exceptions {
				if now.Before(ex.ExpiresAt) && Normalize(ex.Domain) == d && (ex.Category == r.Category || ex.Category == "all") {
					exempt = true
					break
				}
			}
			if exempt {
				continue
			}
		}
		seen[d] = true
		b.WriteString(fmt.Sprintf("%s CNAME .\n", d))
		if r.Kind == Suffix || r.Kind == Wildcard {
			b.WriteString(fmt.Sprintf("*.%s CNAME .\n", d))
		}
	}
	return b.String()
}
