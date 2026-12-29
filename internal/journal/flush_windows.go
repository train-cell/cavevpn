package journal

import "os"

func flushFile(f *os.File) error { return f.Sync() }

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
