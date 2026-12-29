//go:build linux

package hostsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	helperUnit  = "cavevpn-net-helper.service"
	gatewayUnit = "cavevpn-gatewayd.service"
	guardUnit   = "cavevpn-setup-guard.service"
	undoUnit    = "cavevpn-setup-undo"
	program     = "/usr/bin/cavectl"
	lockFile    = "/run/cavevpn-setup.lock" // only root can write to that folder
)

func units(r netstate.Role) []string {
	if r == netstate.RoleGateway {
		return []string{helperUnit, gatewayUnit}
	}
	return []string{helperUnit}
}

func systemctl(ctx context.Context, args ...string) error {
	c := exec.CommandContext(ctx, "systemctl", args...)
	out, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Apply puts a plan in force and arms the way back first. Units are started
// but not enabled, so a restart of the machine also goes back.
func Apply(ctx context.Context, p Plan, f Facts, before *netstate.Host, within time.Duration) error {
	release, err := alone(ctx, lockFile)
	if err != nil {
		return err
	}
	defer release()
	if old, err := LoadPending(); err != nil {
		return err
	} else if old != nil && old.Boot == bootID() {
		return stop("already-waiting", "")
	}
	if err := stillCurrent(before, gatewayhost.HostFile); err != nil {
		return err
	}
	pending := Pending{Boot: bootID(), Until: time.Now().Add(within).UTC(), SSH: f.SSH != nil, Previous: before}
	write := func() error {
		b, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		return nethelper.WriteFile(pendingFile, b, 0o600)
	}
	if err := os.MkdirAll(Folder, 0o700); err != nil {
		return err
	}
	if err := write(); err != nil {
		return err
	}
	disarm()
	// An earlier way back has done its work by now, but may still be on its way
	// out, and its name is needed again.
	_ = exec.Command("systemctl", "stop", undoUnit+".service").Run()
	arm := exec.CommandContext(ctx, "systemd-run", "--quiet", "--unit="+undoUnit, fmt.Sprintf("--on-active=%d", int(within/time.Second)),
		"--timer-property=AccuracySec=1s", "--property=Type=oneshot", "--description=Cave VPN goes back to the earlier setup", program, "setup-undo")
	if out, err := arm.CombinedOutput(); err != nil {
		return errors.Join(fmt.Errorf("the way back could not be prepared, so nothing was changed: %w: %s", err, strings.TrimSpace(string(out))), os.Remove(pendingFile))
	}
	// The package lists them for every start of the machine. This is the first
	// time. What is built into the kernel needs no module, so an error means
	// little here, and the helper finds out what is really missing.
	_ = exec.CommandContext(ctx, "modprobe", "--all", "wireguard", "nf_tables", "nf_conntrack", "nf_conntrack_netlink", "veth", "dummy").Run()
	err = func() error {
		if err := saveFiles(p.Files); err != nil {
			return err
		}
		if err := saveHost(p.Host); err != nil {
			return err
		}
		if err := systemctl(ctx, append([]string{"restart"}, units(p.Host.Role)...)...); err != nil {
			return err
		}
		if err := Ready(ctx, 40*time.Second); err != nil {
			return err
		}
		// A connection counts as new from this moment on.
		n, err := ticks()
		if err != nil {
			return err
		}
		pending.Applied = n
		return write()
	}()
	if err != nil {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		return errors.Join(err, undo(back))
	}
	return nil
}

// Ready waits until the helper has built everything and says so.
func Ready(ctx context.Context, patience time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	c := nethelper.NewClient(nethelper.Socket)
	defer c.Close()
	last := errors.New("the network helper did not start")
	for ctx.Err() == nil {
		st, err := c.Status(ctx)
		switch {
		case err != nil:
			last = err
		case !st.TunnelUp:
			last = errors.New("the tunnel did not start")
		case st.RulesIntact == nil || !*st.RulesIntact:
			last = errors.New("the firewall rules are not in force")
		default:
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return last
}

func disarm() {
	_ = exec.Command("systemctl", "stop", undoUnit+".timer").Run()
	_ = exec.Command("systemctl", "reset-failed", undoUnit+".service", undoUnit+".timer").Run()
}

// Confirm keeps the setup and lets it start with the machine.
func Confirm(ctx context.Context) error {
	release, err := alone(ctx, lockFile)
	if err != nil {
		return err
	}
	defer release()
	p, err := LoadPending()
	if err != nil {
		return err
	}
	if p == nil {
		return stop("nothing-waits", "")
	}
	if err := p.Accepts(bootID(), session(os.Getpid())); err != nil {
		return err
	}
	h, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if err != nil {
		return err
	}
	if err := Ready(ctx, 5*time.Second); err != nil {
		return err
	}
	disarm()
	if err := systemctl(ctx, append([]string{"enable", guardUnit}, units(h.Role)...)...); err != nil {
		return err
	}
	return os.Remove(pendingFile)
}

// Undo goes back to the setup before, or to none.
func Undo(ctx context.Context) error {
	release, err := alone(ctx, lockFile)
	if err != nil {
		return err
	}
	defer release()
	return undo(ctx)
}

func undo(ctx context.Context) error {
	p, err := LoadPending()
	if err != nil {
		return err
	}
	if p == nil {
		return stop("nothing-waits", "")
	}
	if p.Previous != nil {
		if err := saveHost(*p.Previous); err != nil {
			return err
		}
		if err := systemctl(ctx, append([]string{"restart"}, units(p.Previous.Role)...)...); err != nil {
			return err
		}
	} else if err := off(ctx); err != nil {
		return err
	}
	if err := os.Remove(pendingFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	disarm()
	return nil
}

// AfterBoot puts the earlier setup back when the machine restarted before
// anybody confirmed the new one. A unit runs it before the helper starts.
func AfterBoot() error {
	p, err := LoadPending()
	if err != nil || p == nil || p.Boot == bootID() {
		return err
	}
	if p.Previous != nil {
		if err := saveHost(*p.Previous); err != nil {
			return err
		}
	} else if err := os.Remove(gatewayhost.HostFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Remove(pendingFile)
}

// off takes the project off the network and stops it. Keys and records stay.
//
// Everything that builds ends first, and only then something is removed. A
// helper that runs could still have a look at the machine in progress, or a
// request of the gateway, and put a part back behind the removal.
func off(ctx context.Context) error {
	h, err := gatewayhost.LoadHost(gatewayhost.HostFile)
	if errors.Is(err, gatewayhost.ErrNotSetUp) {
		return nil
	}
	if err != nil {
		return err
	}
	l, err := nethelper.NewLinux(h, nethelper.DefaultFolders)
	if err != nil {
		return err
	}
	_ = systemctl(ctx, "disable", guardUnit, helperUnit, gatewayUnit)
	if err := systemctl(ctx, "stop", gatewayUnit, helperUnit); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx) // half a removal is worse than a late end
	if err := l.Remove(ctx); err != nil {
		return err
	}
	_ = systemctl(ctx, "stop", "cavevpn-resolver@*.service", "cavevpn-netns@*.service")
	return os.Remove(gatewayhost.HostFile)
}

// Settled waits until a setup, a way back or a removal that runs right now has
// ended. A plan has to be made from what is there afterwards.
func Settled(ctx context.Context) error {
	release, err := alone(ctx, lockFile)
	if err != nil {
		return err
	}
	release()
	return nil
}

// alone waits until no other setup, confirmation, way back or removal runs, and
// keeps them out until the returned function is called. The way back starts by
// itself, so it can meet somebody who confirms or removes in the same moment.
//
// Whoever can open a file can hold its lock, so this one is for root alone.
// Otherwise any user of the machine could keep the way back waiting. It is gone
// after use, and nothing stays behind.
func alone(ctx context.Context, file string) (release func(), err error) {
	for {
		f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		if mine, err := hold(f, file); mine {
			return func() { _, _ = os.Remove(file), f.Close() }, nil
		} else if _ = f.Close(); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// hold takes the lock of an open file, if nobody has it. The file also has to be
// the one at its path still. Whoever had the lock before may have removed it
// after it was opened here, and the next one made a new file with the same name.
// Then both would hold a lock.
func hold(f *os.File, path string) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	mine, err := f.Stat()
	if err != nil {
		return false, err
	}
	there, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && os.SameFile(mine, there), err
}

// Folders lists everything the project keeps on the machine.
func Folders() []string {
	d := nethelper.DefaultFolders
	return []string{gatewayhost.ConfigDir, gatewayhost.DaemonState, d.State, d.Filters, d.DNSState, Folder}
}

// Uninstall removes the project's setup. Without keep, also keys and records.
func Uninstall(ctx context.Context, keep bool) error {
	release, err := alone(ctx, lockFile)
	if err != nil {
		return err
	}
	defer release()
	disarm()
	if h, err := gatewayhost.LoadHost(gatewayhost.HostFile); err == nil && keep {
		b, err := json.Marshal(h)
		if err != nil {
			return err
		}
		if err := errors.Join(os.MkdirAll(Folder, 0o700), nethelper.WriteFile(lastFile, b, 0o600)); err != nil {
			return err
		}
	}
	if err := off(ctx); err != nil {
		return err
	}
	if err := os.Remove(pendingFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if keep {
		return nil
	}
	var errs []error
	for _, d := range Folders() {
		errs = append(errs, os.RemoveAll(d))
	}
	return errors.Join(errs...)
}
