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
// The radio links between Apple devices do not count, because no way to the Internet
// leads over them.
func ownWays(out string) (programs []string) {
	for l := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 10 || !strings.HasPrefix(f[0], "tcp") && !strings.HasPrefix(f[0], "udp") && !strings.HasPrefix(f[0], "quic") || f[2] == "*.*" || slices.ContainsFunc(f, apart) {
			continue
		}
		if name, _, ok := strings.Cut(f[len(f)-1], "."); ok && name != "kernel_task" {
			programs = append(programs, name)
		}
	}
	return programs
}

// apart reports whether this is a link whose connections do not go around the guard to
// the Internet.
func apart(link string) bool {
	return link == tunnelLink || link == "awdl0" || link == "llw0"
}

// oldWays names the programs with connections that go around PF. known is false when
// macOS does not say. Since our anchor is there macOS gives out no such way any more,
// so whatever is found is older.
func (a *Adapter) oldWays(ctx context.Context) (programs []string, known bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := a.sys.run(ctx, "", skywalkctl, "flow", "-n")
	if err != nil || !strings.Contains(out, "Local Address") {
		return nil, false
	}
	programs = ownWays(out)
	slices.Sort(programs)
	return slices.Compact(programs), true
}

// endOldWays deals with the connections that are older than our anchor.
//
// When our anchor appears, macOS tells programs with a network stack of their own to
// look for another way. In two runs on a real macOS most of them did within a second,
// one took 12 seconds, and one kept an idle connection for more than half a minute. The
// name service kept two in the first run, to a server of Apple, and sent on them past a
// closed guard. Nothing else we have can stop those. So the name service is asked to let
// go of them, and started again when that is not enough. macOS starts it by itself within
// moments. All other programs are left alone. As long as one of them has such a
// connection, the check of the guard says so.
//
// This happens at most once after each start of the computer.
func (a *Adapter) endOldWays(ctx context.Context) {
	w := a.patience
	pause(ctx, w.settle)
	left, known := a.oldWays(ctx)
	names := func() bool { return slices.Contains(left, nameService) }
	wait := func(more func() bool) {
		for end := time.Now().Add(w.closing); more() && time.Now().Before(end) && ctx.Err() == nil; pause(ctx, w.pause) {
			left, _ = a.oldWays(ctx)
		}
	}
	asked := false
	for _, signal := range []string{"-HUP", "-TERM"} {
		if known && !names() {
			break
		}
		if !known && signal == "-HUP" {
			continue // nobody could see whether that was enough
		}
		if _, err := a.sys.run(ctx, "", killall, signal, nameService); err != nil {
			break // macOS does not allow it, and we do not look for a way around that
		}
		asked = true
		wait(names)
	}
	wait(func() bool { return len(left) > 0 })
	answered := !asked
	for end := time.Now().Add(w.names); !answered && time.Now().Before(end) && ctx.Err() == nil; {
		if answered = a.namesWork(ctx); !answered {
			pause(ctx, w.pause)
		}
	}
	a.stateMu.Lock()
	a.around, a.nameless = len(left) > 0, !answered
	a.stateMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if len(left) > 0 {
		tell("connections from before the service go around the firewall until these programs close them: " + strings.Join(left, ", ") + "; restart the computer once")
	}
	if !answered {
		tell(nameService + " does not answer after it was started again; restart the computer")
	}
}

// seeOldWays only looks. The service has started again on a computer where the old
// connections were dealt with before.
func (a *Adapter) seeOldWays(ctx context.Context) {
	left, _ := a.oldWays(ctx)
	a.stateMu.Lock()
	a.around = len(left) > 0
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
	return a.again(&a.around, func() bool { left, known := a.oldWays(ctx); return !known || len(left) > 0 })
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
