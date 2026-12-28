//go:build !windows

package resolver

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/train-cell/cavevpn/internal/dns/relay"
)

const pidFile = "pid"

// Sweep ends the resolvers of an agent that was killed, and removes what they
// left in dir. A process number may belong to somebody else by now, so only a
// process of the account that exists for this resolver is ended.
func Sweep(dir string, a *relay.Account) {
	left, _ := filepath.Glob(filepath.Join(dir, "resolver-*"))
	for _, d := range left {
		b, _ := os.ReadFile(filepath.Join(d, pidFile))
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 && a != nil {
			if uid, ok := ownerOf(pid); ok && uid == a.UID {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		_ = os.RemoveAll(d)
	}
}
