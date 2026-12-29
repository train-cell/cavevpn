//go:build !linux && !windows

package relay

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// harden refuses to run as root and turns core dumps off.
func harden() error {
	if os.Geteuid() == 0 || os.Getuid() == 0 {
		return errors.New("the relay must not run as root")
	}
	return unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{})
}
