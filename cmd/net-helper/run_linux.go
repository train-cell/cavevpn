//go:build linux

package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

func run() error {
	if os.Geteuid() != 0 {
		return errors.New("must be started by systemd as root")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{} // the journal adds its own
		}
		return a
	}}))
	host, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if err != nil {
		return err
	}
	resolver, err := gatewayhost.UID(gatewayhost.ResolverUser)
	if err != nil {
		return err
	}
	daemon := 0 // an exit server has no daemon, only root may call
	if host.Role == netstate.RoleGateway {
		if daemon, err = gatewayhost.UID(gatewayhost.DaemonUser); err != nil {
			return err
		}
	}
	system, err := nethelper.NewLinux(host, nethelper.DefaultFolders)
	if err != nil {
		return err
	}
	engine, err := nethelper.New(nethelper.Options{
		Host: host, Dir: nethelper.DefaultFolders.State, System: system, Log: log, DaemonUID: daemon, ResolverUID: resolver,
		Seed: func() ([]nethelper.FilterArgs, error) { return nethelper.SeedFrom(gatewayhost.FilterSeed) },
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	ln, err := listen()
	if err != nil {
		return err
	}
	if err := engine.Start(ctx); err != nil {
		return err
	}
	// Devices keep their connection while this program restarts.
	defer engine.Stop()
	if err := gatewayhost.Notify("READY=1"); err != nil {
		log.Warn("systemd was not told that the helper is ready")
	}
	return (&nethelper.Server{Engine: engine, DaemonUID: daemon, Log: log}).Serve(ctx, ln)
}

func listen() (net.Listener, error) {
	if err := os.Remove(nethelper.Socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", nethelper.Socket)
	if err != nil {
		return nil, err
	}
	// The group may connect. Who really calls is asked from the kernel.
	gid, err := gatewayhost.GID(gatewayhost.DaemonUser)
	if err == nil {
		err = errors.Join(os.Chown(nethelper.Socket, 0, gid), os.Chmod(nethelper.Socket, 0o660))
	}
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}
