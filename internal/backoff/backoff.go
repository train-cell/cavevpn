// Package backoff decides whether and when a failed connection is tried again.
package backoff

import "time"

// Schedule is the wait after each failure in a row.
var Schedule = []time.Duration{1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second}

// Trying again cannot help with these. A person has to change something, or
// the network has to.
var final = map[string]bool{
	"PERMISSION_DENIED": true, "POLICY_MANAGED": true, "PROFILE_UNSUPPORTED": true, "NO_SAFE_EXIT": true,
	"INVALID_REQUEST": true, "NOT_FOUND": true, "CONFLICT": true, "STORAGE_FULL": true, "NOT_IMPLEMENTED": true,
	"EXIT_MISMATCH": true, "EXIT_IP_UNCONFIRMED": true, "EXIT_REMOVED": true, "RESTORE_CONFLICT": true,
	"SECRET_STORE_LOCKED": true, "SECRET_MISSING": true, "UPDATE_REJECTED": true,
	"DNS_PORT_IN_USE": true, "DNS_PROGRAM_MISSING": true, "DNS_PROVIDER_UNTRUSTED": true, "FILTER_NOT_WORKING": true,
}

// ShouldRetry reports whether waiting may help.
func ShouldRetry(reason string) bool { return !final[reason] }

// Delay returns the wait after the given number of failures in a row, starting
// with 1. jitter from 0 to 1 adds up to a fifth. After the last step it returns
// false: from then on only a person or a network change starts a new attempt.
func Delay(failures int, jitter float64) (time.Duration, bool) {
	if failures < 1 || failures > len(Schedule) {
		return 0, false
	}
	d := Schedule[failures-1]
	return d + time.Duration(float64(d)*0.2*min(max(jitter, 0), 1)), true
}
