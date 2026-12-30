//go:build linux

// Command gatewayd is the unprivileged daemon of a home gateway. It keeps the
// database and serves the management interface on this machine only. Every
// change of the network is made by net-helper, which checks it again.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/gatewaydaemon"
	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

func main() {
	defer crash.Report()
	crash.Signals()
	if len(os.Args) > 1 {
		if os.Args[1] == "--version" {
			fmt.Println(gatewayhost.Version)
			return
		}
		fmt.Fprintln(os.Stderr, "gatewayd takes no arguments. Use cavectl to manage this gateway.")
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey { // the journal has its own
			return slog.Attr{}
		}
		return a
	}}))
	if err := run(log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	host, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if err != nil {
		return err
	}
	if host.Role != netstate.RoleGateway {
		return errors.New("this machine is an exit server, which has no management interface")
	}
	var panel fs.FS
	if _, err := os.Stat(gatewayhost.Panel + "/index.html"); err == nil {
		panel = os.DirFS(gatewayhost.Panel)
	}
	helper := nethelper.NewClient(nethelper.Socket)
	defer helper.Close()
	d, err := gatewaydaemon.New(ctx, gatewaydaemon.Options{
		Dir: gatewayhost.DaemonState, Filters: gatewayhost.Filters, Version: gatewayhost.Version, Host: host, Helper: helper, Panel: panel, Log: log,
	})
	if err != nil {
		return err
	}
	l, err := open(ctx, host)
	if err != nil {
		return err
	}
	if err := gatewayhost.Notify("READY=1"); err != nil {
		log.Warn("systemd was not told", "err", err)
	}
	return d.Run(ctx, l)
}

func open(ctx context.Context, host netstate.Host) (l gatewaydaemon.Listeners, err error) {
	// Loopback has two addresses, and "localhost" may mean either of them. A
	// machine without IPv6 has only the first.
	both := func(port int) (out []net.Listener, err error) {
		v4, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			return nil, err
		}
		out = append(out, v4)
		if v6, err := net.Listen("tcp6", "[::1]:"+strconv.Itoa(port)); err == nil {
			out = append(out, v6)
		}
		return out, nil
	}
	if l.Browser, err = both(gatewayhost.PanelPort); err != nil {
		return l, err
	}
	if l.Desktop, err = both(invite.ChannelPort); err != nil {
		return l, err
	}
	if l.Console, err = gatewaydaemon.ListenConsole(gatewayhost.Console); err != nil {
		return l, err
	}
	for _, a := range []string{host.Gateway4().String(), host.Gateway6().String()} {
		at := net.JoinHostPort(a, strconv.Itoa(netstate.SelfPort))
		x, err := gatewaydaemon.ListenInside(ctx, at)
		if err != nil {
			return l, err
		}
		l.Self = append(l.Self, x)
		c, err := gatewaydaemon.ListenDatagrams(ctx, at)
		if err != nil {
			return l, err
		}
		l.Inside = append(l.Inside, c)
	}
	return l, nil
}
