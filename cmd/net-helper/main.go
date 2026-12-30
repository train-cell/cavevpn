//go:build linux

// net-helper is the only privileged program of a gateway or exit server. It
// changes WireGuard, routing, nftables and the resolvers, and it accepts a
// short list of typed requests on a local socket from root and from the
// gateway daemon. It has no network listener and never runs a shell.
package main

import (
	"fmt"
	"os"

	"github.com/train-cell/cavevpn/internal/crash"
)

func main() {
	defer crash.Report()
	crash.Signals()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "net-helper:", err)
		os.Exit(1)
	}
}
