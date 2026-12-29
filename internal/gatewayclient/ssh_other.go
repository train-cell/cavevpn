//go:build !unix

package gatewayclient

import (
	"context"
	"net"
)

// dialSSH is not offered here. The person can open an SSH tunnel by hand and
// leave the target empty.
func dialSSH(context.Context, string, string) (net.Conn, error) {
	return nil, sshError{"PROFILE_UNSUPPORTED", "SSH_UNSUPPORTED"}
}
