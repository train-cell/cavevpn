package api

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The public description and the server have to list the same routes.
func TestDescriptionIsComplete(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var described []string
	path := ""
	for line := range strings.Lines(string(raw)) {
		if m := regexp.MustCompile(`^  (/v1/[^:]+):`).FindStringSubmatch(line); m != nil {
			path = m[1]
		} else if m := regexp.MustCompile(`^    (get|post|put|delete):`).FindStringSubmatch(line); m != nil && path != "" {
			described = append(described, strings.ToUpper(m[1])+" "+path)
		}
	}
	served := []string{"GET /v1/self/health", "POST /v1/self/confirm"}
	for _, r := range (&Server{}).table() {
		served = append(served, r.pattern)
		if r.effect == reads && !strings.HasPrefix(r.pattern, "GET ") {
			t.Errorf("%s changes something and is treated as reading", r.pattern)
		}
	}
	slices.Sort(described)
	slices.Sort(served)
	if !slices.Equal(described, served) {
		for _, x := range served {
			if !slices.Contains(described, x) {
				t.Errorf("%s is served and not described", x)
			}
		}
		for _, x := range described {
			if !slices.Contains(served, x) {
				t.Errorf("%s is described and not served", x)
			}
		}
	}
}
