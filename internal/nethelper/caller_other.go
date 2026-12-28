//go:build !linux

package nethelper

import (
	"errors"
	"net"
)

// callerUID exists only on Linux, where the helper runs. Everywhere else every
// caller is refused.
func callerUID(net.Conn) (int, error) { return -1, errors.New("not supported on this system") }
