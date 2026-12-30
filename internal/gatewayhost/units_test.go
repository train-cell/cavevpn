package gatewayhost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A core dump holds all of a program's memory, and Go's own report of a crash
// holds the arguments of its functions. Both can be a key, so the services that
// stay running leave neither.
func TestServicesLeaveNoSecretWhenTheyBreak(t *testing.T) {
	folder := filepath.Join("..", "..", "deploy", "linux")
	files, err := filepath.Glob(filepath.Join(folder, "*.service"))
	if err != nil || len(files) == 0 {
		t.Fatal("no services", err)
	}
	running := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(raw), "\n")
		if slices.Contains(lines, "Type=oneshot") {
			continue
		}
		running++
		if !slices.Contains(lines, "LimitCORE=0") {
			t.Errorf("%s may leave its memory on the disk", filepath.Base(f))
		}
		ours := strings.Contains(string(raw), "\nExecStart=/usr/lib/cavevpn/")
		if ours && !slices.Contains(lines, "Environment=GOTRACEBACK=none") {
			t.Errorf("%s prints the arguments of its functions", filepath.Base(f))
		}
	}
	if running < 3 {
		t.Errorf("only %d services were looked at", running)
	}
}
