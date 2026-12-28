package gatewayclient

import (
	"context"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/invite"
)

// sshError is a reason from the way to the gateway, without any of its text.
type sshError struct{ code, reason string }

func (e sshError) Error() string { return e.reason }

// dialGateway reaches the admin channel, which listens on the loopback address
// of the gateway only. Without an SSH target it is on this computer: either
// because the gateway runs here, or because the person opened an SSH tunnel.
func dialGateway(ctx context.Context, target, uid string) (net.Conn, error) {
	if target == "" {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(invite.ChannelPort)))
	}
	return dialSSH(ctx, target, uid)
}

var (
	sshUser = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	sshHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

// splitTarget reads [user@]host[:port]. Nothing in it can become an option of
// the ssh program.
func splitTarget(s string) (user, host, port string, ok bool) {
	if u, rest, found := strings.Cut(s, "@"); found {
		if !sshUser.MatchString(u) {
			return "", "", "", false
		}
		user, s = u, rest
	}
	if a, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil && a.Zone() == "" {
		return user, a.String(), "", true
	}
	host = s
	if h, p, err := net.SplitHostPort(s); err == nil {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return "", "", "", false
		}
		host, port = h, p
	}
	if a, err := netip.ParseAddr(host); err == nil && a.Zone() == "" {
		return user, host, port, true
	}
	return user, host, port, sshHost.MatchString(host)
}

func validTarget(s string) bool { _, _, _, ok := splitTarget(s); return ok }

// sshArgs is the whole command line. The host key must be known already, no
// question is ever asked, and an existing shared connection is not used: a
// new connection has to prove that a new connection works.
func sshArgs(target string) ([]string, bool) {
	user, host, port, ok := splitTarget(target)
	if !ok {
		return nil, false
	}
	a := []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=8", "-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "PermitLocalCommand=no", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2", "-o", "LogLevel=ERROR"}
	if user != "" {
		a = append(a, "-l", user)
	}
	if port != "" {
		a = append(a, "-p", port)
	}
	return append(a, "-W", net.JoinHostPort("127.0.0.1", strconv.Itoa(invite.ChannelPort)), "--", host), true
}

// sshReason sorts what the ssh program said into reasons for a person.
func sshReason(said string) sshError {
	switch {
	case strings.Contains(said, "HOST IDENTIFICATION HAS CHANGED"):
		return sshError{"EXIT_MISMATCH", "SSH_HOST_CHANGED"}
	case strings.Contains(said, "Host key verification failed"), strings.Contains(said, "host key is known"):
		return sshError{"PERMISSION_DENIED", "SSH_HOST_UNKNOWN"}
	case strings.Contains(said, "Bad owner or permissions"), strings.Contains(said, "bad configuration option"), strings.Contains(said, "UNPROTECTED PRIVATE KEY"):
		return sshError{"PERMISSION_DENIED", "SSH_SETTINGS"}
	case strings.Contains(said, "Permission denied"):
		return sshError{"PERMISSION_DENIED", "SSH_LOGIN_REFUSED"}
	case strings.Contains(said, "open failed"), strings.Contains(said, "stdio forwarding failed"):
		return sshError{"AGENT_UNREACHABLE", "GATEWAY_NOT_RUNNING"}
	}
	return sshError{"AGENT_UNREACHABLE", "SSH_UNREACHABLE"}
}
