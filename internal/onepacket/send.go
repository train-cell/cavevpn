// Package onepacket sends single packets on a connected socket.
package onepacket

import (
	"errors"
	"net"
	"net/netip"
)

// ErrCount says that the system reported another length than it was given.
var ErrCount = errors.New("the system did not take the packet as it was")

// Send writes one packet. When the packet filter of macOS 15 stops it, the kernel
// can answer with more bytes than it got. Write of the standard library ends the
// whole program then, because no kernel may do that. A stopped packet is an error
// here, like on every other system.
func Send(c net.Conn, b []byte) error {
	u, ok := c.(*net.UDPConn)
	if !ok {
		_, err := c.Write(b)
		return err
	}
	n, _, err := u.WriteMsgUDPAddrPort(b, nil, netip.AddrPort{})
	if err == nil && n != len(b) {
		return ErrCount
	}
	return err
}
