// Package verify implements real opt-in HTTPS egress IP verification (P09-04,
// E09-09, E12-06): strictly separates local tunnel/route/DNS evidence from
// external IP verification, supports custom CA bundles (lab) and system roots,
// forbids HTTP redirects, enforces short timeouts, cancels in-flight probes
// immediately on consent withdrawal (E12-06), degrades to DEGRADED on
// unreachable verifier while keeping Internet up, and blocks strict mode on
// confirmed EXIT_MISMATCH.
package verify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

var (
	ErrNoConsent           = errors.New("VERIFIER_UNREACHABLE: external IP verification consent not granted")
	ErrVerifierUnreachable = errors.New("VERIFIER_UNREACHABLE: endpoint did not respond in time")
	ErrExitMismatch        = errors.New("EXIT_MISMATCH: observed egress IP differs from expected exit IP")
)

type ProbeResponse struct {
	IP     string `json:"ip"`
	Family string `json:"family"`
	TLS    bool   `json:"tls"`
}

type Evidence struct {
	LocalOK      bool
	ObservedV4   string
	ObservedV6   string
	VerifiedAt   time.Time
	LastMismatch bool
	ExternalErr  string
}

type Verifier struct {
	mu           sync.Mutex
	consent      bool
	strict       bool
	blockOnNoIP  bool // default FALSE per section 7 ("Διακοπή χωρίς επιβεβαίωση IP" κλειστή εξ ορισμού)
	deadline     time.Duration
	staleAfter   time.Duration
	expectV4     string
	expectV6     string
	caBundlePath string
	cancelActive context.CancelFunc
	ev           Evidence
}

func New(deadline time.Duration) *Verifier {
	if deadline <= 0 {
		deadline = 5 * time.Second
	}
	return &Verifier{
		deadline:   deadline,
		staleAfter: 90 * time.Second,
	}
}

func (v *Verifier) SetCABundle(path string) {
	v.mu.Lock()
	v.caBundlePath = path
	v.mu.Unlock()
}

func (v *Verifier) SetStrict(strict, blockOnNoIP bool) {
	v.mu.Lock()
	v.strict = strict
	v.blockOnNoIP = blockOnNoIP
	v.mu.Unlock()
}

// SetConsent toggles opt-in external probing; revoking consent cancels any
// in-flight probe immediately and clears cached external IP (E12-06).
func (v *Verifier) SetConsent(on bool) {
	v.mu.Lock()
	v.consent = on
	if !on {
		if v.cancelActive != nil {
			v.cancelActive()
			v.cancelActive = nil
		}
		v.ev.ObservedV4 = ""
		v.ev.ObservedV6 = ""
		v.ev.VerifiedAt = time.Time{}
	}
	v.mu.Unlock()
}

func (v *Verifier) SetExpected(ipV4, ipV6 string) {
	v.mu.Lock()
	v.expectV4 = ipV4
	v.expectV6 = ipV6
	v.mu.Unlock()
}

func (v *Verifier) MarkLocal(ok bool) {
	v.mu.Lock()
	v.ev.LocalOK = ok
	v.mu.Unlock()
}

// ProbeHTTPS executes a real TLS-validated HTTPS GET (no redirects, strict JSON
// schema) for a single IP family ("v4" or "v6").
func (v *Verifier) ProbeHTTPS(ctx context.Context, url string, family string) (ProbeResponse, error) {
	v.mu.Lock()
	if !v.consent {
		v.mu.Unlock()
		return ProbeResponse{}, ErrNoConsent
	}
	caPath := v.caBundlePath
	timeout := v.deadline
	pctx, cancel := context.WithTimeout(ctx, timeout)
	v.cancelActive = cancel
	v.mu.Unlock()
	defer func() {
		cancel()
		v.mu.Lock()
		v.cancelActive = nil
		v.mu.Unlock()
	}()

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caPath != "" {
		pemBytes, err := os.ReadFile(caPath)
		if err != nil {
			return ProbeResponse{}, fmt.Errorf("%w: %v", ErrVerifierUnreachable, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return ProbeResponse{}, fmt.Errorf("%w: invalid CA bundle", ErrVerifierUnreachable)
		}
		tlsCfg.RootCAs = pool
	}

	dialer := &net.Dialer{Timeout: timeout}
	network := "tcp4"
	if family == "v6" {
		network = "tcp6"
	}
	tr := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(c context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(c, network, addr)
		},
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects forbidden on IP verifier")
		},
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, url, nil)
	if err != nil {
		return ProbeResponse{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		v.mu.Lock()
		v.ev.ExternalErr = "VERIFIER_UNREACHABLE"
		v.mu.Unlock()
		return ProbeResponse{}, fmt.Errorf("%w: %v", ErrVerifierUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ProbeResponse{}, fmt.Errorf("%w: status %d", ErrVerifierUnreachable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return ProbeResponse{}, fmt.Errorf("%w: %v", ErrVerifierUnreachable, err)
	}
	var pr ProbeResponse
	if err := json.Unmarshal(body, &pr); err != nil || net.ParseIP(pr.IP) == nil {
		return ProbeResponse{}, fmt.Errorf("%w: invalid verifier schema", ErrVerifierUnreachable)
	}

	// Re-check consent in case it was withdrawn while request was in flight (E12-06)
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.consent {
		return ProbeResponse{}, ErrNoConsent
	}
	return v.recordLocked(pr.IP, family)
}

// RecordObserved applies an observed IP from a test or HTTPS probe.
func (v *Verifier) RecordObserved(ip, family string) (ProbeResponse, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.consent {
		return ProbeResponse{}, ErrNoConsent
	}
	return v.recordLocked(ip, family)
}

func (v *Verifier) recordLocked(ip, family string) (ProbeResponse, error) {
	pr := ProbeResponse{IP: ip, Family: family, TLS: true}
	v.ev.VerifiedAt = time.Now().UTC()
	v.ev.ExternalErr = ""
	if family == "v6" {
		v.ev.ObservedV6 = ip
		if v.expectV6 != "" && ip != v.expectV6 {
			v.ev.LastMismatch = true
			return pr, ErrExitMismatch
		}
	} else {
		v.ev.ObservedV4 = ip
		if v.expectV4 != "" && ip != v.expectV4 {
			v.ev.LastMismatch = true
			return pr, ErrExitMismatch
		}
	}
	v.ev.LastMismatch = false
	return pr, nil
}

// State evaluates protection state strictly per section 7 & E09-09:
//   - Missing local proofs -> BLOCKED
//   - Confirmed EXIT_MISMATCH -> BLOCKED (strict) / ERROR (manual)
//   - Missing/expired/unreachable external verifier while local proofs hold ->
//     DEGRADED (keeps Internet up unless user explicitly enabled blockOnNoIP!)
func (v *Verifier) State(now time.Time) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.ev.LocalOK {
		return "BLOCKED"
	}
	if v.ev.LastMismatch {
		if v.strict {
			return "BLOCKED"
		}
		return "ERROR"
	}
	if !v.consent {
		return "EXIT_ACTIVE" // local proofs valid; external verification unconsented (reported separately)
	}
	if v.ev.ExternalErr != "" || v.ev.VerifiedAt.IsZero() || now.After(v.ev.VerifiedAt.Add(v.staleAfter)) {
		if v.strict && v.blockOnNoIP {
			return "BLOCKED"
		}
		return "DEGRADED"
	}
	return "EXIT_ACTIVE"
}
