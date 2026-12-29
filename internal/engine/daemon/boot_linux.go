package daemon

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

const bootClock = unix.CLOCK_BOOTTIME

// bootID is a new random text at every start of the computer.
func bootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b)), err
}
