//go:build unix

package gatewayclient

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// sshConn is the ssh program as a connection.
type sshConn struct {
	net.Conn
	cmd  *exec.Cmd
	said *tail
	done chan struct{}
	once sync.Once
}

// dialSSH runs the ssh of the system as the person who asked, with that
// person's own keys and known hosts. The agent's rights never reach it.
func dialSSH(_ context.Context, target, uid string) (net.Conn, error) {
	args, ok := sshArgs(target)
	if !ok {
		return nil, sshError{"INVALID_REQUEST", "SSH_TARGET"}
	}
	who, err := user.LookupId(uid)
	if err != nil {
		return nil, sshError{"PERMISSION_DENIED", "SSH_UNSUPPORTED"}
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	ours, theirs := os.NewFile(uintptr(fds[0]), "ssh"), os.NewFile(uintptr(fds[1]), "ssh")
	defer theirs.Close()
	c, err := net.FileConn(ours)
	_ = ours.Close()
	if err != nil {
		return nil, err
	}
	s := &sshConn{Conn: c, said: &tail{}, done: make(chan struct{})}
	s.cmd = exec.Command("/usr/bin/ssh", args...)
	s.cmd.Stdin, s.cmd.Stdout, s.cmd.Stderr = theirs, theirs, s.said
	s.cmd.Dir = "/"
	s.cmd.WaitDelay = 2 * time.Second
	s.cmd.Env = []string{"HOME=" + who.HomeDir, "USER=" + who.Username, "LOGNAME=" + who.Username, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if strconv.Itoa(os.Geteuid()) != uid {
		cred, err := credential(who)
		if err != nil {
			_ = c.Close()
			return nil, sshError{"PERMISSION_DENIED", "SSH_UNSUPPORTED"}
		}
		s.cmd.SysProcAttr.Credential = cred
	}
	if err := s.cmd.Start(); err != nil {
		_ = c.Close()
		return nil, sshError{"PERMISSION_DENIED", "SSH_UNSUPPORTED"}
	}
	go func() { _ = s.cmd.Wait(); close(s.done) }()
	return s, nil
}

func credential(who *user.User) (*syscall.Credential, error) {
	uid, err := strconv.ParseUint(who.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(who.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	c := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	list, _ := who.GroupIds()
	for _, g := range list {
		if n, err := strconv.ParseUint(g, 10, 32); err == nil && len(c.Groups) < 16 {
			c.Groups = append(c.Groups, uint32(n))
		}
	}
	return c, nil
}

// Read gives the reason of the ssh program instead of a bare end of file.
func (s *sshConn) Read(b []byte) (int, error) {
	n, err := s.Conn.Read(b)
	if err != nil {
		select {
		case <-s.done:
			if said := s.said.String(); said != "" {
				return n, sshReason(said)
			}
		case <-time.After(300 * time.Millisecond):
		}
	}
	return n, err
}

func (s *sshConn) Close() error {
	err := s.Conn.Close()
	s.once.Do(func() {
		select {
		case <-s.done:
			return // its number may belong to somebody else by now
		default:
		}
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
		go func() {
			select {
			case <-s.done:
			case <-time.After(3 * time.Second):
				_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
			}
		}()
	})
	return err
}

// tail keeps the last words of the ssh program in memory. They are only used
// to choose a reason and are never shown or logged.
type tail struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.b.Len()+len(p) > 8<<10 {
		t.b.Reset()
	}
	if len(p) <= 8<<10 {
		t.b.Write(p)
	}
	return len(p), nil
}

func (t *tail) String() string { t.mu.Lock(); defer t.mu.Unlock(); return t.b.String() }
