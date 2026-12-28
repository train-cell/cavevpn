//go:build !windows

package resolver

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Nothing here depends on how fast this computer is: a program answers when the
// test lets it, and the test waits for as long as it takes.
func TestProgram(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nothing is started as root")
	}
	dir := t.TempDir()
	path, gate, runs := filepath.Join(dir, "unbound"), filepath.Join(dir, "gate"), filepath.Join(dir, "runs")
	put := func(body string) {
		t.Helper()
		// A new file, like the one an update brings.
		next := path + ".new"
		if err := os.WriteFile(next, []byte("#!/bin/sh\necho x >> '"+runs+"'\nwhile [ ! -e '"+gate+"' ]; do sleep 0.02; done\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, path); err != nil {
			t.Fatal(err)
		}
	}
	open := func() { _ = os.WriteFile(gate, nil, 0o600) }
	shut := func() { _ = os.Remove(gate) }
	s := NewService(Options{Unbound: path, Bundled: true, patience: time.Hour})
	settled := func() Program {
		t.Helper()
		for {
			p := s.Program()
			s.program.mu.Lock()
			asking := s.program.asking
			s.program.mu.Unlock()
			if !asking {
				return p
			}
			if t.Context().Err() != nil {
				t.Fatal("no answer")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	last := func() Program { settled(); return s.Program() }

	if p := s.Program(); p != (Program{State: ProgramMissing}) {
		t.Fatalf("without a file: %+v", p)
	}
	put("[ \"$1\" = -V ] && printf 'Version 1.26.3\\n\\nConfigure line: --x\\nVersion 9\\n'\n")
	for range 5 {
		if p := s.Program(); p != (Program{State: ProgramChecking, Bundled: true}) {
			t.Fatalf("before it answers: %+v", p)
		}
	}
	open()
	first := Program{ProgramReady, true, "1.26.3"}
	if p := last(); p != first {
		t.Fatalf("%+v", p)
	}
	for range 5 {
		s.Program()
	}
	if b, _ := os.ReadFile(runs); len(b) != 2 {
		t.Errorf("started %d times for one file", len(b)/2)
	}

	// After an update of the package the old answer stays until the new one is there.
	shut()
	put("echo 'Version 1.27.0'\n")
	for range 5 {
		if p := s.Program(); p != first {
			t.Errorf("during the update: %+v", p)
		}
	}
	open()
	if p := last(); p != (Program{ProgramReady, true, "1.27.0"}) {
		t.Errorf("after the update: %+v", p)
	}

	broken := Program{State: ProgramBroken, Bundled: true}
	for name, body := range map[string]string{"fails": "echo 'Version 1.2'; exit 1\n", "says something else": "echo hello\n", "escapes": "printf 'Version 1\\033[31m\\n'\n"} {
		put(body)
		if p := last(); p != broken {
			t.Errorf("%s: %+v", name, p)
		}
	}
	// It is asked again later, because the reason may have been the computer.
	put("test -e '" + gate + ".2' && echo 'Version 1.28.0'\n")
	if p := last(); p != broken {
		t.Errorf("%+v", p)
	}
	_ = os.WriteFile(gate+".2", nil, 0o600)
	if p := last(); p != broken {
		t.Errorf("asked again at once: %+v", p)
	}
	s.program.mu.Lock()
	s.program.at = time.Now().Add(-2 * askAgain)
	s.program.mu.Unlock()
	if p := last(); p.Version != "1.28.0" {
		t.Errorf("never asked again: %+v", p)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if p := s.Program(); p != (Program{State: ProgramMissing}) {
		t.Errorf("after it was removed: %+v", p)
	}
}

func TestProgramThatNeverAnswers(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nothing is started as root")
	}
	path := filepath.Join(t.TempDir(), "unbound")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 3600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := NewService(Options{Unbound: path, patience: 50 * time.Millisecond})
	for s.Program().State == ProgramChecking {
		time.Sleep(5 * time.Millisecond)
	}
	if p := s.Program(); p != (Program{State: ProgramBroken}) {
		t.Errorf("%+v", p)
	}
}

// A new program can need seconds for its first answer. Until then a person can
// still change their mind, and nothing stays behind.
func TestCancelWhileUnboundStarts(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nothing is started as root")
	}
	dir := t.TempDir()
	path, started := filepath.Join(dir, "unbound"), filepath.Join(dir, "started")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho $$ > '"+started+"'\nexec sleep 3600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := NewService(Options{Unbound: path, Dir: filepath.Join(dir, "run"), Addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	defer s.Stop()
	ctx, cancel := context.WithCancel(t.Context())
	var began time.Time
	go func() {
		for {
			if _, err := os.Stat(started); err == nil {
				began = time.Now()
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	p, _ := LookupProvider("quad9-secured")
	if err := s.Start(ctx, p, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(began); took > startLimit/2 {
		t.Errorf("it went on for %v", took)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "run", "resolver-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
