// Command cavevpn-agent is the service of Cave VPN. It alone has the right to
// change the network, and it does what the app asks over a local channel.
//
// The same program under the name cavevpn is the console tool for the moment
// when the app does not open: it shows what Cave VPN did to this computer and
// undoes it. The name decides, so neither can become the other by accident.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	lists "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/dns/relay"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/engine/daemon"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/explain"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/secrets"
)

// version is set when a release is built.
var version = "0.0.0-dev"

// computer is what differs between operating systems.
type computer struct {
	state     string // folder that survives a restart
	run       string // folder that does not have to
	adapter   func() platform.Adapter
	transport ipc.Transport
	dial      func() (net.Conn, error)
	resolver  resolver.Options
	// What a person types.
	command, start, stop string
}

func (c computer) agentDir() string { return filepath.Join(c.state, "agent") }

func main() {
	if called(os.Args[0]) == "cavevpn" {
		os.Exit(console(os.Args[1:], os.Stdin, os.Stdout))
	}
	os.Exit(agent(os.Args[1:]))
}

// called is the name the program was started with.
func called(arg0 string) string {
	name := arg0[strings.LastIndexAny(arg0, `/\`)+1:]
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}

const agentUsage = `cavevpn-agent is the service of Cave VPN. The system starts it.

  cavevpn-agent             run the service
  cavevpn-agent allow ID    let the user with this ID use the app (when installing)
  cavevpn-agent manage FILE
                            put a profile in place that everybody gets and
                            nobody can go below, from the next start on
  cavevpn-agent unmanage    take it away again, from the next start on
  cavevpn-agent version     print the version

To see or undo what Cave VPN did to this computer, use cavevpn instead.
`

func agent(args []string) int {
	cmd := "run"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch {
	case cmd == "dns-relay":
		return relay.Main(args[1:], os.Stdin, os.Stdout)
	case cmd == "version" && len(args) == 1:
		fmt.Println(version)
		return 0
	case cmd == "allow" && len(args) == 2:
		if !admin() {
			return refuse("PERMISSION_DENIED")
		}
		if err := daemon.Allow(thisComputer().agentDir(), args[1]); err != nil {
			if errors.Is(err, daemon.ErrUser) {
				return refuse("INVALID_REQUEST")
			}
			return refuse("STORAGE_READ_ONLY")
		}
		return 0
	case cmd == "manage" && len(args) == 2, cmd == "unmanage" && len(args) == 1:
		if !admin() {
			return refuse("PERMISSION_DENIED")
		}
		dir := thisComputer().agentDir()
		if cmd == "unmanage" {
			if daemon.Unmanage(dir) != nil {
				return refuse("STORAGE_READ_ONLY")
			}
			return 0
		}
		var wrong *engine.ManagedError
		var file *os.PathError
		switch err := daemon.Manage(dir, args[1]); {
		case err == nil:
			return 0
		case errors.As(err, &wrong):
			refuse("MANAGED_PROFILE_INVALID")
			switch {
			case wrong.Rule != "":
				fmt.Fprintln(os.Stderr, "  "+wrong.Field+": "+explain.For(wrong.Rule, "en").What)
			case wrong.Field != "":
				fmt.Fprintln(os.Stderr, "  "+wrong.Field)
			}
			return 1
		case errors.As(err, &file) && file.Path == args[1]:
			return refuse("FILE_UNREADABLE")
		}
		return refuse("STORAGE_READ_ONLY")
	case cmd == "run" && len(args) <= 1:
		if !admin() {
			return refuse("PERMISSION_DENIED")
		}
		return serve()
	}
	fmt.Fprint(os.Stderr, agentUsage)
	return 2
}

// refuse writes the reason to the log of the service manager. The text of the
// operating system stays out, because it can hold names and addresses.
func refuse(code string) int {
	t := explain.For(code, "en")
	fmt.Fprintln(os.Stderr, "cavevpn-agent: "+code+": "+strings.TrimSpace(t.What+" "+t.Do))
	return 1
}

func serve() int {
	defer crash.Report()
	crash.Signals()
	c := thisComputer()
	if undoUpdate(c.agentDir()) {
		return 1 // the service manager starts the version before
	}
	err := asService(func(ctx context.Context, ready func()) error {
		return run(ctx, c, ready)
	})
	switch {
	case err == nil:
		return 0
	case errors.Is(err, rescue.ErrHeld), errors.Is(err, ipc.ErrInUse):
		return refuse("BUSY")
	case errors.Is(err, daemon.ErrManaged):
		return refuse("MANAGED_PROFILE_DAMAGED")
	case errors.Is(err, os.ErrPermission):
		return refuse("PERMISSION_DENIED")
	case errors.Is(err, syscall.ENOSPC):
		return refuse("STORAGE_FULL")
	}
	return refuse("INTERNAL")
}

func run(ctx context.Context, c computer, ready func()) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	c.resolver.RelayCommand = []string{self, "dns-relay"}
	c.resolver.Dir = filepath.Join(c.run, "dns")
	o := engine.Options{
		Adapter: c.adapter(), Secrets: secrets.New(filepath.Join(c.state, "secrets")), Resolver: resolver.NewService(c.resolver),
		Lists: lists.Files, Dir: c.agentDir(), Version: version, Platform: target,
	}
	daemon.Network(&o)
	more := join(&o)
	return daemon.Run(ctx, daemon.Config{Engine: o, Transport: c.transport, Modules: more, Ready: ready,
		Locked: func() { resolver.Sweep(c.resolver.Dir, c.resolver.Account) }})
}

// untilSignal is the life of the service where the service manager uses signals.
func untilSignal(f func(ctx context.Context, ready func()) error, ready func()) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return f(ctx, ready)
}

const consoleUsage = `cavevpn shows what Cave VPN did to this computer and undoes it.
It works without the app and without the Internet.

  cavevpn status     say what the service does right now, in the words of the app
  cavevpn speed      measure your line, through the VPN when it is on. Stop it with Ctrl+C.
  cavevpn doctor     show what is in place. Changes nothing.
  cavevpn recover    undo it and open the network. Asks first.
  cavevpn restore-settings
                     bring back the daily copy when the settings cannot be read.
                     Asks first.
  cavevpn version    print the version

  --lang el|en       language (otherwise that of the system)
  --json             status, doctor, speed: print it for programs
  --yes              recover, restore-settings, speed: do not ask
  --server NAME      speed: cloudflare, or the https address of a server with LibreSpeed.
                     It is asked once and kept.
`

func console(args []string, in io.Reader, out io.Writer) int {
	lang, asJSON, yes, cmd := "", false, false, ""
	var server *contracts.SpeedServer
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--lang" && i+1 < len(args) && (args[i+1] == "el" || args[i+1] == "en"):
			i++
			lang = args[i]
		case a == "--lang=el", a == "--lang=en":
			lang = strings.TrimPrefix(a, "--lang=")
		case a == "--json":
			asJSON = true
		case a == "--yes":
			yes = true
		case a == "--server" && i+1 < len(args):
			i++
			s, ok := rescue.SpeedServer(args[i])
			if !ok {
				fmt.Fprint(out, consoleUsage)
				return rescue.Usage
			}
			server = &s
		case cmd == "" && (a == "status" || a == "speed" || a == "doctor" || a == "recover" || a == restoreName || a == "version"):
			cmd = a
		default:
			fmt.Fprint(out, consoleUsage)
			return rescue.Usage
		}
	}
	if cmd == "version" {
		fmt.Fprintln(out, version)
		return rescue.Fine
	}
	// With --json nobody is there to answer a question.
	if cmd == "" || asJSON && (cmd == "recover" || cmd == restoreName) || yes && cmd != "recover" && cmd != restoreName && server == nil || server != nil && (cmd != "speed" || asJSON && !yes) {
		fmt.Fprint(out, consoleUsage)
		return rescue.Usage
	}
	if lang == "" {
		lang = explain.Lang(locale())
	}
	c := thisComputer()
	r := &rescue.Console{
		Lang: lang, JSON: asJSON, Yes: yes, In: in, Out: out, Admin: admin(),
		Journal: filepath.Join(c.agentDir(), rescue.JournalFile),
		Command: c.command, Start: c.start, Stop: c.stop,
		Dial:   c.dial,
		System: func() (rescue.System, error) { return c.adapter(), nil },
		Lock: func(wait time.Duration) (io.Closer, error) {
			if err := daemon.Prepare(c.agentDir()); err != nil {
				return nil, err
			}
			l, err := rescue.Lock(filepath.Join(c.agentDir(), rescue.LockFile), wait)
			if err == nil {
				resolver.Sweep(filepath.Join(c.run, "dns"), c.resolver.Account)
			}
			return l, err
		},
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "status":
		return r.Status(ctx)
	case "speed":
		return r.Speed(ctx, server)
	case "doctor":
		return r.Doctor(ctx)
	case restoreName:
		return restore{lang: lang, yes: yes, in: in, out: out, dir: c.agentDir(), admin: r.Admin, command: c.command, start: c.start, stop: c.stop, lock: r.Lock}.run()
	}
	return r.Recover(ctx)
}
