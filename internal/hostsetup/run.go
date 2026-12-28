package hostsetup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Folder holds what is needed to go back.
const Folder = "/var/lib/cavevpn-setup"

const (
	pendingFile = Folder + "/pending.json"
	lastFile    = Folder + "/last.json"
)

// Last returns the setup that was removed without its records, or nil.
func Last() *netstate.Host {
	h, err := gatewayhost.LoadHost(lastFile)
	if err != nil {
		return nil // the worst is that devices join again
	}
	return &h
}

// Pending is a setup that nobody confirmed yet.
type Pending struct {
	Boot     string         `json:"boot"`     // a restart ends it
	Applied  uint64         `json:"applied"`  // ticks since the machine started
	Until    time.Time      `json:"until"`    // to show, the timer decides
	SSH      bool           `json:"ssh"`      // it was started over SSH
	Previous *netstate.Host `json:"previous"` // nil when there was none
}

// LoadPending returns nil when nothing waits.
func LoadPending() (*Pending, error) {
	b, err := os.ReadFile(pendingFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Pending
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func saveFiles(files map[string][]byte) error {
	for name, b := range files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), nethelper.WriteFile(name, b, 0o644)); err != nil {
			return err
		}
	}
	return nil
}

func saveHost(h netstate.Host) error {
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(gatewayhost.ConfigDir, 0o755); err != nil {
		return err
	}
	return nethelper.WriteFile(gatewayhost.HostFile, append(b, '\n'), 0o644)
}

// Accepts reports whether a session may confirm. It has to be a connection
// that was opened after the change, because an older one keeps working even
// when no new one can be made.
func (p Pending) Accepts(boot string, s *Session) error {
	switch {
	case boot != p.Boot:
		return stop("restarted", "")
	case s == nil && p.SSH:
		return stop("needs-ssh", "")
	case s != nil && s.Started <= p.Applied:
		return stop("same-session", "")
	}
	return nil
}
