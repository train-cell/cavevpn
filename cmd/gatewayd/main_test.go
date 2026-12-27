package main

import (
	"strings"
	"testing"
)

func TestGatewaydRefusesNonLoopbackBind(t *testing.T) {
	if err := ensureLoopback("127.0.0.1:7879"); err != nil {
		t.Fatalf("127.0.0.1 must be allowed: %v", err)
	}
	if err := ensureLoopback("[::1]:7879"); err != nil {
		t.Fatalf("::1 must be allowed: %v", err)
	}
	for _, bad := range []string{"0.0.0.0:7879", "[::]:7879", "10.77.10.2:7879", "192.168.1.5:7879"} {
		if err := ensureLoopback(bad); err == nil {
			t.Fatalf("non-loopback bind %q MUST be refused", bad)
		}
	}
}

func TestE08_08GatewayIdentityChangeRejectedNoBypass(t *testing.T) {
	dir1 := t.TempDir()
	fp1, err := ensureInstallCert(dir1)
	if err != nil || !strings.HasPrefix(fp1, "sha256:") {
		t.Fatalf("failed to generate install cert 1: %v %q", err, fp1)
	}
	dir2 := t.TempDir()
	fp2, err := ensureInstallCert(dir2)
	if err != nil || fp1 == fp2 {
		t.Fatalf("two distinct installations must produce distinct fingerprints: %q vs %q", fp1, fp2)
	}
	if err := verifyPinnedIdentity(fp1, fp1); err != nil {
		t.Fatalf("matching pinned identity must pass: %v", err)
	}
	err = verifyPinnedIdentity(fp1, fp2)
	if err == nil || !strings.Contains(err.Error(), "GATEWAY_IDENTITY_CHANGED") || !strings.Contains(err.Error(), "no override permitted") {
		t.Fatalf("E08-08 expected hard refusal on changed identity without bypass, got: %v", err)
	}
}
