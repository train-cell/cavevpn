package speed

import (
	"fmt"
	"net"
	"syscall"
)

// whatTheSystemSays is for whoever has to find out why the count is wrong and
// has no Windows at hand.
func whatTheSystemSays(c net.Conn) (all string) {
	raw, err := c.(syscall.Conn).SyscallConn()
	if err != nil {
		return err.Error()
	}
	if err := raw.Control(func(fd uintptr) {
		i, err := infoOf(fd)
		all = fmt.Sprintf("%+v %v", i, err)
	}); err != nil {
		return err.Error()
	}
	return all
}
