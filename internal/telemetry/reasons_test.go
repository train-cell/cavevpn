package telemetry

import "testing"

// A person reads in the history why something happened. "Internal error" for a
// reason that has words of its own would hide exactly that.
func TestReasonsWithWordsStayInTheHistory(t *testing.T) {
	for _, code := range []string{"", "GUARD_TAMPERED", "TUNNEL_SILENT", "NO_NETWORK", "CAPTIVE_PORTAL", "SECRET_STORE_LOCKED", "NO_SAFE_EXIT", "UPDATE_REJECTED"} {
		if got := known(code); got != code {
			t.Errorf("%s became %s", code, got)
		}
	}
	for _, text := range []string{"dial udp 203.0.113.7:51820: refused", "Exit of Ann", "SOMETHING_NEW"} {
		if got := known(text); got != "INTERNAL" {
			t.Errorf("%q was kept as %q", text, got)
		}
	}
}
