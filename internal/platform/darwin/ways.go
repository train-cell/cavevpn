package darwin

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	skywalkctl  = "/usr/sbin/skywalkctl"
	killall     = "/usr/bin/killall"
	dscacheutil = "/usr/bin/dscacheutil"

	// nameService is the program of macOS that looks up names for all others.
	nameService = "mDNSResponder"
)

// How long macOS and the name service get. Tests need less.
type patience struct{ settle, closing, names, pause time.Duration }

var usualPatience = patience{settle: 300 * time.Millisecond, closing: 2 * time.Second, names: 10 * time.Second, pause: 250 * time.Millisecond}

// ownWays reads "skywalkctl flow -n" and names the programs whose packets go to a
// card without passing PF, because the program has a network stack of its own.
// Connections of ordinary programs are in the list as well, with the kernel as the
// owner. Those pass PF.
func ownWays(out string) (programs []string) {
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 10 || !strings.HasPrefix(f[0], "tcp") && !strings.HasPrefix(f[0], "udp") && !strings.HasPrefix(f[0], "quic") || f[2] == "*.*" || slices.Contains(f, tunnelLink) {
			continue
		}
		if name, _, ok := strings.Cut(f[len(f)-1], "."); ok && name != "kernel_task" {
			programs = append(programs, name)
		}
	}
	return programs
}

// oldWays counts the connections of the name service that go around PF. known is
// false when macOS does not say.
func (a *Adapter) oldWays(ctx context.Context) (n int, known bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := a.sys.run(ctx, "", skywalkctl, "flow", "-n")
	if err != nil || !strings.Contains(out, "Local Address") {
		return 0, false
	}
	for _, p := range ownWays(out) {
		if p == nameService {
			n++
		}
	}
	return n, true
}

// endOldWays ends the connections of the name service that are older than our anchor.
//
// When our anchor appears, macOS itself ends the connections of programs with a
// network stack of their own. In a run on a real macOS the name service was the one
// that kept two of them, to a server of Apple, and sent on them past a closed guard.
// Nothing else we have can stop those, so it is asked to let go of them, and started
// again when that is not enough. macOS starts it by itself within moments.
//
// This happens at most once after each start of the computer.
func (a *Adapter) endOldWays(ctx context.Context) {
	w := a.patience
	pause(ctx, w.settle)
	n, known := a.oldWays(ctx)
	if known && n == 0 {
		return
	}
	left := true
	for _, signal := range []string{"-HUP", "-TERM"} {
		if !known && signal == "-HUP" {
			continue // nobody could see whether that was enough
		}
		if _, err := a.sys.run(ctx, "", killall, signal, nameService); err != nil {
			break // macOS does not allow it, and we do not look for a way around that
		}
		for end := time.Now().Add(w.closing); left && time.Now().Before(end); pause(ctx, w.pause) {
			n, ok := a.oldWays(ctx)
			left = ok && n > 0
		}
		if !left {
			break
		}
	}
	names := false
	for end := time.Now().Add(w.names); !names && time.Now().Before(end) && ctx.Err() == nil; {
		if names = a.namesWork(ctx); !names {
			pause(ctx, w.pause)
		}
	}
	a.stateMu.Lock()
	a.around, a.nameless = left, !names
	a.stateMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if left {
		tell("connections of " + nameService + " from before the service go around the firewall; restart the computer once")
	}
	if !names {
		tell(nameService + " does not answer after it was started again; restart the computer")
	}
}

// seeOldWays only looks. The service has started again on a computer where the old
// connections were to be ended before.
func (a *Adapter) seeOldWays(ctx context.Context) {
	n, known := a.oldWays(ctx)
	a.stateMu.Lock()
	a.around = known && n > 0
	a.stateMu.Unlock()
}

// namesWork asks the name service for the name of this computer itself, so nothing
// is sent anywhere.
func (a *Adapter) namesWork(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := a.sys.run(ctx, "", dscacheutil, "-q", "host", "-a", "name", "localhost")
	return err == nil && strings.Contains(out, "127.0.0.1")
}

// stillAround and stillNameless look again when it was bad the last time, so that
// it does not stay bad for longer than it is.
func (a *Adapter) stillAround(ctx context.Context) bool {
	return a.again(&a.around, func() bool { n, known := a.oldWays(ctx); return !known || n > 0 })
}

func (a *Adapter) stillNameless(ctx context.Context) bool {
	return a.again(&a.nameless, func() bool { return !a.namesWork(ctx) })
}

func (a *Adapter) again(was *bool, look func() bool) bool {
	a.stateMu.Lock()
	bad := *was
	a.stateMu.Unlock()
	if !bad {
		return false
	}
	bad = look()
	a.stateMu.Lock()
	*was = bad
	a.stateMu.Unlock()
	return bad
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// tell writes one line into the log of the service.
func tell(what string) {
	fmt.Fprintln(os.Stderr, time.Now().UTC().Format(time.RFC3339)+" cavevpn-agent: "+what)
}
