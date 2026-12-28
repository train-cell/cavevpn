//go:build linux

// Command cavevpn-guard blocks the network at the start of the computer when a
// strict profile was on before the restart. systemd runs it before the network
// comes up. It needs no other program and no configuration.
package main

import (
	"fmt"
	"os"

	"github.com/train-cell/cavevpn/internal/platform/linux"
)

func main() {
	loaded, err := linux.LoadBootGuard(linux.DefaultStateDir, linux.DefaultRunDir)
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, "cavevpn-guard: could not load the guard, this computer is NOT protected")
		os.Exit(1)
	case loaded:
		fmt.Println("cavevpn-guard: network blocked until the tunnel is back")
	default:
		fmt.Println("cavevpn-guard: no strict profile, nothing to do")
	}
}
