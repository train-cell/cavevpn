package telemetry

import (
	"syscall"
	"time"
)

func ownUse() process {
	var created, ended, kernel, user syscall.Filetime
	self, err := syscall.GetCurrentProcess()
	if err != nil || syscall.GetProcessTimes(self, &created, &ended, &kernel, &user) != nil {
		return process{}
	}
	// Filetime counts steps of 100 ns.
	span := func(f syscall.Filetime) time.Duration {
		return time.Duration(int64(f.HighDateTime)<<32|int64(f.LowDateTime)) * 100
	}
	return process{span(kernel) + span(user), goMemory(), true}
}
