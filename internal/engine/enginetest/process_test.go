//go:build linux || darwin

package enginetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	lists "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns/relay"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/engine/daemon"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/resolver"
)

// TestMain lets this test program be the agent. It is a process of its own that
// can really be killed, with the whole agent in it and a pretend computer that
// lives in a file.
func TestMain(m *testing.M) {
	switch os.Getenv("CAVEVPN_TEST_ROLE") {
	case "agent":
		agentProcess(os.Getenv("CAVEVPN_TEST_DIR"), os.Getenv("CAVEVPN_TEST_DIE"))
	case "client":
		clientProcess(os.Getenv("CAVEVPN_TEST_DIR"))
	}
	if len(os.Args) > 1 && os.Args[1] == "dns-relay" {
		os.Exit(relay.Main(os.Args[2:], os.Stdin, os.Stdout))
	}
	// Go notes every file that a test opens. That note has no room either while a
	// test makes the disk full, and then everything counts as failed. Without it the
	// result of this package is not kept for the next time, and that is all.
	flag.Parse()
	_ = flag.Set("test.testlogfile", "")
	os.Exit(m.Run())
}

func socket(dir string) ipc.Unix { return ipc.Unix{Path: filepath.Join(dir, "run", "agent.sock")} }

// secretFiles keeps secrets over a restart. They are made up for the test.
type secretFiles struct {
	*fakeSecrets
	path, die string
}

func newSecretFiles(path, die string) *secretFiles {
	s := &secretFiles{&fakeSecrets{m: map[string][]byte{}, state: "ready"}, path, die}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s.m)
		s.n = len(s.m) + 100
	}
	return s
}

func (s *secretFiles) Put(ctx context.Context, kind string, v []byte) (string, error) {
	ref, err := s.fakeSecrets.Put(ctx, kind, v)
	if err == nil {
		err = s.save()
	}
	if s.die == "Secret" && !spared(filepath.Dir(s.path)) {
		suicide()
	}
	return ref, err
}

func (s *secretFiles) Delete(ctx context.Context, ref string) error {
	return errors.Join(s.fakeSecrets.Delete(ctx, ref), s.save())
}

func (s *secretFiles) save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(s.m)
	return os.WriteFile(s.path, b, 0o600)
}

// spared is true for as long as a test has the agent live, also at the step where
// it is to die later.
func spared(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "spared"))
	return err == nil
}

func suicide() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

func agentProcess(dir, die string) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	computer := newOS(filepath.Join(dir, "computer"))
	holds, waited := os.Getenv("CAVEVPN_TEST_HOLD"), sync.Once{}
	computer.before = func(ctx context.Context, step string) (err error) {
		if step == die && !spared(dir) {
			suicide()
		}
		if _, no := os.Stat(filepath.Join(dir, "armed")); step == holds && no == nil {
			waited.Do(func() { // the system takes its time, until somebody interrupts it
				_ = os.WriteFile(filepath.Join(dir, "held"), nil, 0o600)
				<-ctx.Done()
				err = ctx.Err()
			})
		}
		return err
	}
	o := engine.Options{Adapter: computer, Secrets: newSecretFiles(filepath.Join(dir, "secrets"), die), Resolver: newDNS(), Lists: lists.Files, Dir: filepath.Join(dir, "agent"), Version: "0.0.0", Platform: "linux-x64",
		Download: func(context.Context, filters.Source, string, time.Time) (*filters.List, error) {
			return nil, &filters.Error{Reason: filters.ReasonUnreachable}
		},
		Address: func(context.Context, string, bool, []netip.Addr) (netip.Addr, error) {
			return netip.Addr{}, errors.New("no answer")
		},
		Lookup: func(context.Context, string, []netip.Addr) ([]netip.Addr, error) {
			return nil, errors.New("no such host")
		},
		Probe: func(context.Context, netip.Addr) error { return nil },
	}
	o.Boot = os.Getenv("CAVEVPN_TEST_BOOT")
	if p := os.Getenv("CAVEVPN_TEST_UNBOUND"); p != "" {
		o.Resolver = realResolver(dir, p)
	}
	if err := daemon.Run(ctx, daemon.Config{Engine: o, Transport: socket(dir), Ready: func() { fmt.Println("ready") }}); err != nil {
		fmt.Println("failed:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func realResolver(dir, unbound string) *resolver.Service {
	account, err := relay.FindAccount("cavevpn-dns")
	if err != nil {
		panic(err)
	}
	run := filepath.Join(dir, "run", "dns")
	resolver.Sweep(run, account)
	self, _ := os.Executable()
	return resolver.NewService(resolver.Options{Unbound: unbound, RelayCommand: []string{self, "dns-relay"}, Account: account, Dir: run,
		Addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, Port: 53})
}

// clientProcess is an app of the user this process runs as.
func clientProcess(dir string) {
	nc, err := net.Dial("unix", socket(dir).Path)
	if err != nil {
		fmt.Println("no connection")
		os.Exit(1)
	}
	f, err := ipc.NewClient(nc).Do(context.Background(), contracts.Envelope{Command: "core.snapshot", Payload: []byte("{}")})
	switch {
	case err != nil:
		fmt.Println(err)
	case f.Error != nil:
		fmt.Println(f.Error.ReasonCode)
	default:
		fmt.Println("answered")
	}
	os.Exit(0)
}

// machine is a computer whose agent is a process.
type machine struct {
	t    *testing.T
	w    *world
	dir  string
	proc *exec.Cmd
	out  *bytes.Buffer
	env  []string
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	dir, err := os.MkdirTemp("", "cv") // a socket needs a short path
	if err != nil {
		t.Fatal(err)
	}
	reg, err := schema.Load()
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, dir: dir}
	m.w = &world{t: t, dir: filepath.Join(dir, "agent"), reg: reg, os: newOS("")}
	t.Cleanup(func() {
		if m.proc != nil {
			_ = m.proc.Process.Kill()
			_ = m.proc.Wait()
		}
		os.RemoveAll(dir)
	})
	if err := daemon.Allow(m.w.dir, strconv.Itoa(os.Getuid())); err != nil {
		t.Fatal(err)
	}
	return m
}

