//go:build linux

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Whoever stands at the console has nothing but these words. The test reads
// the source of the helper, so a new reason cannot stay a bare code.
func TestEveryReasonHasWords(t *testing.T) {
	// The console cannot cause these.
	own := map[string]bool{"INVALID_REQUEST change": true, "INVALID_REQUEST needs-confirmation": true, "INTERNAL route": true}
	files, err := filepath.Glob("../../internal/nethelper/*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Skip("the source is not here")
		}
		for _, m := range regexp.MustCompile(`fail\("([A-Z_]+)", *"([a-z-]+)"\)`).FindAllStringSubmatch(string(b), -1) {
			seen++
			reason := m[1] + " " + m[2]
			_, whole := problems[reason]
			_, code := problems[m[1]]
			// A code alone is enough where it always means one thing.
			single := m[1] == "NO_SAFE_EXIT" || m[1] == "DNS_UNAVAILABLE" || m[1] == "UPDATE_REJECTED"
			if !whole && !(single && code) && !own[reason] {
				t.Errorf("%s: %q has no words", filepath.Base(f), reason)
			}
		}
	}
	if seen < 20 {
		t.Fatalf("only %d reasons were found, the pattern no longer fits", seen)
	}
	for reason, text := range problems {
		if text[0] == "" || text[1] == "" || strings.ContainsAny(text[0]+text[1], "!\u2014\u2013") {
			t.Errorf("%s: %q", reason, text)
		}
	}
}
