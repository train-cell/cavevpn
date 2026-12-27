//go:build !linux

package nethelper

import (
	"errors"
	"net"
)

// CallerUID exists only on Linux, where the helper runs. Everywhere else every
// caller is refused.
func CallerUID(net.Conn) (int, error) { return -1, errors.New("not supported on this system") }
