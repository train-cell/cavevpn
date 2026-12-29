package speed

import "golang.org/x/sys/unix"

// queued is what the other side has not confirmed yet.
func queued(fd uintptr, _ int64) int64 {
	n, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_NWRITE)
	if err != nil {
		return 0
	}
	return int64(n)
}
