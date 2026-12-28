//go:build !linux && !darwin

package ipc

import "os"

type PeerCred struct {
	Uid int
	Pid int
}

// peerCred on non-Unix targets (Windows uses Named Pipe DACL + ImpersonateNamedPipeClient).
func peerCred(_ uintptr) (PeerCred, bool) {
	return PeerCred{Uid: os.Getuid(), Pid: os.Getpid()}, false
}
