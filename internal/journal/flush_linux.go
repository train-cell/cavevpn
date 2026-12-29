package journal

import (
	"os"

	"golang.org/x/sys/unix"
)

// flushFile skips the file times, which nobody reads and which cost an extra
// disk write.
func flushFile(f *os.File) error { return unix.Fdatasync(int(f.Fd())) }

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
