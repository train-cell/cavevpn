package speed

import "golang.org/x/sys/unix"

// queued is what the other side has not confirmed yet.
func queued(fd uintptr, _ int64) int64 {
	n, err := unix.IoctlGetInt(int(fd), unix.SIOCOUTQ)
	if err != nil {
		return 0
	}
	return int64(n)
}
