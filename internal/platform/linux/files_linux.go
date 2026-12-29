package linux

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

const (
	armedFile  = "armed"  // present while a strict profile is on
	sysctlFile = "sysctl" // earlier value of the one kernel setting we may change
	keyFile    = "network-key"
	digestFile = "guard.json" // in the run directory, gone after a restart

	srcValidMark = "/proc/sys/net/ipv4/conf/all/src_valid_mark"
)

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
	// Next is the table that was on its way. Whoever wrote this may have ended
	// before or after the kernel got it, so both tables are ours.
	Next string `json:"next,omitempty"`
}

func (n noted) knows(digest string) bool {
	return digest != "" && (digest == n.Digest || digest == n.Next)
}

func (n noted) write(runDir string) error {
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return local.WriteFile(filepath.Join(runDir, digestFile), b)
}

// moment is where a test ends this process. Outside of tests nothing happens.
var moment = func(string) {}

// putGuard replaces the guard and notes what it looks like, so that this process
// can end at any moment without its guard becoming somebody else's. A note that
// cannot be written is no reason to leave the computer open: the guard is set
// first, and unnoted says it afterwards.
func putGuard(runDir string, g policy.Guard, o guardOptions, now time.Time) (live liveGuard, unnoted, err error) {
	live, err = applyGuard(g, o, now, func(before liveGuard, next string) {
		n := readNoted(runDir)
		if n == (noted{}) || n.knows(before.Digest) {
			n = noted{Digest: before.Digest, Epoch: before.Epoch}
		}
		// Otherwise somebody else has changed the table that is there, and it does
		// not become ours by being replaced a moment later.
		n.Next = next
		if n.write(runDir) != nil {
			// The old note would call the new table somebody else's.
			_ = local.RemoveFile(filepath.Join(runDir, digestFile))
		}
		moment("announced")
	})
	if err != nil {
		return live, nil, err
	}
	moment("set")
	unnoted = noted{Digest: live.Digest, Epoch: live.Epoch}.write(runDir)
	moment("noted")
	return live, unnoted, nil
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
	_, unnoted, err := putGuard(runDir, policy.BootGuard(), guardOptions{}, time.Now())
	if err != nil {
		return false, err
	}
	return true, unnoted
}

// markedReplies says whether a kernel setting has to change. That is so where
// the uplink checks reverse paths: replies from the exit would otherwise be
// dropped before WireGuard sees them.
func markedReplies(f Facts) (platform.Resource, bool) {
	before := readTrim(srcValidMark)
	return platform.Resource{ID: resSysctl, Kind: "file", Previous: before, Written: "1"}, f.RestrictedRPF && before != "1"
}

// allowMarkedReplies makes the change that markedReplies asked for and that is
// on record by now.
func (a *Adapter) allowMarkedReplies(r platform.Resource, rec platform.Recorder) error {
	// The note lives in a folder that a restart empties, because a restart also
	// takes the setting back. So the note alone says whether it is still ours.
	if err := local.WriteFile(filepath.Join(a.o.RunDir, sysctlFile), []byte(r.Previous)); err != nil {
		return err
	}
	if err := os.WriteFile(srcValidMark, []byte("1"), 0o644); err != nil {
		return err
	}
	return rec.Observed(r)
}

func (a *Adapter) restoreMarkedReplies() error {
	saved := filepath.Join(a.o.RunDir, sysctlFile)
	if readTrim(saved) == "0" && readTrim(srcValidMark) == "1" {
		if err := os.WriteFile(srcValidMark, []byte("0"), 0o644); err != nil {
			return err
		}
	}
	return local.RemoveFile(saved)
}

// bootID changes with every restart.
func bootID() string { return readTrim("/proc/sys/kernel/random/boot_id") }

func noSpace(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
