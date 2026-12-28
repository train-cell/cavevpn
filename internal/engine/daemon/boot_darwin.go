package daemon

import "golang.org/x/sys/unix"

const bootClock = unix.CLOCK_MONOTONIC // goes on during sleep on this system

// bootID is a new random text at every start of the computer.
func bootID() (string, error) { return unix.Sysctl("kern.bootsessionuuid") }
