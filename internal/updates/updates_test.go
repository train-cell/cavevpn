package updates

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
)

func TestE10_07BadSignatureDowngradeActiveVPNDeferAndE13_02Rollback(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mgr := New(pub, "0.1.0", 1, true)

	body := []byte("cavevpn-release-0.2.0-payload")
	good := Package{Channel: "app", Version: "0.2.0", SchemaVersion: 1, Body: body, SHA256: Digest(body), Signature: Sign(priv, body)}

	// 1. Bad signature rejected -> current stays 0.1.0
	badSig := good
	badSig.Signature = make([]byte, ed25519.SignatureSize)
	if err := mgr.Install(badSig, true); !errors.Is(err, ErrUpdateRejected) || mgr.Current() != "0.1.0" {
		t.Fatalf("bad signature must be UPDATE_REJECTED: %v", err)
	}

	// 2. Downgrade (0.0.9) rejected -> current stays 0.1.0
	older := Package{Channel: "app", Version: "0.0.9", SchemaVersion: 1, Body: body, SHA256: Digest(body), Signature: Sign(priv, body)}
	if err := mgr.Install(older, true); !errors.Is(err, ErrUpdateRejected) || mgr.Current() != "0.1.0" {
		t.Fatalf("downgrade must be UPDATE_REJECTED: %v", err)
	}

	// 3. Valid package while VPN is active defers cleanly without interrupting tunnel
	mgr.SetVPNActive(true)
	if err := mgr.Install(good, false); !errors.Is(err, ErrDeferActiveVPN) || mgr.Current() != "0.1.0" {
		t.Fatalf("active VPN must defer install: %v", err)
	}

	// 4. Explicit user timing installs 0.2.0, and E13-02 rollback restores 0.1.0
	mgr.SetVPNActive(false)
	if err := mgr.Install(good, true); err != nil || mgr.Current() != "0.2.0" {
		t.Fatalf("valid install failed: %v cur=%s", err, mgr.Current())
	}
	if prev := mgr.Rollback(); prev != "0.1.0" || mgr.Current() != "0.1.0" {
		t.Fatalf("rollback failed: %s", prev)
	}

	// 5. D-05 disabled manager rejects all updates honestly
	disabled := New(nil, "0.1.0", 1, false)
	if err := disabled.Verify(good); !errors.Is(err, ErrUpdateRejected) {
		t.Fatalf("disabled updater must reject: %v", err)
	}
}
