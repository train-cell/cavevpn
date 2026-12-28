//go:build darwin

package ipc

import (
	"golang.org/x/sys/unix"
)

type PeerCred struct {
	Uid int
	Pid int
}

// peerCred reads real macOS LOCAL_PEERCRED + LOCAL_PEERPID from the Unix socket.
func peerCred(fd uintptr) (PeerCred, bool) {
	xu, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return PeerCred{}, false
	}
	pid, _ := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	return PeerCred{Uid: int(xu.Uid), Pid: pid}, true
}
