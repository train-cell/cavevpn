//go:build !windows

package relay

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

const rootDir = "/"

// Account is who the child processes run as.
type Account struct{ UID, GID uint32 }

// FindAccount returns the first of the names that exists here.
func FindAccount(names ...string) (*Account, error) {
	for _, n := range names {
		u, err := user.Lookup(n)
		if err != nil {
			continue
		}
		uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
		gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
		if err1 == nil && err2 == nil && uid != 0 {
			return &Account{uint32(uid), uint32(gid)}, nil
		}
	}
	return nil, errors.New("no account without privileges")
}

// Restrict makes cmd run as a without any other group. It is exported for the
// resolver, which starts its child the same way.
func Restrict(cmd *exec.Cmd, a *Account) error { return restrict(cmd, a) }

func restrict(cmd *exec.Cmd, a *Account) error {
	// Its own group keeps a signal to the agent's terminal away from it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if a == nil {
		if os.Geteuid() == 0 {
			return errors.New("refusing to start a child as root")
		}
		return nil
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: a.UID, Gid: a.GID}
	return nil
}

func inUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

func (s *Sockets) handOver() ([]string, []*os.File, error) { return s.inherit() }
