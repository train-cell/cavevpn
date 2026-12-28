package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for n, text := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func has(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name()] = string(b)
	}
	if !maps.Equal(got, want) {
		t.Errorf("the folder has %v, want %v", got, want)
	}
}

func create(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func never(p string) error { return errors.New("not expected: " + p) }

func TestOnlyKnownFilesAreTakenOver(t *testing.T) {
	from := write(t, t.TempDir(), map[string]string{agentFile: "2", "cavevpn.exe": "2", "wireguard.dll": "2",
		"version.dll": "planted", "MISSING.txt": "text"})
	dir := t.TempDir()
	s, err := prepare(from, dir, create)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.apply(), s.finish(never)); err != nil {
		t.Fatal(err)
	}
	has(t, dir, map[string]string{agentFile: "2", "cavevpn.exe": "2", "wireguard.dll": "2"})
}

func TestUpgrade(t *testing.T) {
	old := map[string]string{agentFile: "1", "cavevpn.exe": "1", "wireguard.dll": "1"}
	from := write(t, t.TempDir(), map[string]string{agentFile: "2", "cavevpn.exe": "2", "unbound.exe": "2"})

	dir := write(t, t.TempDir(), old)
	s, err := prepare(from, dir, create)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, agentFile)); string(b) != "1" {
		t.Error("the running program changed before the service stopped")
	}
	if err := s.apply(); err != nil {
		t.Fatal(err)
	}
	// The new service does not start.
	if err := s.back(); err != nil {
		t.Fatal(err)
	}
	has(t, dir, old)

	if s, err = prepare(from, dir, create); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.apply(), s.finish(never)); err != nil {
		t.Fatal(err)
	}
	has(t, dir, map[string]string{agentFile: "2", "cavevpn.exe": "2", "unbound.exe": "2", "wireguard.dll": "1"})
}

func TestUpgradeThatFailsHalfway(t *testing.T) {
	old := map[string]string{agentFile: "1", "cavevpn.exe": "1"}
	dir := write(t, t.TempDir(), old)
	from := write(t, t.TempDir(), map[string]string{agentFile: "2", "cavevpn.exe": "2"})
	s, err := prepare(from, dir, create)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "cavevpn.exe"+fresh)); err != nil {
		t.Fatal(err)
	}
	if s.apply() == nil {
		t.Error("no error")
	}
	has(t, dir, old)

	// Without the agent nothing is taken over at all.
	if _, err := prepare(write(t, t.TempDir(), map[string]string{"cavevpn.exe": "3"}), dir, create); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v", err)
	}
	has(t, dir, old)
}

func TestAnInterruptedUpgradeIsEnded(t *testing.T) {
	dir := write(t, t.TempDir(), map[string]string{agentFile: "2", agentFile + former: "1", "cavevpn.exe" + former: "1", "cavevpn.exe" + fresh: "2"})
	if err := tidy(dir); err != nil {
		t.Fatal(err)
	}
	has(t, dir, map[string]string{agentFile: "2", "cavevpn.exe": "1"})
}

func TestRemove(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "Cave VPN")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{agentFile: "1", "unbound.exe": "1", "wireguard.dll" + former: "0", "notes.txt": "of the person"})
	if err := remove(dir, never); err != nil {
		t.Fatal(err)
	}
	has(t, dir, map[string]string{"notes.txt": "of the person"})
	if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(remove(dir, never), remove(dir, never)); err != nil || exists(dir) {
		t.Errorf("%v", err)
	}
}

func TestRemoveWhatIsStillRunning(t *testing.T) {
	dir := t.TempDir()
	// A folder that is not empty stands for a program that is running: it can be
	// renamed but not removed.
	busy := filepath.Join(dir, "cavevpn-setup.exe")
	if err := os.MkdirAll(filepath.Join(busy, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{agentFile: "1"})
	var later []string
	if err := remove(dir, func(p string) error { later = append(later, filepath.Base(p)); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(later) != 2 || later[0] != "cavevpn-setup.exe"+former || later[1] != filepath.Base(dir) {
		t.Errorf("left for the next start: %q", later)
	}
	if exists(busy) || exists(filepath.Join(dir, agentFile)) {
		t.Error("a program is still there under its own name")
	}
}
