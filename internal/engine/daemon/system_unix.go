//go:build !windows

package daemon

import (
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform/local"
)

// Prepare makes the private folder. The service manager may start the agent
// with any umask, and other accounts have to reach the socket and the files of
// the resolver, so everything private states its own mode.
func Prepare(dir string) error {
	syscall.Umask(0o022)
	// Keys are in memory, and a crash must not write them to a file.
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return err
	}
	return local.PrivateDir(dir)
}

// sinceBoot counts standby as well, unlike the clock behind Go's timers.
func sinceBoot() time.Duration {
	var t unix.Timespec
	if err := unix.ClockGettime(bootClock, &t); err != nil {
		return 0
	}
	return time.Duration(t.Nano())
}
