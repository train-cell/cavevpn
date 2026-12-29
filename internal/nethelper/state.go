package nethelper

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// The helper keeps its own files, readable by root only. They are what the
// machine returns to after a crash or a power cut, so every write is complete
// on disk before the next step starts.
type store struct{ dir string }

const (
	fileState   = "state.json"
	filePending = "pending.json"
	filePeers   = "peers.json"
	fileRevoked = "revoked.json"
	fileWrong   = "wrong-addresses.json"
	unfinished  = ".new-*"
)

// savedState is the last version somebody confirmed.
type savedState struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Policy        netstate.Policy          `json:"policy"`
	Held          []string                 `json:"held,omitempty"`
	Exits         map[string]netstate.Exit `json:"exits,omitempty"`
	LastSettled   *Settled                 `json:"lastSettled,omitempty"`
	Filters       map[string]Filter        `json:"filters,omitempty"`
	// Latest is the newest time ever seen. A clock that jumps back must not
	// bring an expired rule to life.
	Latest time.Time `json:"latest"`
}

// Stages of a change, written before the step they name.
const (
	stagePrepare = "preparing" // nothing a device could notice
	stageClosed  = "closed"    // affected profiles pass nothing
	stageOpen    = "open"      // the new version carries traffic
)

// savedPending exists only while a change is not settled. Finding it at start
// means the machine stopped in the middle.
type savedPending struct {
	SchemaVersion int             `json:"schemaVersion"`
	ChangeID      string          `json:"changeId"`
	Stage         string          `json:"stage"`
	Next          netstate.Policy `json:"next"`
	AppliedAt     time.Time       `json:"appliedAt,omitzero"`
}

// revokedKey is remembered for good. No restart, rollback or restored backup
// brings it back.
type revokedKey struct {
	PublicKey string    `json:"publicKey"`
	At        time.Time `json:"at"`
}

var errNoFile = errors.New("no such file")

func (s store) path(name string) string { return filepath.Join(s.dir, name) }

func (s store) read(name string, into any) error {
	b, err := os.ReadFile(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return errNoFile
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

func (s store) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFile(s.path(name), b, 0o600)
}

// sweep removes files that a power cut left half written.
func (s store) sweep() {
	left, _ := filepath.Glob(s.path(unfinished))
	for _, f := range left {
		_ = os.Remove(f)
	}
}

func (s store) remove(name string) error {
	err := os.Remove(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return syncDir(s.dir)
}

// WriteFile replaces a file so that a power cut leaves either the old or the
// new content, never a mixture.
func WriteFile(path string, b []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), unfinished)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
