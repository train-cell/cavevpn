//go:build linux

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/linux"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

const (
	keyFolder   = "/var/lib/cvlab"
	journalPath = "/var/lib/cvlab/journal"
)

// keyOf is the file with the client key for one exit. Each exit knows the computer
// by a key of its own, as it does when the files come from two providers.
func keyOf(exit string) string { return filepath.Join(keyFolder, "client"+exit+".key") }

// keygen makes the client key where it is used and prints only the public half.
func keygen(args []string) error {
	keyPath := keyOf(strings.Join(args, ""))
	if b, err := os.ReadFile(keyPath); err == nil {
		k, err := wgtypes.ParseKey(strings.TrimSpace(string(b)))
		if err != nil {
			return err
		}
		fmt.Println(k.PublicKey())
		return nil
	}
	k, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return err
	}
	fmt.Println(k.PublicKey())
	return os.WriteFile(keyPath, []byte(k.String()), 0o600)
}

// planFile is a test plan without secrets.
type planFile struct {
	Strict     bool
	Hold       bool
	Key        string // the exit it is for, empty for the first
	PublicKey  string
	Endpoint   string
	Addresses  []string
	AllowedIPs []string
	Keepalive  int
	MTU        int
	DNS        []string
	LAN        []struct {
		Prefix, Protocol string
		Port             uint16
		Seconds          int
	}
	Bootstrap []struct{ Address, Protocol string }
}

func readPlan(path string) (platform.Plan, error) {
	var f planFile
	var p platform.Plan
	b, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return p, err
	}
	p.OperationID, p.Generation, p.Strict, p.Hold = "op-lab", 1, f.Strict, f.Hold
	if f.Endpoint != "" {
		raw, err := os.ReadFile(keyOf(f.Key))
		if err != nil {
			return p, err
		}
		priv, err := wgtypes.ParseKey(strings.TrimSpace(string(raw)))
		if err != nil {
			return p, err
		}
		pub, err := base64.StdEncoding.DecodeString(f.PublicKey)
		if err != nil {
			return p, err
		}
		t := &platform.Tunnel{PrivateKey: priv[:], PublicKey: pub, Endpoint: netip.MustParseAddrPort(f.Endpoint),
			Keepalive: time.Duration(f.Keepalive) * time.Second, MTU: f.MTU}
		for _, a := range f.Addresses {
			t.Addresses = append(t.Addresses, netip.MustParsePrefix(a))
		}
		for _, a := range f.AllowedIPs {
			t.AllowedIPs = append(t.AllowedIPs, netip.MustParsePrefix(a))
		}
		p.Tunnel = t
	}
	for _, s := range f.DNS {
		p.DNS.Manage = true
		p.DNS.Servers = append(p.DNS.Servers, netip.MustParseAddr(s))
	}
	for _, l := range f.LAN {
		x := platform.LANAllow{Prefix: netip.MustParsePrefix(l.Prefix), Protocol: l.Protocol, Port: l.Port}
		if l.Seconds > 0 {
			at := time.Now().Add(time.Duration(l.Seconds) * time.Second)
			x.ExpiresAt = &at
		}
		p.LAN = append(p.LAN, x)
	}
	for _, x := range f.Bootstrap {
		p.Bootstrap = append(p.Bootstrap, platform.Bootstrap{Address: netip.MustParseAddrPort(x.Address), Protocol: x.Protocol})
	}
	return p, nil
}

// steps passes everything on to the journal of the product and counts. With
// crashAt it kills the process right after the numbered entry was written, like
// a crash of the agent would.
type steps struct {
	platform.Recorder
	n, crashAt int
}

