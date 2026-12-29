package resolver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/dns/relay"
)

// What is known about the Unbound of this computer.
const (
	ProgramMissing  = "missing"
	ProgramChecking = "checking" // it is there and has not said its version yet
	ProgramBroken   = "broken"   // it is there and does not work
	ProgramReady    = "ready"
)

// Program describes the Unbound this computer uses.
type Program struct {
	State   string
	Bundled bool
	Version string // only when it is ready
}

const (
	// versionLimit suits a slow disk, and a system that checks a new program
	// before its first start.
	versionLimit = 10 * time.Second
	// askAgain is how long a program that did not work is left alone.
	askAgain = time.Minute
)

// program remembers the last answer and which file gave it.
type program struct {
	mu     sync.Mutex
	last   Program
	file   os.FileInfo
	at     time.Time
	asking bool
}

// Program says at once what is known. A file that nobody has asked yet is asked
// in the background. Until it answers, the last known answer stays.
func (s *Service) Program() Program {
	st, err := os.Stat(s.o.Unbound)
	p := &s.program
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil || st.IsDir() {
		p.last, p.file = Program{}, nil
		return Program{State: ProgramMissing}
	}
	known := p.file != nil && os.SameFile(st, p.file) && st.ModTime().Equal(p.file.ModTime()) && st.Size() == p.file.Size()
	if known && p.last.State == ProgramBroken && time.Since(p.at) > askAgain {
		known = false
	}
	if !known && !p.asking {
		p.asking = true
		go func() {
			answer := s.askVersion()
			p.mu.Lock()
			p.last, p.file, p.at, p.asking = answer, st, time.Now(), false
			p.mu.Unlock()
		}()
	}
	if p.last.State == "" {
		return Program{State: ProgramChecking, Bundled: s.o.Bundled}
	}
	return p.last
}

var versionLine = regexp.MustCompile(`(?m)^Version ([0-9][0-9A-Za-z.+~-]{0,31})\r?$`)

func (s *Service) askVersion() Program {
	limit := s.o.patience
	if limit == 0 {
		limit = versionLimit
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.o.Unbound, "-V")
	cmd.Env, cmd.Dir, cmd.WaitDelay = []string{}, filepath.Dir(s.o.Unbound), 100*time.Millisecond
	if relay.Restrict(cmd, s.o.Account) == nil {
		if out, err := cmd.Output(); err == nil {
			if m := versionLine.FindSubmatch(out); m != nil {
				return Program{State: ProgramReady, Bundled: s.o.Bundled, Version: string(m[1])}
			}
		}
	}
	return Program{State: ProgramBroken, Bundled: s.o.Bundled}
}
