// Package session implements daily-use network rules, timed pause (5/15/30m),
// suspend/wake cancellation (E11-01), captive portal conflict (E11-02), and
// SSID-alone distrust (E11-03) (P11-01, T18).
package session

import (
	"errors"
	"time"
)

var (
	ErrPauseForbiddenInStrict = errors.New("pause is forbidden while strict lockdown is active")
	ErrBadPauseDuration       = errors.New("pause duration must be 5, 15, or 30 minutes")
	ErrCaptivePortalConflict  = errors.New("captive portal detected under strict protection: explicit user decision required, zero auto-bypass")
)

type TrustContext struct {
	SSID               string
	BSSIDOrGatewayHash string // NEVER trust SSID alone (E11-03)
	UserConsentedTrust bool
}

type State struct {
	Connected       bool
	StrictLockdown  bool
	Paused          bool
	PauseEndUTC     time.Time
	ReverifyNeeded  bool
	CaptiveConflict bool
}

// IsTrustedNetwork enforces E11-03: an identical SSID with a different BSSID/
// gateway fingerprint is NOT trusted and NEVER disables a protection rule.
func IsTrustedNetwork(cur TrustContext, trusted []TrustContext) bool {
	if !cur.UserConsentedTrust || cur.BSSIDOrGatewayHash == "" {
		return false
	}
	for _, t := range trusted {
		if t.SSID == cur.SSID && t.BSSIDOrGatewayHash == cur.BSSIDOrGatewayHash && t.UserConsentedTrust {
			return true
		}
	}
	return false
}

// Pause allows 5, 15, or 30 minute pause ONLY in compatible manual mode (not strict).
func Pause(s State, d time.Duration, now time.Time) (State, error) {
	if s.StrictLockdown {
		return s, ErrPauseForbiddenInStrict
	}
	if d != 5*time.Minute && d != 15*time.Minute && d != 30*time.Minute {
		return s, ErrBadPauseDuration
	}
	s.Paused = true
	s.PauseEndUTC = now.UTC().Add(d)
	return s, nil
}

// OnWake enforces E11-01: if suspend outlived the pause, cancel pause immediately
// and require visible re-verification.
func OnWake(s State, now time.Time) State {
	if s.Paused && now.UTC().After(s.PauseEndUTC) {
		s.Paused = false
		s.PauseEndUTC = time.Time{}
		s.ReverifyNeeded = true
	}
	return s
}

// OnRestart always cancels any active pause back to safe state (Section 6).
func OnRestart(s State) State {
	s.Paused = false
	s.PauseEndUTC = time.Time{}
	s.ReverifyNeeded = true
	return s
}

// OnCaptivePortalDetected enforces E11-02: never bypasses strict protection automatically.
func OnCaptivePortalDetected(s State) (State, error) {
	if s.StrictLockdown {
		s.CaptiveConflict = true
		return s, ErrCaptivePortalConflict
	}
	s.CaptiveConflict = true
	return s, nil
}
