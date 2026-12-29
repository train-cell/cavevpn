package gatewaydaemon

import (
	"context"
	"net"
	"os"

	"github.com/train-cell/cavevpn/internal/nethelper"
)

// rootOnly lets nobody but root through, whatever the rights of the file are.
type rootOnly struct{ net.Listener }

func (l rootOnly) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if uid, err := nethelper.CallerUID(c); err == nil && uid == 0 {
			return c, nil
		}
		_ = c.Close()
	}
}

// ListenConsole opens the local socket of the command line tool.
func ListenConsole(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	return rootOnly{l}, nil
}

// ListenDatagrams opens the same address for single messages.
func ListenDatagrams(ctx context.Context, address string) (net.PacketConn, error) {
	return (&net.ListenConfig{Control: freebind}).ListenPacket(ctx, "udp", address)
}

// ListenInside opens an address of the tunnel, also before the tunnel exists.
func ListenInside(ctx context.Context, address string) (net.Listener, error) {
	return (&net.ListenConfig{Control: freebind}).Listen(ctx, "tcp", address)
}
