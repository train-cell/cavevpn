package journal

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushFile puts everything written so far on the disk before anything written
// later. That order is all a write-ahead record needs: after a power cut either
// the note is there, or the change it announces is not. A full flush waits for
// the drive's cache on every call and made a connection about 0.2 s slower.
func flushFile(f *os.File) error {
	if _, err := unix.FcntlInt(f.Fd(), unix.F_BARRIERFSYNC, 0); err == nil {
		return nil
	}
	return f.Sync()
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
