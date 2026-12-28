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
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/linux"
)

const (
	keyPath     = "/var/lib/cvlab/client.key"
	journalPath = "/var/lib/cvlab/journal.json"
)

// keygen makes the client key where it is used and prints only the public half.
func keygen([]string) error {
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
		raw, err := os.ReadFile(keyPath)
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

// journal is a small durable recorder. With crashAt it kills the process right
// after the numbered entry reached the disk, like a power cut would.
type journal struct {
	Resources map[string]platform.Resource
	Order     []string
	step      int
	crashAt   int
}

func openJournal(crashAt int) (*journal, error) {
	j := &journal{Resources: map[string]platform.Resource{}, crashAt: crashAt}
	b, err := os.ReadFile(journalPath)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	return j, json.Unmarshal(b, j)
}

func (j *journal) save() error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(journalPath), "j-")
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), journalPath); err != nil {
		return err
	}
	j.step++
	if j.crashAt != 0 && j.step == j.crashAt {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
	return nil
}

func (j *journal) put(r platform.Resource) error {
	if old, ok := j.Resources[r.ID]; ok {
		if r.Previous == "" {
			r.Previous = old.Previous
		}
	} else {
		j.Order = append(j.Order, r.ID)
	}
	j.Resources[r.ID] = r
	return j.save()
}

func (j *journal) Intend(r platform.Resource) error {
	if old, ok := j.Resources[r.ID]; ok && r.Written == "" {
		r.Written = old.Written
	}
	return j.put(r)
}
func (j *journal) Observed(r platform.Resource) error { return j.put(r) }
func (j *journal) Released(id string) error {
	delete(j.Resources, id)
	var keep []string
	for _, o := range j.Order {
		if o != id {
			keep = append(keep, o)
		}
	}
	j.Order = keep
	return j.save()
}

func (j *journal) list() []platform.Resource {
	var out []platform.Resource
	for _, id := range j.Order {
		out = append(out, j.Resources[id])
	}
	return out
}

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
	hold := fs.Bool("hold", false, "stay alive after the action and watch the system, like the agent does")
	seconds := fs.Int("for", 5, "how long to observe")
	if len(args) == 0 {
		return errors.New("driver needs an action")
	}
	action := args[0]
	_ = fs.Parse(args[1:])

	ctx := context.Background()
	a := linux.New(linux.Options{})
	j, err := openJournal(*crashAt)
	if err != nil {
		return err
	}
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
		start := time.Now()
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
		s, err := a.Inspect(ctx, j.list())
		res.States = s
		res.fail(err)
	case "restore":
		s, err := a.Restore(ctx, j.list(), *override, j)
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
	res.Steps = j.step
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

// bench repeats the connection and prints every sample.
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
	out := map[string][]float64{}
	add := func(k string, t time.Time) { out[k] = append(out[k], float64(time.Since(t).Microseconds())/1000) }
	run := func(p platform.Plan, prefix string) error {
		// The way the engine connects: applications wait until the check passed.
		p.Hold = true
		start := time.Now()
		t := start
		if err := a.Prepare(ctx, p, nil); err != nil {
			return fmt.Errorf("prepare: %w", err)
		}
		add(prefix+"prepare", t)
		t = time.Now()
		if err := a.Guard(ctx, p, nil); err != nil {
			return fmt.Errorf("guard: %w", err)
		}
		add(prefix+"guard", t)
		add(prefix+"until_guarded", start)
		t = time.Now()
		if err := a.Activate(ctx, p, nil); err != nil {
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
		if err := a.Guard(ctx, p, nil); err != nil {
			return fmt.Errorf("release: %w", err)
		}
		add(prefix+"release", t)
		add(prefix+"until_open", start)
		return nil
	}
	for i := 0; i < *n; i++ {
		if err := a.RemoveOwned(ctx); err != nil {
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
