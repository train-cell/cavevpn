//go:build linux || darwin

package enginetest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

// The agent is killed at every step of the exchange, or the whole computer goes
// down. The server from before is there again, with the only key that is left,
// and applications got nowhere else.
func TestProcessKilledWhileAnExitIsExchanged(t *testing.T) {
	ready := prepared(t)
	connected := func(t *testing.T, die string) (m *machine, a *app, exit string) {
		m = ready.copy(t)
		spared := filepath.Join(m.dir, "spared")
		if err := os.WriteFile(spared, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		m.start(die)
		a = m.app()
		a.until("OFF")
		a.wantOp(a.connect("p1"), "ok", "")
		exit = a.ask("exits.list", set{})["items"].([]any)[0].(map[string]any)["exitId"].(string)
		if err := os.Remove(spared); err != nil {
			t.Fatal(err)
		}
		return m, a, exit
	}
	goesTo := func(m *machine, a *app, exit, server, label string) {
		m.t.Helper()
		a.until("EXIT_ACTIVE")
		if got := m.computer().Tunnel; got != server || a.label(exit) != label {
			m.t.Errorf("the exit is %s, at %s", a.label(exit), got)
		}
		m.sealed()
		n := 0
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if n = len(newSecretFiles(filepath.Join(m.dir, "secrets"), "").m); n == 1 {
				return
			}
		}
		m.t.Errorf("%d keys for one exit", n)
	}

	probe, a, exit := connected(t, "")
	before := len(probe.lines("computer.calls"))
	a.exchange(exit, wg(berlin, ""))
	a.wantOp(a.op(running(a.snap().Operation)), "ok", "")
	steps := []string{"Secret"}
	for _, s := range probe.lines("computer.calls")[before:] {
		if !slices.Contains(steps, s) {
			steps = append(steps, s)
		}
	}
	if len(steps) < 12 {
		t.Fatalf("only %v", steps)
	}
	a.ask("policy.confirm", set{"changeId": a.waits()})
	probe.kill()
	probe.start("")
	goesTo(probe, probe.app(), exit, berlin, "Moved")
	probe.stop()

	for _, step := range steps {
		t.Run(strings.ReplaceAll(step, "/", "-"), func(t *testing.T) {
			t.Parallel()
			for _, power := range []bool{false, true} {
				m, a, exit := connected(t, step)
				b, _ := json.Marshal(a.newVersion(exit, wg(berlin, "")))
				base := a.snap().Revision
				// It dies before or after the answer, both are fine.
				_, _ = a.c.Do(context.Background(), contracts.Envelope{Command: "exits.save", Payload: b, IdempotencyKey: "exchange-and-die", ExpectedRevision: &base})
				if how := m.ended(); how != "killed" {
					t.Fatalf("it ended with %s\n%s", how, m.out)
				}
				if n := len(newSecretFiles(filepath.Join(m.dir, "secrets"), "").m); n != 2 {
					t.Errorf("%d keys at that moment, so nothing is left to clean up", n)
				}
				if power {
					m.powerCut()
				}
				m.start("")
				goesTo(m, m.app(), exit, athens, "Athens")
				m.stop()
			}
		})
	}
}
