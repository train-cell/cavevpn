//go:build linux || darwin

package ipc

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// Unix is the socket transport for Linux and macOS.
type Unix struct{ Path string }

// Listen opens the socket. It takes over a socket file a crash left behind, but
// never one that still answers and never something that is not a socket.
func (u Unix) Listen() (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(u.Path), 0o755); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(u.Path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, os.ErrExist
		}
		if c, err := net.DialTimeout("unix", u.Path, time.Second); err == nil {
			c.Close()
			return nil, ErrInUse
		}
		if err := os.Remove(u.Path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", u.Path)
	if err != nil {
		return nil, err
	}
	// Everybody may knock. Who may speak is decided by the peer credentials,
	// which a file mode cannot express for a list of users.
	if err := os.Chmod(u.Path, 0o666); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Peer reads the credentials the kernel recorded when the peer connected.
func (u Unix) Peer(c net.Conn) (agentapi.Caller, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return agentapi.Caller{}, ErrPeerUnknown
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return agentapi.Caller{}, err
	}
	var cred PeerCred
	found := false
	if err := raw.Control(func(fd uintptr) { cred, found = peerCred(fd) }); err != nil || !found {
		return agentapi.Caller{}, ErrPeerUnknown
	}
	return agentapi.Caller{UID: strconv.Itoa(cred.Uid), PID: cred.Pid, Root: cred.Uid == 0}, nil
}
