// Package filters implements the safe filter-list update cycle (P06-03, T07,
// E06-05): HTTPS-only allowlisted origins, SSRF private-IP rejection, max size
// and redirect limits, sudden rule-count drop guard, SHA-256 verification, and
// atomic swap preserving the last known good version on any failure.
package filters

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
)

const (
	MaxDownloadBytes    = 8 * 1024 * 1024 // 8 MiB hard cap
	MaxRedirects        = 2
	MaxRuleDropFraction = 0.50 // reject sudden >50% rule collapse (corrupt upstream)
)

var (
	ErrOriginRejected = errors.New("filter source origin not allowlisted or non-HTTPS")
	ErrSSRFBlocked    = errors.New("SSRF guard: private/loopback host forbidden for filter download")
	ErrSizeExceeded   = errors.New("filter download exceeds maximum allowed size")
	ErrCorruptPack    = errors.New("corrupt, empty, or anomalous filter pack rejected; previous list retained")
)

type Source struct {
	Category string
	URL      string
	License  string
}

type Pack struct {
	Category string
	Version  string
	Hash     string
	Rules    []string
}

type Store struct {
	mu           sync.Mutex
	allowedHosts map[string]bool
	last         map[string]*Pack
}

func New() *Store {
	return &Store{
		allowedHosts: map[string]bool{
			"raw.githubusercontent.com": true,
			"cdn.jsdelivr.net":          true,
			"urlhaus.abuse.ch":          true,
		},
		last: map[string]*Pack{},
	}
}

// ValidateOrigin enforces HTTPS-only, allowlisted domain, and SSRF protection.
func (s *Store) ValidateOrigin(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return ErrOriginRejected
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return ErrSSRFBlocked
		}
		return ErrOriginRejected
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return ErrSSRFBlocked
	}
	if !s.allowedHosts[host] {
		return fmt.Errorf("%w: %s", ErrOriginRejected, host)
	}
	return nil
}

func Hash(rules []string) string {
	h := sha256.New()
	for _, r := range rules {
		h.Write([]byte(r))
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Update atomically replaces a category pack ONLY if non-empty, size-bounded,
// SHA-256 verified, and free of anomalous >50% rule-count collapse (E06-05).
// Any failure retains the previous valid version untouched.
func (s *Store) Update(p Pack) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(p.Rules) == 0 {
		return fmt.Errorf("%w: empty ruleset", ErrCorruptPack)
	}
	totalBytes := 0
	for _, r := range p.Rules {
		totalBytes += len(r) + 1
		if totalBytes > MaxDownloadBytes {
			return ErrSizeExceeded
		}
	}
	if Hash(p.Rules) != p.Hash {
		return fmt.Errorf("%w: hash mismatch", ErrCorruptPack)
	}
	if prev, ok := s.last[p.Category]; ok && len(prev.Rules) >= 10 {
		minAllowed := int(float64(len(prev.Rules)) * (1.0 - MaxRuleDropFraction))
		if len(p.Rules) < minAllowed {
			return fmt.Errorf("%w: rule count collapsed from %d to %d", ErrCorruptPack, len(prev.Rules), len(p.Rules))
		}
	}
	cp := p
	cp.Rules = append([]string(nil), p.Rules...)
	s.last[p.Category] = &cp
	return nil
}

func (s *Store) Current(cat string) *Pack {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last[cat]
}
