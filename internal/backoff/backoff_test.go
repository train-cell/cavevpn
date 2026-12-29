package backoff

import (
	"testing"
	"time"
)

func TestDelay(t *testing.T) {
	want := []time.Duration{1, 2, 4, 8, 16, 30}
	for i, w := range want {
		w *= time.Second
		if d, ok := Delay(i+1, 0); !ok || d != w {
			t.Errorf("after %d failures: %v %v", i+1, d, ok)
		}
		if d, _ := Delay(i+1, 7); d != w+w/5 {
			t.Errorf("after %d failures with full jitter: %v", i+1, d)
		}
	}
	for _, n := range []int{-1, 0, 7} {
		if _, ok := Delay(n, 0); ok {
			t.Errorf("%d failures got another attempt", n)
		}
	}
}

func TestShouldRetry(t *testing.T) {
	for _, r := range []string{"PERMISSION_DENIED", "PROFILE_UNSUPPORTED", "EXIT_MISMATCH", "DNS_PORT_IN_USE"} {
		if ShouldRetry(r) {
			t.Errorf("%s is tried again", r)
		}
	}
	for _, r := range []string{"NO_HANDSHAKE", "TIMEOUT", "NO_NETWORK", "DNS_PROVIDER_UNREACHABLE", "BUSY"} {
		if !ShouldRetry(r) {
			t.Errorf("%s is given up", r)
		}
	}
}