func (s *steps) done(err error) error {
	if s.n++; err == nil && s.n == s.crashAt {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
	return err
}

func (s *steps) Intend(r platform.Resource) error { return s.done(s.Recorder.Intend(r)) }
func (s *steps) IntendAll(rs []platform.Resource) error {
	return s.done(local.IntendAll(s.Recorder, rs...))
}
func (s *steps) Observed(r platform.Resource) error { return s.done(s.Recorder.Observed(r)) }
func (s *steps) Released(id string) error           { return s.done(s.Recorder.Released(id)) }

type result struct {
	Action   string
	OK       bool
	Code     string                   `json:",omitempty"`
	Params   map[string]any           `json:",omitempty"`
	Cause    string                   `json:",omitempty"`
	Millis   map[string]float64       `json:",omitempty"`
	Verified *platform.Verification   `json:",omitempty"`
	States   []platform.ResourceState `json:",omitempty"`
	Caps     any                      `json:",omitempty"`
	Counters *agentapi.Counters       `json:",omitempty"`
	Steps    int                      `json:",omitempty"`
	// Kernel times, to compare with what other containers captured.
	HeldAt     int64 `json:",omitempty"`
	ReleaseAt  int64 `json:",omitempty"`
	ReleasedAt int64 `json:",omitempty"`
}

func (r *result) fail(err error) {
	r.OK = err == nil
	if err == nil {
		return
	}
	var ae *agentapi.Error
	if errors.As(err, &ae) {
		r.Code, r.Params = ae.Code, ae.Params
		if ae.Cause != nil {
			r.Cause = ae.Cause.Error() // lab only: the product never prints this
		}
		return
	}
	r.Code, r.Cause = "UNEXPECTED", err.Error()
}

func driver(args []string) error {
	fs := flag.NewFlagSet("driver", flag.ExitOnError)
	planPath := fs.String("plan", "/etc/cvlab/plan.json", "plan to apply")
	crashAt := fs.Int("crash-at", 0, "kill this process after the n-th journal write")
	noGuard := fs.Bool("without-guard", false, "skip the guard, to prove that the leak test can fail")
	override := fs.Bool("override", false, "also undo what somebody else changed")
	after := fs.String("after", "", "the plan of the connection before: begin with its guard, as the service that made it has it")
	hold := fs.Bool("hold", false, "stay alive after the action and watch the system, like the agent does")
	seconds := fs.Int("for", 5, "how long to observe")
	if len(args) == 0 {
		return errors.New("driver needs an action")
	}
	action := args[0]
	_ = fs.Parse(args[1:])

	ctx := context.Background()
	a := linux.New(linux.Options{})
	log, err := journal.Open(journalPath, journal.Options{})
	if err != nil {
		return err
	}
	defer log.Close()
	op := journal.Op{ID: fmt.Sprintf("%s-%d", action, os.Getpid()), Kind: action, StartedAt: time.Now()}
	j := &steps{Recorder: log.Recorder(op.ID), crashAt: *crashAt}
	res := result{Action: action, Millis: map[string]float64{}}
	timed := func(name string, f func() error) error {
		t := time.Now()
		err := f()
		res.Millis[name] = float64(time.Since(t).Microseconds()) / 1000
		return err
	}

	switch action {
	case "caps":
		c := a.Capabilities(ctx)
		res.Caps, res.OK = c, true
	case "connect", "verify", "prepare", "guard":
		p, err := readPlan(*planPath)
		if err != nil {
			return err
		}
		if *after != "" {
			before, err := readPlan(*after)
			if err != nil {
				return err
			}
			if err := a.Guard(ctx, before, j); err != nil {
				return err
			}
		}
		start := time.Now()
		if err := log.Begin(op); err != nil {
			return err
		}
		steps := []struct {
			name string
			run  func() error
		}{
			{"prepare", func() error { return a.Prepare(ctx, p, j) }},
			{"guard", func() error {
				if *noGuard {
					return nil
				}
				return a.Guard(ctx, p, j)
			}},
			{"activate", func() error { return a.Activate(ctx, p, j) }},
			{"verify", func() error {
				v, err := a.Verify(ctx, p)
				res.Verified = &v
				return err
			}},
		}
		err = nil
		for _, s := range steps {
			if action != "connect" && action != s.name && !(action == "guard" && s.name == "prepare") {
				continue
			}
			if err = timed(s.name, s.run); err != nil {
				break
			}
		}
		_ = log.End(op.ID)
		res.Millis["total"] = float64(time.Since(start).Microseconds()) / 1000
		res.fail(err)
	case "held":
		// What the engine does: hold, bring the tunnel up, check it for a while,
		// then let the applications through.
		p, err := readPlan(*planPath)
		if err != nil {
			return err
		}
		p.Hold = true
		err = func() error {
			if err := timed("prepare", func() error { return a.Prepare(ctx, p, j) }); err != nil {
				return err
			}
			if err := timed("guard", func() error { return a.Guard(ctx, p, j) }); err != nil {
				return err
			}
			res.HeldAt = time.Now().UnixNano()
			if err := timed("activate", func() error { return a.Activate(ctx, p, j) }); err != nil {
				return err
			}
			if err := timed("verify", func() error {
				v, err := a.Verify(ctx, p)
				res.Verified = &v
				return err
			}); err != nil {
				return err
			}
			time.Sleep(time.Duration(*seconds) * time.Second)
			p.Hold = false
			res.ReleaseAt = time.Now().UnixNano()
			err := timed("release", func() error { return a.Guard(ctx, p, j) })
			res.ReleasedAt = time.Now().UnixNano()
			return err
		}()
		res.fail(err)
	case "inspect":
		s, err := a.Inspect(ctx, log.Resources())
		res.States = s
		res.fail(err)
	case "restore":
		s, err := a.Restore(ctx, log.Resources(), *override, j)
		res.States = s
		res.fail(err)
	case "remove":
		err := a.RemoveOwned(ctx)
		if err == nil {
			_ = os.Remove(journalPath)
		}
		res.fail(err)
	case "counters":
		c, err := a.ReadCounters(ctx)
		res.Counters = &c
		res.fail(err)
	case "observe":
		return observe(a, *planPath, time.Duration(*seconds)*time.Second)
	default:
		return fmt.Errorf("unknown action %q", action)
	}
	res.Steps = j.n
	if err := printJSON(res); err != nil {
		return err
	}
	if *hold {
		ev, err := a.Observe(ctx)
		if err != nil {
			return err
		}
		for e := range ev {
			_ = printJSON(map[string]any{"Kind": e.Kind, "Network": e.Network})
		}
	}
	if !res.OK {
		os.Exit(3)
	}
	return nil
}

// observe applies the guard of a plan when there is one, so that repairs can be
// tested, and prints every event as it arrives together with the CPU time used.
func observe(a *linux.Adapter, planPath string, d time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	if p, err := readPlan(planPath); err == nil && p.Tunnel != nil {
		if err := a.Guard(ctx, p, nil); err != nil {
			return err
		}
	}
	ev, err := a.Observe(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	var before syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &before)
	n := 0
	for e := range ev {
		n++
		_ = printJSON(map[string]any{"Kind": e.Kind, "Network": e.Network, "AfterMs": time.Since(start).Milliseconds()})
	}
	var after syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &after)
	cpu := time.Duration(after.Utime.Nano() + after.Stime.Nano() - before.Utime.Nano() - before.Stime.Nano())
	return printJSON(map[string]any{"Events": n, "CPUMicros": cpu.Microseconds(), "Seconds": d.Seconds(),
		"Wakeups": after.Nvcsw - before.Nvcsw})
}

