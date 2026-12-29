package nettest

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The simulated kernel says that everything works. In a program people run,
// that would be a lie.
func TestNoProgramUsesTheSimulation(t *testing.T) {
	for _, system := range []string{"linux", "darwin", "windows"} {
		c := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./...")
		c.Dir = "../../../cmd"
		c.Env = append(os.Environ(), "GOOS="+system, "CGO_ENABLED=0")
		out, err := c.Output()
		if err != nil {
			t.Fatalf("%s: %v", system, err)
		}
		if slices.ContainsFunc(strings.Fields(string(out)), func(p string) bool { return strings.HasSuffix(p, "/nettest") }) {
			t.Errorf("a program for %s contains the simulation", system)
		}
	}
}
