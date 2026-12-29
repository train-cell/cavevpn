//go:build !windows

package resolver

import (
	"os"

	"github.com/train-cell/cavevpn/internal/dns/relay"
)

// giveGroup lets the resolver read its own files without owning them, so it
// cannot change its configuration.
func giveGroup(a *relay.Account, paths ...string) error {
	if a == nil {
		return nil
	}
	for _, p := range paths {
		if err := os.Chown(p, 0, int(a.GID)); err != nil {
			return err
		}
	}
	return nil
}