// copy is the same computer once more.
func (m *machine) copy(t *testing.T) *machine {
	t.Helper()
	n := newMachine(t)
	if err := errors.Join(os.RemoveAll(n.dir), os.Mkdir(n.dir, 0o755), os.CopyFS(filepath.Join(n.dir, "agent"), os.DirFS(m.w.dir))); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"secrets", "computer"} {
		if b, err := os.ReadFile(filepath.Join(m.dir, f)); err == nil {
			if err := os.WriteFile(filepath.Join(n.dir, f), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return n
}

// start runs the agent. With die it kills itself at that step.
func (m *machine) start(die string) {
	m.t.Helper()
	self, err := os.Executable()
	if err != nil {
		m.t.Fatal(err)
	}
	m.out = &bytes.Buffer{}
	m.proc = exec.Command(self)
	m.proc.Env = append([]string{"CAVEVPN_TEST_ROLE=agent", "CAVEVPN_TEST_DIR=" + m.dir, "CAVEVPN_TEST_DIE=" + die, "PATH=" + os.Getenv("PATH")}, m.env...)
	m.proc.Stdout, m.proc.Stderr = m.out, m.out
	if err := m.proc.Start(); err != nil {
		m.t.Fatal(err)
	}
}

// app connects as soon as the agent listens.
func (m *machine) app() *app {
	m.t.Helper()
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		c, err := net.Dial("unix", socket(m.dir).Path)
		if err == nil {
			return m.w.talk(c, "")
		}
		if time.Now().After(end) {
			m.t.Fatalf("the agent does not listen: %v\n%s", err, m.out)
		}
	}
}

// ended waits for the end of the process and says how it ended.
func (m *machine) ended() string {
	m.t.Helper()
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			_ = m.proc.Process.Signal(syscall.SIGQUIT) // shows where it hangs
		}
	}()
	_ = m.proc.Wait()
	close(done)
	s := m.proc.ProcessState.Sys().(syscall.WaitStatus)
	m.proc = nil
	if s.Signaled() {
		return s.Signal().String()
	}
	return "exit " + strconv.Itoa(s.ExitStatus())
}

func (m *machine) stop() {
	m.t.Helper()
	_ = m.proc.Process.Signal(syscall.SIGTERM)
	if how := m.ended(); how != "exit 0" {
		m.t.Fatalf("the agent stopped with %s\n%s", how, m.out)
	}
}

func (m *machine) kill() {
	m.t.Helper()
	_ = m.proc.Process.Kill()
	m.ended()
}

