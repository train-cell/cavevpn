// Package backoff implements BE-04 / P05-06 reconnect backoff (1, 2, 4, 8, 16,
// 30s with <=20% deterministic jitter, max 6 retries), terminal non-retryable
// error classification (permission denied, bad key, invalid config), and
// suspend/resume recovery without silent exit switching.
package backoff

import (
	"time"
)

var Schedule = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	16 * time.Second,
	30 * time.Second,
}

const MaxRetries = 6

// ShouldRetry returns false for terminal errors that must NEVER auto-retry (BE-04).
func ShouldRetry(reasonCode string) bool {
	switch reasonCode {
	case "PERMISSION_DENIED", "POLICY_MANAGED", "PROFILE_UNSUPPORTED", "EXIT_MISMATCH", "UPDATE_REJECTED":
		return false
	default:
		return true
	}
}

// Delay returns the bounded delay for attempt (0..5) with up to +20% jitter
// driven by deterministic jitterFrac in [0.0, 1.0]. Returns (0, false) after 6 failures.
func Delay(attempt int, jitterFrac float64) (time.Duration, bool) {
	if attempt < 0 || attempt >= MaxRetries {
		return 0, false
	}
	if jitterFrac < 0 {
		jitterFrac = 0
	}
	if jitterFrac > 1 {
		jitterFrac = 1
	}
	base := Schedule[attempt]
	extra := time.Duration(float64(base) * 0.20 * jitterFrac)
	return base + extra, true
}
