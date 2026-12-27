//go:build linux

package ipc

import (
	"golang.org/x/sys/unix"
)

type PeerCred struct {
	Uid int
	Pid int
}

// peerCred reads real Linux SO_PEERCRED from the Unix domain socket.
func peerCred(fd uintptr) (PeerCred, bool) {
	ucred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return PeerCred{}, false
	}
	return PeerCred{Uid: int(ucred.Uid), Pid: int(ucred.Pid)}, true
}
