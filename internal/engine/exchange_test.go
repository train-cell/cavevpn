package engine

import (
	"testing"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/storage"
)

// The minute of a new version of an exit is over at the moment when a person
// confirms it. The one from before comes back only while its key is there.
func TestVersionFromBeforeComesBackOnlyWithItsKey(t *testing.T) {
	version := func(secret string) storage.Exit {
		return storage.Exit{Exit: contracts.Exit{ExitID: "x", Label: secret}, SecretRef: secret}
	}
	for state, want := range map[string]string{policyPending: "old", policyConfirmed: "new"} {
		e := &Engine{}
		e.m.exits, e.m.policy = map[string]*exit{}, storage.PolicyRevision{ID: "change", State: state}
		e.m.put(version("new"))
		old := version("old")
		gone, ok := e.returnExit("change", &old)
		if got := e.m.exits["x"].SecretRef; got != want || ok != (want == "old") || (len(gone) > 0) != ok {
			t.Errorf("%s: the exit has the key %q, %v goes, and the way back is open: %v", state, got, gone, ok)
		}
	}
}
