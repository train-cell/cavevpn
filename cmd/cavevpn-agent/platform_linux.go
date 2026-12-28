package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"

	"github.com/train-cell/cavevpn/internal/dns/relay"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/linux"
	"github.com/train-cell/cavevpn/internal/resolver"
)

var target = map[string]string{"amd64": "linux-x64", "arm64": "linux-arm64"}[runtime.GOARCH]

func thisComputer() computer {
	socket := ipc.Unix{Path: "/run/cavevpn/agent.sock"}
	account, _ := relay.FindAccount(linux.DNSAccount) // without it, the adapter names what is missing
	const bundled = "/usr/libexec/cavevpn/unbound"
	unbound := ours(bundled, "/usr/sbin/unbound")
	return computer{
		state:     "/var/lib/cavevpn",
		run:       filepath.Dir(socket.Path),
		adapter:   func() platform.Adapter { return linux.New(linux.Options{}) },
		transport: socket,
		dial:      func() (net.Conn, error) { return net.Dial("unix", socket.Path) },
		resolver: resolver.Options{
			Unbound: unbound, Bundled: unbound == bundled, Account: account,
			// An address that no other DNS program uses, and no second one. ::1 can
			// belong to somebody else as soon as this service stands still, and the
			// system would send its questions there.
			Addrs: []netip.Addr{netip.MustParseAddr("127.0.77.1")}, Port: 53,
		},
		command: "sudo cavevpn", start: "sudo systemctl start cavevpn-agent", stop: "sudo systemctl stop cavevpn-agent",
	}
}

// asService runs f until systemd stops it, and tells systemd when it answers.
func asService(f func(ctx context.Context, ready func()) error) error {
	return untilSignal(f, func() {
		path := os.Getenv("NOTIFY_SOCKET")
		if path == "" {
			return
		}
		c, err := net.Dial("unixgram", path) // Go turns a leading @ into an abstract address
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte("READY=1"))
	})
}
