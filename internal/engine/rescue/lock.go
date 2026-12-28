package rescue

import (
	"errors"
	"io"
	"os"
	"time"
)

// ErrHeld means that another process looks after the network of this computer.
var ErrHeld = errors.New("another process holds the network")

// Files next to the journal.
const (
	LockFile    = "lock"
	JournalFile = "journal"
)

// Lock makes this process the only one that may change the network. The agent
// holds it for as long as it runs. The system lets go of it when the process
// ends, however it ends.
func Lock(path string, wait time.Duration) (io.Closer, error) {
	// Child processes do not inherit the file, so one that outlives a killed
	// agent does not keep the lock.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(wait); ; time.Sleep(50 * time.Millisecond) {
		if err = tryLock(f); err == nil {
			return f, nil
		}
		if !errors.Is(err, ErrHeld) || !time.Now().Before(end) {
			f.Close()
			return nil, err
		}
	}
}
