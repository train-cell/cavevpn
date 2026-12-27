package backoff

import (
	"testing"
	"time"
)

func TestBE04BackoffScheduleJitterCapAndNonRetryable(t *testing.T) {
	for i := 0; i < MaxRetries; i++ {
		d0, ok := Delay(i, 0.0)
		d1, ok1 := Delay(i, 1.0)
		if !ok || !ok1 {
			t.Fatalf("attempt %d should be retryable", i)
		}
		if d0 != Schedule[i] {
			t.Fatalf("base delay mismatch at %d: %v", i, d0)
		}
		if d1 > time.Duration(float64(Schedule[i])*1.20)+time.Millisecond {
			t.Fatalf("jitter exceeded 20%% at %d: %v", i, d1)
		}
	}
	if _, ok := Delay(MaxRetries, 0.5); ok {
		t.Fatal("attempt 6 must stop retrying and wait for user/network event")
	}
	for _, nonRet := range []string{"PERMISSION_DENIED", "PROFILE_UNSUPPORTED", "EXIT_MISMATCH"} {
		if ShouldRetry(nonRet) {
			t.Fatalf("%s must not auto-retry", nonRet)
		}
	}
	if !ShouldRetry("AGENT_UNREACHABLE") {
		t.Fatal("transient error should retry")
	}
}
