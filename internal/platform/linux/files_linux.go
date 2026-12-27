package linux

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

const (
	armedFile  = "armed"  // present while a strict profile is on
	sysctlFile = "sysctl" // earlier value of the one kernel setting we may change
	keyFile    = "network-key"
	digestFile = "guard.json" // in the run directory, gone after a restart

	srcValidMark = "/proc/sys/net/ipv4/conf/all/src_valid_mark"
)

// writeFile replaces a file so that a crash leaves the old or the new content.
func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".new-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return err
	}
	return syncDir(dir)
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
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

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readTrim(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

// noted is what the last writer of the guard saw in the kernel. It lets the
// next process, also after a restart, recognise the table as unchanged.
type noted struct {
	Digest string `json:"digest"`
	Epoch  string `json:"epoch"`
}

func noteGuard(runDir string, g liveGuard) error {
	b, err := json.Marshal(noted{Digest: g.Digest, Epoch: g.Epoch})
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(runDir, digestFile), b)
}

func readNoted(runDir string) noted {
	var n noted
	b, err := os.ReadFile(filepath.Join(runDir, digestFile))
	if err == nil {
		_ = json.Unmarshal(b, &n)
	}
	return n
}

// LoadBootGuard installs the guard that was armed before the restart. The
// systemd unit runs it before the network starts. It does nothing when no
// strict profile was on.
func LoadBootGuard(stateDir, runDir string) (loaded bool, err error) {
	if !fileExists(filepath.Join(stateDir, armedFile)) {
		return false, nil
	}
	live, err := applyGuard(policy.BootGuard(), guardOptions{}, time.Now())
	if err != nil {
		return false, err
	}
	return true, noteGuard(runDir, live)
}

// identityKey makes network IDs meaningless outside this installation.
func identityKey(stateDir string) ([]byte, error) {
	path := filepath.Join(stateDir, keyFile)
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		return b, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, writeFile(path, b)
}

// allowMarkedReplies is needed where the uplink checks reverse paths strictly:
// replies from the exit would otherwise be dropped before WireGuard sees them.
func (a *Adapter) allowMarkedReplies(rec platform.Recorder) error {
	before := readTrim(srcValidMark)
	if before == "1" {
		return nil
	}
	r := platform.Resource{ID: resSysctl, Kind: "file", Previous: before, Written: "1"}
	if err := rec.Intend(r); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(a.o.StateDir, sysctlFile), []byte(before)); err != nil {
		return err
	}
	if err := os.WriteFile(srcValidMark, []byte("1"), 0o644); err != nil {
		return err
	}
	return rec.Observed(r)
}

func (a *Adapter) restoreMarkedReplies(previous string) error {
	saved := filepath.Join(a.o.StateDir, sysctlFile)
	if previous == "" {
		previous = readTrim(saved)
	}
	if previous == "0" && readTrim(srcValidMark) == "1" {
		if err := os.WriteFile(srcValidMark, []byte("0"), 0o644); err != nil {
			return err
		}
	}
	return removeFile(saved)
}

// bootID changes with every restart.
func bootID() string { return readTrim("/proc/sys/kernel/random/boot_id") }

func noSpace(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
