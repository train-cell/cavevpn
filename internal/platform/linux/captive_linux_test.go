package linux

import "testing"

func TestSignInPage(t *testing.T) {
	for state, want := range map[uint32]string{0: "?", 1: "?", 2: "true", 3: "?", 4: "false"} {
		if got := boolText(signInPage(state)); got != want {
			t.Errorf("state %d of NetworkManager says %s instead of %s", state, got, want)
		}
	}
}
