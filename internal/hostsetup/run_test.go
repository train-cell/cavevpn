package hostsetup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// A plan is made from the setup in force. When that is another one by the time
// the plan is carried out, the plan is worth nothing.
func TestAPlanForAnotherSetupIsRefused(t *testing.T) {
	file := filepath.Join(t.TempDir(), "host.json")
	p, err := Make(server(), Options{Role: "exit"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	other := p.Host
	other.ListenPort++
	put := func(h netstate.Host) *netstate.Host {
		b, err := json.Marshal(h)
		if err == nil {
			err = os.WriteFile(file, b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		now, err := current(file) // as a plan reads it
		if err != nil || now == nil {
			t.Fatal(now, err)
		}
		return now
	}
	refused := func(err error) bool {
		problem, ok := IsProblem(err)
		return ok && problem.Code == "changed-meanwhile"
	}
	if err := stillCurrent(nil, file); err != nil {
		t.Errorf("no setup before and now: %v", err)
	}
	before := put(p.Host)
	if err := stillCurrent(before, file); err != nil {
		t.Errorf("the same setup: %v", err)
	}
	if err := stillCurrent(nil, file); !refused(err) {
		t.Errorf("somebody set the machine up: %v", err)
	}
	put(other)
	if err := stillCurrent(before, file); !refused(err) {
		t.Errorf("another setup: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := stillCurrent(before, file); !refused(err) {
		t.Errorf("the setup was removed: %v", err)
	}
}
