package session

import (
	"errors"
	"testing"
	"time"
)

func TestT18AndE11_01To03PauseWakeCaptivePortalAndSSIDDistrust(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Strict lockdown rejects pause AND never auto-bypasses captive portal (E11-02)
	strict := State{Connected: true, StrictLockdown: true}
	if _, err := Pause(strict, 15*time.Minute, now); !errors.Is(err, ErrPauseForbiddenInStrict) {
		t.Fatalf("strict mode must reject pause: %v", err)
	}
	if st, err := OnCaptivePortalDetected(strict); !errors.Is(err, ErrCaptivePortalConflict) || !st.StrictLockdown {
		t.Fatalf("E11-02 captive portal must report conflict without relaxing strict mode: %v %+v", err, st)
	}

	// E11-01 manual pause expires during suspend -> cancelled on wake + reverify required
	manual := State{Connected: true, StrictLockdown: false}
	paused, err := Pause(manual, 15*time.Minute, now)
	if err != nil || !paused.Paused {
		t.Fatal(err)
	}
	woke := OnWake(paused, now.Add(25*time.Minute))
	if woke.Paused || !woke.ReverifyNeeded {
		t.Fatalf("E11-01 failed: pause must cancel on wake after suspend: %+v", woke)
	}

	// Restart cancels active pause even before expiry
	restarted := OnRestart(paused)
	if restarted.Paused || !restarted.ReverifyNeeded {
		t.Fatalf("restart must cancel pause to safe state: %+v", restarted)
	}

	// E11-03 identical SSID with different BSSID/gateway hash is NOT trusted
	trusted := []TrustContext{{SSID: "HomeWiFi", BSSIDOrGatewayHash: "sha256:home-real", UserConsentedTrust: true}}
	evilTwin := TrustContext{SSID: "HomeWiFi", BSSIDOrGatewayHash: "sha256:cafe-spoof", UserConsentedTrust: true}
	if IsTrustedNetwork(evilTwin, trusted) {
		t.Fatal("E11-03 failed: SSID alone must NEVER disable protection")
	}
	if !IsTrustedNetwork(trusted[0], trusted) {
		t.Fatal("exact trusted context should match")
	}
}
