//go:build !windows

package resolver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProgram(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nothing is started as root")
	}
	path := filepath.Join(t.TempDir(), "unbound")
	runs := path + ".runs"
	put := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\necho x >> '"+runs+"'\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := NewService(Options{Unbound: path, Bundled: true})
	if p, ok := s.Program(t.Context()); ok {
		t.Fatalf("found %v", p)
	}
	put("[ \"$1\" = -V ] && printf 'Version 1.26.3\\n\\nConfigure line: --x\\nVersion 9\\n'\n")
	for range 3 {
		if p, ok := s.Program(t.Context()); !ok || p != (Program{true, "1.26.3"}) {
			t.Fatalf("%v %v", p, ok)
		}
	}
	if b, _ := os.ReadFile(runs); len(b) != 2 {
		t.Errorf("started %d times for one file", len(b)/2)
	}
	// An update of the package counts without a restart of the agent.
	put("echo 'Version 1.27.0'; # longer\n")
	if p, ok := s.Program(t.Context()); !ok || p.Version != "1.27.0" {
		t.Errorf("after the update %v %v", p, ok)
	}
	for name, body := range map[string]string{"fails": "echo 'Version 1.2'; exit 1; ##\n", "says something else": "echo hello; ###\n", "escapes": "printf 'Version 1\\033[31m\\n'; ####\n"} {
		put(body)
		if p, ok := s.Program(t.Context()); ok {
			t.Errorf("%s: %v", name, p)
		}
	}
	put("sleep 20; #####\n")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, ok := s.Program(ctx); ok || time.Since(began) > 2*time.Second {
		t.Errorf("waited %v", time.Since(began))
	}
}
