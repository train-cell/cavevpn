// Package ipc is the local channel between the desktop app and the agent:
// newline-delimited JSON over an operating system socket, with the caller
// identified by the operating system. See docs/ipc.md.
package ipc

import (
	"errors"
	"net"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// ErrInUse means another agent already listens on the address.
var ErrInUse = errors.New("another agent is already running")

// ErrPeerUnknown means the system could not say who is on the other end.
var ErrPeerUnknown = errors.New("peer identity unavailable")

// Transport is one way to reach the agent on this computer. Unix systems use a
// socket, Windows a named pipe.
type Transport interface {
	Listen() (net.Listener, error)
	// Peer asks the operating system who is on the other end. It must fail
	// rather than guess.
	Peer(net.Conn) (agentapi.Caller, error)
}