// bench repeats the connection and prints every sample. It writes to the
// journal of the product, because waiting for the disk is part of the time.
func bench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	planA := fs.String("plan", "/etc/cvlab/plan.json", "first plan")
	planB := fs.String("switch-to", "", "second plan, to measure a switch")
	n := fs.Int("n", 20, "repetitions")
	_ = fs.Parse(args)
	ctx := context.Background()
	a := linux.New(linux.Options{})
	p, err := readPlan(*planA)
	if err != nil {
		return err
	}
	path := journalPath + ".bench"
	defer os.Remove(path)
	log, err := journal.Open(path, journal.Options{})
	if err != nil {
		return err
	}
	defer log.Close()
	if err := a.RemoveOwned(ctx); err != nil {
		return err
	}
	out := map[string][]float64{}
	add := func(k string, t time.Time) { out[k] = append(out[k], float64(time.Since(t).Microseconds())/1000) }
	run := func(p platform.Plan, prefix string) error {
		// The way the engine connects: applications wait until the check passed.
		p.Hold = true
		start := time.Now()
		op := journal.Op{ID: fmt.Sprint(start.UnixNano()), Kind: "connect", StartedAt: start}
		rec := log.Recorder(op.ID)
		if err := log.Begin(op); err != nil {
			return err
		}
		defer log.End(op.ID)
		add(prefix+"journal_begin", start)
		t := time.Now()
		if err := a.Prepare(ctx, p, rec); err != nil {
			return fmt.Errorf("prepare: %w", err)
		}
		add(prefix+"prepare", t)
		t = time.Now()
		if err := a.Guard(ctx, p, rec); err != nil {
			return fmt.Errorf("guard: %w", err)
		}
		add(prefix+"guard", t)
		add(prefix+"until_guarded", start)
		t = time.Now()
		if err := a.Activate(ctx, p, rec); err != nil {
			return fmt.Errorf("activate: %w %v", err, errors.Unwrap(err))
		}
		add(prefix+"activate", t)
		t = time.Now()
		v, err := a.Verify(ctx, p)
		if err != nil {
			return err
		}
		add(prefix+"verify", t)
		add(prefix+"until_verified", start)
		if v.Tunnel.Status != "pass" || v.Block.Status != "pass" || v.DNS.Status != "pass" {
			return fmt.Errorf("not verified: %+v", v)
		}
		p.Hold = false
		t = time.Now()
		if err := a.Guard(ctx, p, rec); err != nil {
			return fmt.Errorf("release: %w", err)
		}
		add(prefix+"release", t)
		add(prefix+"until_open", start)
		return nil
	}
	for i := 0; i < *n; i++ {
		if _, err := a.Restore(ctx, log.Resources(), false, log.Recorder("restore")); err != nil {
			return err
		}
		// The kernel finishes the removal later and makes the next change wait for
		// it. Nobody connects again within that moment.
		time.Sleep(300 * time.Millisecond)
		if err := run(p, ""); err != nil {
			return err
		}
	}
	if *planB != "" {
		q, err := readPlan(*planB)
		if err != nil {
			return err
		}
		for i := 0; i < *n; i++ {
			next := q
			if i%2 == 1 {
				next = p
			}
			if err := run(next, "switch_"); err != nil {
				return err
			}
		}
	}
	return printJSON(out)
}
