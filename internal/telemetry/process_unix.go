//go:build unix

package telemetry

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func ownUse() process {
	var use syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &use) != nil {
		return process{}
	}
	cpu := time.Duration(use.Utime.Nano() + use.Stime.Nano())
	if runtime.GOOS == "linux" {
		// The second number is the memory in RAM, in pages.
		if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
			if parts := strings.Fields(string(raw)); len(parts) > 1 {
				if pages, err := strconv.ParseUint(parts[1], 10, 64); err == nil {
					return process{cpu, pages * uint64(os.Getpagesize()), true}
				}
			}
		}
	}
	return process{cpu, goMemory(), true}
}
