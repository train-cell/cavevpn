package resolver

import "golang.org/x/sys/unix"

// ownerOf returns the user a process runs as.
func ownerOf(pid int) (uint32, bool) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(p.Proc.P_pid) != pid {
		return 0, false
	}
	return p.Eproc.Ucred.Uid, true
}
