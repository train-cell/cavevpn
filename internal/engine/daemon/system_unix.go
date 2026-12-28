//go:build !windows

package daemon

import (
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// prepare makes the private folder. The service manager may start the agent
// with any umask, and other accounts have to reach the socket and the files of
// the resolver, so everything private states its own mode.
func prepare(dir string) error {
	syscall.Umask(0o022)
	// Keys are in memory, and a crash must not write them to a file.
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if s, ok := st.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Geteuid() {
		return os.ErrPermission // somebody else could change what is in it
	}
	return os.Chmod(dir, 0o700)
}

// sinceBoot counts standby as well, unlike the clock behind Go's timers.
func sinceBoot() time.Duration {
	var t unix.Timespec
	if err := unix.ClockGettime(bootClock, &t); err != nil {
		return 0
	}
	return time.Duration(t.Nano())
}