// powerCut is the end of everything that lives in memory only.
func (m *machine) powerCut() {
	m.t.Helper()
	newOS(filepath.Join(m.dir, "computer")).set((*fakeOS).startAgain)
	m.env = append(m.env, "CAVEVPN_TEST_BOOT=after-the-power-cut")
}

func (m *machine) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(m.dir, name))
	return strings.Fields(strings.ReplaceAll(string(b), " ", "_"))
}

func (m *machine) computer() computer { return newOS(filepath.Join(m.dir, "computer")).c }

func (m *machine) console(lang string, more func(*rescue.Console)) (*rescue.Console, *bytes.Buffer) {
	out := &bytes.Buffer{}
	c := &rescue.Console{Lang: lang, Yes: true, In: strings.NewReader(""), Out: out, Journal: filepath.Join(m.w.dir, rescue.JournalFile), Admin: true,
		Command: "sudo cavevpn", Start: "START-IT", Stop: "STOP-IT",
		Dial:   func() (net.Conn, error) { return net.Dial("unix", socket(m.dir).Path) },
		System: func() (rescue.System, error) { return newOS(filepath.Join(m.dir, "computer")), nil },
		Lock: func(wait time.Duration) (io.Closer, error) {
			return rescue.Lock(filepath.Join(m.w.dir, rescue.LockFile), wait)
		}}
	if more != nil {
		more(c)
	}
	return c, out
}

// prepared is a computer with an exit and two profiles, and no connection yet.
func prepared(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	m.start("")
	a := m.app()
	a.until("OFF")
	a.addExit("Athens", "203.0.113.1:51820")
	a.addProfile("p1", set{"failureMode": "strict"})
	a.addProfile("p2", nil)
	m.stop()
	return m
}

// stepsOfAConnection is everything that is done to the system for one.
func (m *machine) stepsOfAConnection() (steps []string) {
	m.t.Helper()
	probe := m.copy(m.t)
	probe.start("")
	a := probe.app()
	a.until("OFF")
	before := len(probe.lines("computer.calls"))
	a.wantOp(a.connect("p1"), "ok", "")
	for _, s := range probe.lines("computer.calls")[before:] {
		if !slices.Contains(steps, s) {
			steps = append(steps, s)
		}
	}
	probe.stop()
	if len(steps) < 12 {
		m.t.Fatalf("only %v", steps)
	}
	m.t.Logf("%d steps: %v", len(steps), steps)
	return steps
}

// sealed fails when an application could reach the Internet outside the tunnel
// at any time after the guard was first there.
func (m *machine) sealed() {
	m.t.Helper()
	flow, closed := m.lines("computer.flow"), false
	for _, f := range flow {
		if f == "closed" {
			closed = true
		} else if closed && !strings.HasPrefix(f, "tunnel") {
			m.t.Fatalf("traffic left without the tunnel: %v", flow)
		}
	}
	if !closed {
		m.t.Fatalf("nothing was ever closed: %v", flow)
	}
}

func (m *machine) clean() {
	m.t.Helper()
	c := m.computer()
	if c.Guard != nil || c.Boot || c.Tunnel != "" || c.Route || len(c.DNS) > 0 {
		m.t.Fatalf("something is left: %+v", c)
	}
}

func TestProcessKeepsProtectionOverRestart(t *testing.T) {
	m := prepared(t)
	m.start("")
	a := m.app()
	a.until("OFF")
	a.wantOp(a.connect("p1"), "ok", "")
	a.until("EXIT_ACTIVE")
	m.stop()
	if c := m.computer(); c.Guard == nil || !c.Boot {
		t.Error("stopping the service opened the guard")
	}
	m.start("")
	a = m.app()
	a.until("EXIT_ACTIVE")
	m.kill()
	m.start("")
	a = m.app()
	a.until("EXIT_ACTIVE")
	m.sealed()
	a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
	a.until("OFF")
	m.clean()
	m.stop()
}

