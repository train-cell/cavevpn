package contracts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAllFixturesAndCommandsRoundtrip(t *testing.T) {
	fxDir := filepath.Join("..", "..", "packages", "contracts", "v1", "fixtures")

	rawSnap, err := os.ReadFile(filepath.Join(fxDir, "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap Snapshot
	if err := json.Unmarshal(rawSnap, &snap); err != nil {
		t.Fatalf("snapshot decode: %v", err)
	}
	if snap.State != "CHECKING" || snap.Checks.Tunnel != "pass" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	rawEv, err := os.ReadFile(filepath.Join(fxDir, "event.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ev StreamEvent
	if err := json.Unmarshal(rawEv, &ev); err != nil {
		t.Fatalf("event decode: %v", err)
	}
	if ev.Sequence != 83 {
		t.Fatalf("expected seq 83, got %d", ev.Sequence)
	}

	rawCmds, err := os.ReadFile(filepath.Join(fxDir, "commands-all.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cmds []json.RawMessage
	if err := json.Unmarshal(rawCmds, &cmds); err != nil {
		t.Fatal(err)
	}
	if len(cmds) != len(CommandKind) {
		t.Fatalf("expected a fixture for all %d commands, got %d", len(CommandKind), len(cmds))
	}
	for i, c := range cmds {
		env, err := DecodeEnvelope(c)
		if err != nil {
			t.Fatalf("cmd %d failed: %v", i, err)
		}
		out, _ := json.Marshal(env)
		if _, err := DecodeEnvelope(out); err != nil {
			t.Fatalf("cmd %d roundtrip failed: %v", i, err)
		}
	}
}

func TestE01_01RejectsFutureSchemaVersion(t *testing.T) {
	_, err := DecodeEnvelope([]byte(`{"schemaVersion":2,"requestId":"r1","command":"core.snapshot","payload":{}}`))
	if err == nil {
		t.Fatal("expected rejection for schemaVersion 2")
	}
}
