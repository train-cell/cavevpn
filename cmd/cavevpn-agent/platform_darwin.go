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
	"github.com/train-cell/cavevpn/internal/platform/darwin"
	"github.com/train-cell/cavevpn/internal/resolver"
)

var target = map[string]string{"amd64": "macos-x64", "arm64": "macos-arm64"}[runtime.GOARCH]

func thisComputer() computer {
	const label = "system/io.github.train-cell.cavevpn.agent"
	socket := ipc.Unix{Path: "/var/run/cavevpn/agent.sock"}
	account, _ := relay.FindAccount(darwin.DNSAccount) // without it, the adapter names what is missing
	self, _ := os.Executable()
	return computer{
		state:     filepath.Dir(darwin.DefaultStateDir),
		run:       filepath.Dir(socket.Path),
		adapter:   func() platform.Adapter { return darwin.New(darwin.Options{}) },
		transport: socket,
		dial:      func() (net.Conn, error) { return net.Dial("unix", socket.Path) },
		resolver: resolver.Options{
			Unbound: ours(filepath.Join(filepath.Dir(self), "unbound")), Bundled: true, Account: account, CABundle: "/etc/ssl/cert.pem",
			// The system answers on no other loopback address.
			Addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, Port: 53,
		},
		command: "sudo cavevpn",
		start:   "sudo launchctl bootstrap system /Library/LaunchDaemons/io.github.train-cell.cavevpn.agent.plist",
		stop:    "sudo launchctl bootout " + label,
	}
}

func asService(f func(ctx context.Context, ready func()) error) error {
	return untilSignal(f, func() {})
}