// The agent is killed at every step of a connection. Whatever it left behind, it
// goes on without an unprotected moment, it does so after a second death at the
// same place, and somebody without it can undo everything.
func TestProcessKilledAtEveryStep(t *testing.T) {
	ready := prepared(t)
	steps := ready.stepsOfAConnection()
	for _, step := range steps {
		t.Run(strings.ReplaceAll(step, "/", "-"), func(t *testing.T) {
			t.Parallel()
			die := func(t *testing.T) *machine {
				m := ready.copy(t)
				m.start(step)
				a := m.app()
				a.until("OFF")
				b := a.snap().Revision
				// It dies before or after the answer, both are fine.
				_, _ = a.c.Do(context.Background(), contracts.Envelope{Command: "connection.connect", Payload: []byte(`{"profileId":"p1"}`), IdempotencyKey: "connect-and-die", ExpectedRevision: &b})
				if how := m.ended(); how != "killed" {
					t.Fatalf("it ended with %s\n%s", how, m.out)
				}
				return m
			}
			m := die(t)
			m.start(step) // and once more at the same place
			gone := make(chan struct{})
			go func() { _ = m.proc.Wait(); close(gone) }()
			select {
			case <-gone:
				m.proc = nil
			case <-time.After(3 * time.Second):
				// It took another way this time.
				_ = m.proc.Process.Kill()
				<-gone
				m.proc = nil
			}
			m.start("")
			a := m.app()
			if step == "Prepare" {
				// Nothing had been changed yet, so there is nothing to go on with.
				a.until("OFF")
				m.clean()
			} else {
				a.until("EXIT_ACTIVE")
				m.sealed()
			}
			m.kill()

			m = die(t)
			c, out := m.console("en", nil)
			was := m.computer()
			if code := c.Doctor(context.Background()); code != rescue.Attention || !strings.Contains(out.String(), "START-IT") {
				t.Errorf("doctor says %d\n%s", code, out)
			}
			if stopped := strings.Contains(out.String(), "Cave VPN stops traffic"); stopped != (was.Guard != nil) {
				t.Errorf("guard %v, but doctor says\n%s", was.Guard, out)
			}
			for _, secret := range []string{"203.0.113", "10.7.0"} {
				if strings.Contains(out.String(), secret) {
					t.Errorf("an address in\n%s", out)
				}
			}
			if now := m.computer(); !same(was, now) {
				t.Error("doctor changed something")
			}
			for i := range 2 { // twice does no harm
				c, out = m.console("en", nil)
				if code := c.Recover(context.Background()); code != rescue.Fine {
					t.Errorf("recovery %d says %d\n%s", i, code, out)
				}
				m.clean()
			}
			m.start("")
			a = m.app()
			a.until("OFF")
			m.clean()
			a.wantOp(a.connect("p1"), "ok", "")
			m.stop()

			// This time the whole computer goes down at that moment.
			m = die(t)
			kept, before := m.computer().Boot, len(m.lines("computer.flow"))
			m.powerCut()
			m.start("")
			a = m.app()
			if step == "Prepare" {
				a.until("OFF")
				m.clean()
			} else {
				a.until("EXIT_ACTIVE")
				if flow := m.lines("computer.flow")[before:]; kept && slices.Contains(flow, "open") {
					t.Errorf("the guard was made to last, but applications reached %v", flow)
				}
			}
			m.stop()

			m = die(t)
			m.powerCut()
			c, out = m.console("en", nil)
			if code := c.Recover(context.Background()); code != rescue.Fine {
				t.Errorf("recovery after a power cut says %d\n%s", code, out)
			}
			m.clean()
		})
	}
}

