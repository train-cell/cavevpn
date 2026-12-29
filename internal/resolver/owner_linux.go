package resolver

import (
	"os"
	"strconv"
	"syscall"
)

// ownerOf returns the user a process runs as.
func ownerOf(pid int) (uint32, bool) {
	st, err := os.Stat("/proc/" + strconv.Itoa(pid))
	if err != nil {
		return 0, false
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return s.Uid, true
}
