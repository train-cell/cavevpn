//go:build !windows

package speed

import "net"

func whatTheSystemSays(net.Conn) string { return "nothing more" }