// Somebody removes the app while a connection is on its way. Linux undoes
// everything through the service and stops it then. macOS and Windows stop it
// first, and the program of the console does the rest. Afterwards the computer
// is started again, and nothing of ours may be there or come back.
func TestRemovedDuringAChange(t *testing.T) {
	ready := prepared(t)
	steps := ready.stepsOfAConnection()
	for _, step := range steps {
		for way, stopFirst := range map[string]bool{"through the service": false, "without it": true} {
			t.Run(strings.ReplaceAll(step, "/", "-")+", "+way, func(t *testing.T) {
				t.Parallel()
				m := ready.copy(t)
				m.env = append(m.env, "CAVEVPN_TEST_HOLD="+step)
				m.start("")
				a := m.app()
				a.until("OFF")
				if err := os.WriteFile(filepath.Join(m.dir, "armed"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				op := a.ask("connection.connect", set{"profileId": "p1"})
				for end := time.Now().Add(15 * time.Second); ; time.Sleep(5 * time.Millisecond) {
					if _, err := os.Stat(filepath.Join(m.dir, "held")); err == nil {
						break
					}
					if time.Now().After(end) {
						t.Fatalf("it never came to %s", step)
					}
				}
				if o := a.ask("operations.get", set{"operationId": op["operationId"]}); o["result"] != "pending" {
					t.Fatalf("the change is over already: %v", o)
				}
				if stopFirst {
					m.stop()
				}
				c, out := m.console("en", nil)
				if code := c.Recover(context.Background()); code != rescue.Fine {
					t.Fatalf("it says %d\n%s", code, out)
				}
				m.clean()
				if !stopFirst {
					m.stop()
					m.clean()
				}
				m.powerCut()
				m.clean()
				if now := newOS(filepath.Join(m.dir, "computer")).now(); now != "open" {
					t.Errorf("after the next start applications reach %q", now)
				}
				c, out = m.console("en", nil)
				if code := c.Recover(context.Background()); code != rescue.Fine || !strings.Contains(out.String(), "There is nothing to undo.") {
					t.Errorf("something is left to undo: %d\n%s", code, out)
				}
				// Somebody installs it again. It does not go on with the old change.
				m.env = append(m.env, "CAVEVPN_TEST_HOLD=")
				m.start("")
				m.app().until("OFF")
				m.clean()
				m.stop()
			})
		}
	}
}

func same(a, b computer) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// connected is a computer whose agent was killed while it was connected.
func connected(t *testing.T) *machine {
	t.Helper()
	m := prepared(t)
	m.start("")
	a := m.app()
	a.until("OFF")
	a.wantOp(a.connect("p1"), "ok", "")
	m.kill()
	return m
}

// A key is stored before the exit it belongs to. When the agent dies in between,
// the next one removes the key, and an exit that was removed never comes back.
func TestKilledBetweenAKeyAndItsExit(t *testing.T) {
	m := prepared(t)
	keys := func(want int) {
		t.Helper()
		var n int
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if n = len(newSecretFiles(filepath.Join(m.dir, "secrets"), "").m); n == want {
				return
			}
		}
		t.Fatalf("%d keys instead of %d", n, want)
	}
	exits := func(a *app) []any { return a.ask("exits.list", set{})["items"].([]any) }
	m.start("Secret")
	a := m.app()
	a.until("OFF")
	d := a.ask("exits.inspect", set{"format": "wireguard", "content": wg(berlin, "")})
	b, _ := json.Marshal(set{"handle": d["handle"], "label": "Berlin", "locationId": nil, "locationKind": "unknown", "costNote": nil})
	base := a.snap().Revision
	_, _ = a.c.Do(context.Background(), contracts.Envelope{Command: "exits.save", Payload: b, IdempotencyKey: "save-and-die", ExpectedRevision: &base})
	if how := m.ended(); how != "killed" {
		t.Fatalf("it ended with %s\n%s", how, m.out)
	}
	keys(2) // so there really is one too many
	m.start("")
	a = m.app()
	a.until("OFF")
	keys(1)
	if x := exits(a); len(x) != 1 || x[0].(map[string]any)["label"] != "Athens" {
		t.Errorf("exits %v", x)
	}

	a.ask("exits.remove", set{"exitId": exits(a)[0].(map[string]any)["exitId"]})
	for range 2 {
		m.kill()
		m.start("")
		a = m.app()
		a.until("OFF")
		if x := exits(a); len(x) != 0 {
			t.Errorf("a removed exit is back: %v", x)
		}
		a.refused("connection.connect", set{"profileId": "p1"}, "NO_SAFE_EXIT")
		keys(0)
	}
	m.stop()
}

func TestRecoverWithoutUsableJournal(t *testing.T) {
	for _, how := range []string{"damaged", "missing"} {
		m := connected(t)
		path := filepath.Join(m.w.dir, rescue.JournalFile)
		if how == "damaged" {
			if err := os.WriteFile(path, []byte("this is not a journal\nat all\nreally\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		c, out := m.console("en", nil)
		if code := c.Doctor(context.Background()); code != rescue.Attention || strings.Contains(out.String(), "is damaged") != (how == "damaged") {
			t.Errorf("%s: doctor says %d\n%s", how, code, out)
		}
		c, out = m.console("en", nil)
		if code := c.Recover(context.Background()); code != rescue.Fine {
			t.Fatalf("%s: %d\n%s", how, code, out)
		}
		m.clean()
		m.start("")
		a := m.app()
		a.until("OFF")
		a.wantOp(a.connect("p1"), "ok", "")
		m.stop()
	}
}

func TestRecoverLeavesWhatOthersChanged(t *testing.T) {
	m := connected(t)
	theirs := newOS(filepath.Join(m.dir, "computer"))
	theirs.set(func(o *fakeOS) { o.c.Foreign["dns"], o.c.DNS = true, []string{"192.0.2.53"} })
	c, out := m.console("en", nil)
	if code := c.Doctor(context.Background()); code != rescue.Attention || !strings.Contains(out.String(), "Another program changed these") {
		t.Errorf("doctor says %d\n%s", code, out)
	}
	c, out = m.console("en", nil)
	if code := c.Recover(context.Background()); code != rescue.Fine || !strings.Contains(out.String(), "The DNS setting (dns)") {
		t.Errorf("recovery says %d\n%s", code, out)
	}
	if now := m.computer(); now.Guard != nil || now.Boot || now.Route || now.Tunnel != "" || !slices.Equal(now.DNS, []string{"192.0.2.53"}) {
		t.Errorf("left is %+v", now)
	}
	if strings.Contains(out.String(), "192.0.2.53") {
		t.Errorf("an address in\n%s", out)
	}
	m.start("")
	m.app().until("OFF")
	m.stop()
}

func TestRecoverAsksFirst(t *testing.T) {
	m := connected(t)
	for answer, code := range map[string]int{"": rescue.Attention, "n\n": rescue.Attention, "maybe\n": rescue.Attention, "y\n": rescue.Fine} {
		if answer == "y\n" {
			continue
		}
		c, out := m.console("en", func(c *rescue.Console) { c.Yes, c.In = false, strings.NewReader(answer) })
		if got := c.Recover(context.Background()); got != code || m.computer().Guard == nil || !strings.Contains(out.String(), "without the VPN") {
			t.Errorf("%q gives %d\n%s", answer, got, out)
		}
	}
	c, out := m.console("el", func(c *rescue.Console) { c.Yes, c.In = false, strings.NewReader("ναι\n") })
	if got := c.Recover(context.Background()); got != rescue.Fine || !strings.Contains(out.String(), "χωρίς το VPN") {
		t.Errorf("%d\n%s", got, out)
	}
	m.clean()
}

func TestRecoverThroughTheRunningAgent(t *testing.T) {
	m := connected(t)
	m.start("")
	a := m.app()
	a.until("EXIT_ACTIVE")
	c, out := m.console("en", nil)
	if code := c.Doctor(context.Background()); code != rescue.Fine || !strings.Contains(out.String(), "DNS program: Unbound 1.26.3. The Unbound that comes with Cave VPN is used.\n") {
		t.Errorf("doctor says %d\n%s", code, out)
	}
	c, out = m.console("en", func(c *rescue.Console) { c.JSON = true })
	c.Doctor(context.Background())
	if err := m.w.reg.Files["recovery-report.schema.json"].ValidateJSON(out.Bytes()); err != nil {
		t.Errorf("%v in %s", err, out)
	}
	c, out = m.console("en", func(c *rescue.Console) {
		c.System = func() (rescue.System, error) {
			return nil, errors.New("the running agent owns the network")
		}
	})
	if code := c.Recover(context.Background()); code != rescue.Fine {
		t.Fatalf("%d\n%s", code, out)
	}
	a.until("OFF")
	m.clean()
	m.kill()
	m.start("")
	m.app().until("OFF")
	m.clean()
	m.stop()
}

// An agent that hangs keeps the network. Two programs must never change it at
// the same time, so the person has to stop the service first.
func TestRecoverDoesNotCompete(t *testing.T) {
	m := connected(t)
	m.start("")
	m.app().until("EXIT_ACTIVE")
	_ = m.proc.Process.Signal(syscall.SIGSTOP)
	time.Sleep(200 * time.Millisecond) // until all of it stands still
	defer func() { _ = m.proc.Process.Signal(syscall.SIGCONT) }()
	c, out := m.console("en", nil)
	if code := c.Recover(context.Background()); code != rescue.Cannot || !strings.Contains(out.String(), "STOP-IT") || m.computer().Guard == nil {
		t.Errorf("%d\n%s", code, out)
	}
}

func TestRecoverNeedsRights(t *testing.T) {
	m := connected(t)
	c, out := m.console("en", func(c *rescue.Console) { c.Admin = false })
	if code := c.Recover(context.Background()); code != rescue.Cannot || !strings.Contains(out.String(), "administrator") || m.computer().Guard == nil {
		t.Errorf("%d\n%s", code, out)
	}
	c, out = m.console("en", func(c *rescue.Console) { c.Admin = false })
	if code := c.Doctor(context.Background()); code != rescue.Cannot || !strings.Contains(out.String(), "sudo cavevpn doctor") {
		t.Errorf("%d\n%s", code, out)
	}
}

// The third place that shows the state, next to the window and the tray.
func TestStatusSaysWhatTheServiceSays(t *testing.T) {
	m := connected(t)
	c, out := m.console("en", nil)
	if code := c.Status(context.Background()); code != rescue.Attention || !strings.HasPrefix(out.String(), "I cannot confirm the current protection.\n") || !strings.Contains(out.String(), "START-IT") {
		t.Errorf("without a service %d\n%s", code, out)
	}
	c, out = m.console("en", func(c *rescue.Console) { c.JSON = true })
	if code := c.Status(context.Background()); code != rescue.Attention || out.Len() != 0 {
		t.Errorf("a program gets %d and %q", code, out)
	}
	c, out = m.console("en", func(c *rescue.Console) { c.Dial = func() (net.Conn, error) { return nil, os.ErrPermission } })
	if code := c.Status(context.Background()); code != rescue.Cannot || strings.Contains(out.String(), "START-IT") {
		t.Errorf("without access %d\n%s", code, out)
	}

	m.start("")
	a := m.app()
	a.until("EXIT_ACTIVE")
	c, out = m.console("en", nil)
	op := a.snap().Operation
	if code := c.Status(context.Background()); code != rescue.Fine || !strings.HasPrefix(out.String(), "External exit active\nExit: Athens\n") || op != nil && !strings.Contains(out.String(), op.OperationID) {
		t.Errorf("%d\n%s", code, out)
	}
	c, out = m.console("el", nil)
	if c.Status(context.Background()); !strings.HasPrefix(out.String(), "Εξωτερική έξοδος ενεργή\nΈξοδος: Athens\n") {
		t.Errorf("in Greek\n%s", out)
	}
	c, out = m.console("en", func(c *rescue.Console) { c.JSON = true })
	c.Status(context.Background())
	if err := m.w.reg.Files["snapshot.schema.json"].ValidateJSON(out.Bytes()); err != nil {
		t.Errorf("%v in %s", err, out)
	}

	o := a.ask("connection.disconnect", set{})
	a.until("OFF")
	c, out = m.console("en", nil)
	if c.Status(context.Background()); !strings.HasPrefix(out.String(), "VPN is off\nOperation: disconnect · ") || !strings.Contains(out.String(), "("+o["operationId"].(string)+")") {
		t.Errorf("after the end\n%s", out)
	}
	m.stop()
}

func TestNothingToRecover(t *testing.T) {
	m := prepared(t)
	c, out := m.console("en", nil)
	if code := c.Recover(context.Background()); code != rescue.Fine || !strings.Contains(out.String(), "nothing to undo") {
		t.Errorf("%d\n%s", code, out)
	}
}

// Only the people recorded at the installation are answered, whoever else can
// reach the socket.
func TestProcessKnowsItsUsers(t *testing.T) {
	if os.Getenv("CAVEVPN_LAB") == "" || os.Getuid() != 0 {
		t.Skip("needs the lab, where there are other users")
	}
	m := newMachine(t)
	if err := errors.Join(daemon.Allow(m.w.dir, "1501"), os.Chmod(m.dir, 0o755)); err != nil {
		t.Fatal(err)
	}
	m.start("")
	m.app().until("OFF")
	// The folder of the test program is closed to other users.
	self := filepath.Join(m.dir, "client")
	b, err := os.ReadFile("/proc/self/exe")
	if err == nil {
		err = os.WriteFile(self, b, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	for uid, want := range map[uint32]string{1501: "answered", 1502: "PERMISSION_DENIED"} {
		cmd := exec.Command(self)
		cmd.Env = []string{"CAVEVPN_TEST_ROLE=client", "CAVEVPN_TEST_DIR=" + m.dir}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
		b, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(b)); got != want {
			t.Errorf("user %d gets %q, %v", uid, got, err)
		}
	}
	m.stop()
}
