package resolver

import (
	"os"
	"path/filepath"

	"github.com/train-cell/cavevpn/internal/dns/relay"
)

const pidFile = "pid"

// Sweep removes what the resolvers of a killed agent left in dir. Windows ends
// the processes themselves together with the agent.
func Sweep(dir string, _ *relay.Account) {
	left, _ := filepath.Glob(filepath.Join(dir, "resolver-*"))
	for _, d := range left {
		_ = os.RemoveAll(d)
	}
}
