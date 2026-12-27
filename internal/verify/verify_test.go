package verify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestE09_09VerifierDownDegradesWhileMismatchBlocksAndE12_06ConsentCancel(t *testing.T) {
	v := New(2 * time.Second)
	v.SetStrict(true, false)
	v.MarkLocal(true)
	v.SetConsent(true)
	v.SetExpected("10.77.99.30", "fd77:99::30")

	// Start local test HTTPS verifier
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ip":"10.77.99.30","family":"v4","tls":true}`))
	}))
	defer srv.Close()

	// Test unreachable verifier -> DEGRADED (does NOT cut Internet!)
	if _, err := v.ProbeHTTPS(context.Background(), "https://127.0.0.1:1/", "v4"); !errors.Is(err, ErrVerifierUnreachable) {
		t.Fatalf("expected ErrVerifierUnreachable, got %v", err)
	}
	if st := v.State(time.Now()); st != "DEGRADED" {
		t.Fatalf("E09-09 failed: unreachable verifier must DEGRADE, not block; got %s", st)
	}

	// Valid IP -> EXIT_ACTIVE
	if _, err := v.RecordObserved("10.77.99.30", "v4"); err != nil {
		t.Fatal(err)
	}
	if st := v.State(time.Now()); st != "EXIT_ACTIVE" {
		t.Fatalf("expected EXIT_ACTIVE, got %s", st)
	}
	// Expired probe (>90s) -> DEGRADED
	if st := v.State(time.Now().Add(120 * time.Second)); st != "DEGRADED" {
		t.Fatalf("expected DEGRADED after expiry, got %s", st)
	}

	// Mismatched IP -> EXIT_MISMATCH & BLOCKED in strict mode (E09-09)
	if _, err := v.RecordObserved("10.77.10.10", "v4"); !errors.Is(err, ErrExitMismatch) {
		t.Fatalf("expected ErrExitMismatch, got %v", err)
	}
	if st := v.State(time.Now()); st != "BLOCKED" {
		t.Fatalf("expected BLOCKED on EXIT_MISMATCH in strict mode, got %s", st)
	}

	// E12-06: revoking consent rejects subsequent probes
	v.SetConsent(false)
	if _, err := v.RecordObserved("10.77.99.30", "v4"); !errors.Is(err, ErrNoConsent) {
		t.Fatalf("expected ErrNoConsent after revoke, got %v", err)
	}
}
