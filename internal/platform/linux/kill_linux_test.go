package linux

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

// The next start recognises a guard by what was announced before the kernel got
// it. That works only as long as the kernel gives every rule back the way it was
// sent, so every kind of guard is tried.
func TestTheKernelKeepsWhatWasAnnounced(t *testing.T) {
	needKernel(t)
	dummyUplink(t)
	t.Cleanup(func() { _ = removeGuard() })
	soon := time.Now().Add(time.Hour)
	exit4, exit6 := netip.MustParseAddrPort("192.0.2.9:51820"), netip.MustParseAddrPort("[2001:db8:77::9]:443")
	inside := []insideNet{
		{index: 1, routes: []insideRoute{{to: netip.MustParsePrefix("172.17.0.0/16")}, {to: netip.MustParsePrefix("fd00:17::/64")}}},
		{index: 2, routes: []insideRoute{{to: netip.MustParsePrefix("10.5.0.0/25")}}},
	}
	lan := []platform.LANAllow{
		{Prefix: netip.MustParsePrefix("192.168.77.0/28"), Protocol: "udp", Port: 9999, ExpiresAt: &soon},
		{Prefix: netip.MustParsePrefix("192.168.77.9/32"), Protocol: "tcp", Port: 631},
		{Prefix: netip.MustParsePrefix("2001:db8:77::/64"), Protocol: "tcp", Port: 22, ExpiresAt: &soon},
	}
	accounts := map[policy.Account]uint32{policy.AccountAgent: 0, policy.AccountDNS: 977}
	plans := map[string]func(*platform.Plan){
		"plain":              func(*platform.Plan) {},
		"strict":             func(p *platform.Plan) { p.Strict = true },
		"held":               func(p *platform.Plan) { p.Hold = true },
		"both":               func(p *platform.Plan) { p.Strict, p.Hold = true, true },
		"with a home":        func(p *platform.Plan) { p.LAN = lan },
		"over IPv6":          func(p *platform.Plan) { p.Tunnel.Endpoint = exit6 },
		"two name servers":   func(p *platform.Plan) { p.DNS.Servers = append(p.DNS.Servers, netip.MustParseAddr("fd82:200::1")) },
		"names as they were": func(p *platform.Plan) { p.DNS = platform.DNS{} },
		"no tunnel, closed":  func(p *platform.Plan) { p.Tunnel, p.Strict = nil, true },
		"only filters": func(p *platform.Plan) {
			p.Tunnel, p.DNS.Servers = nil, []netip.Addr{netip.MustParseAddr("127.0.0.1")}
			p.Bootstrap = []platform.Bootstrap{{Address: netip.MustParseAddrPort("9.9.9.9:853"), Protocol: "tcp"}}
		},
	}
	try := func(name string, g policy.Guard, o guardOptions) {
		t.Helper()
		announced := ""
		live, err := applyGuard(g, o, time.Now(), func(_ liveGuard, next string) { announced = next })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if live.Digest != announced {
			t.Errorf("%s: the kernel gives back something else than it got", name)
		}
	}
	for name, change := range plans {
		p := testPlan()
		change(&p)
		for _, o := range []guardOptions{
			{Accounts: accounts, Hold: p.Hold},
			{Accounts: accounts, Hold: p.Hold, Endpoints: []netip.AddrPort{exit4, exit6}, Inside: inside},
		} {
			try(name, policy.BuildGuard(p, time.Now(), o.Endpoints...), o)
		}
	}
	try("from the start of the computer", policy.BootGuard(), guardOptions{})
}

// child is what the process that dies has to know.
type child struct {
	Dir    string
	Ports  []uint16 // of the exits it changes to, one after the other
	Moment string
}

func (c child) adapter(t *testing.T) (*Adapter, *journal.Journal) {
	t.Helper()
	j, err := journal.Open(filepath.Join(c.Dir, "journal"), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return New(Options{StateDir: filepath.Join(c.Dir, "state"), RunDir: filepath.Join(c.Dir, "run")}), j
}

func through(port uint16) platform.Plan {
	p := testPlan()
	p.DNS = platform.DNS{}
	p.Tunnel.Endpoint = netip.AddrPortFrom(p.Tunnel.Endpoint.Addr(), port)
	return p
}

// TestDies is the process that dies. It does nothing by itself.
func TestDies(t *testing.T) {
	needKernel(t)
	var c child
	if json.Unmarshal([]byte(os.Getenv("CAVEVPN_TEST_DIES")), &c) != nil {
		t.Skip("only for the test below")
	}
	a, j := c.adapter(t)
	for i, port := range c.Ports {
		if i == len(c.Ports)-1 {
			moment = func(now string) {
				if now == c.Moment {
					_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
				}
			}
		}
		if err := a.Guard(context.Background(), through(port), j.Recorder("op")); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("it is still alive")
}

func (c child) dies(t *testing.T) {
	t.Helper()
	b, _ := json.Marshal(c)
	p := exec.Command(os.Args[0], "-test.run=^TestDies$", "-test.v")
	p.Env = append(os.Environ(), "CAVEVPN_TEST_DIES="+string(b))
	out, err := p.CombinedOutput()
	var e *exec.ExitError
	if !errors.As(err, &e) || e.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("it did not die: %v\n%s", err, out)
	}
}

// guardIs asks a new process about the guard of the one that died.
func (c child) guardIs(t *testing.T, want string) {
	t.Helper()
	a, j := c.adapter(t)
	defer j.Close()
	states, err := a.Inspect(context.Background(), j.Resources())
	if err != nil {
		t.Fatal(err)
	}
	got := "missing"
	for _, s := range states {
		if s.Resource.ID == resGuard {
			got = s.State
		}
	}
	if got != want {
		t.Errorf("after %q the guard is %q, want %q", c.Moment, got, want)
	}
}

// addForeign does what another program would do: it opens our table.
func addForeign(t *testing.T) {
	t.Helper()
	c, err := nftables.New()
	if err != nil {
		t.Fatal(err)
	}
	tab := &nftables.Table{Name: tableName, Family: nftables.TableFamilyINet}
	c.InsertRule(&nftables.Rule{Table: tab, Chain: &nftables.Chain{Name: chainLeaving, Table: tab}, Exprs: []expr.Any{&expr.Verdict{Kind: expr.VerdictAccept}}})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
}

// The service can end at any moment of a change. The next one has to recognise
// the guard, or it holds everything until a person decides, and nobody has
// touched anything.
func TestAGuardSurvivesTheDeathOfItsProcess(t *testing.T) {
	needKernel(t)
	dummyUplink(t)
	moments := []string{"announced", "set", "noted", "unrecorded"}
	fresh := func(t *testing.T) child {
		t.Cleanup(func() { _ = removeGuard() })
		if err := removeGuard(); err != nil {
			t.Fatal(err)
		}
		return child{Dir: t.TempDir()}
	}
	for _, m := range moments {
		t.Run("the first guard, "+m, func(t *testing.T) {
			c := fresh(t)
			c.Moment, c.Ports = m, []uint16{1001}
			c.dies(t)
			want := "owned"
			if m == "announced" {
				want = "missing" // the kernel has nothing yet
			}
			c.guardIs(t, want)
		})
		for _, again := range moments {
			t.Run(m+", then "+again, func(t *testing.T) {
				c := fresh(t)
				c.Moment, c.Ports = m, []uint16{1001, 1002}
				c.dies(t)
				c.guardIs(t, "owned")
				c.Moment, c.Ports = again, []uint16{1003}
				c.dies(t)
				c.guardIs(t, "owned")
			})
		}
		t.Run("somebody changes it after "+m, func(t *testing.T) {
			c := fresh(t)
			c.Moment, c.Ports = m, []uint16{1001, 1002}
			c.dies(t)
			addForeign(t)
			c.guardIs(t, "changed-by-other")
			// A guard that is about to be replaced does not become ours by that.
			c.Moment, c.Ports = "announced", []uint16{1003}
			c.dies(t)
			c.guardIs(t, "changed-by-other")
			c.Moment = "set"
			c.dies(t)
			c.guardIs(t, "owned")
		})
	}
	t.Run("a half written note", func(t *testing.T) {
		c := fresh(t)
		c.Moment, c.Ports = "announced", []uint16{1001, 1002}
		c.dies(t)
		if err := os.WriteFile(filepath.Join(c.Dir, "run", local.TempPrefix+"1"), []byte(`{"digest":"`), 0o600); err != nil {
			t.Fatal(err)
		}
		c.guardIs(t, "owned")
	})
	t.Run("no room for a new note", func(t *testing.T) {
		c := fresh(t)
		run := filepath.Join(c.Dir, "run")
		if err := os.Mkdir(run, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mount("tmpfs", run, "tmpfs", 0, "size=8k,mode=700"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Unmount(run, 0) })
		a, j := c.adapter(t)
		if err := a.Guard(context.Background(), through(1001), j.Recorder("op")); err != nil {
			t.Fatal(err)
		}
		j.Close()
		if err := os.WriteFile(filepath.Join(run, "full"), make([]byte, 4096), 0o600); err != nil {
			t.Fatal(err)
		}
		if os.WriteFile(filepath.Join(run, "more"), []byte("x"), 0o600) == nil {
			t.Fatal("there is room, so this proves nothing")
		}
		_ = os.Remove(filepath.Join(run, "more"))
		c.Moment, c.Ports = "set", []uint16{1002}
		c.dies(t)
		c.guardIs(t, "owned")
	})
	t.Run("a note that cannot be written", func(t *testing.T) {
		c := fresh(t)
		if err := os.WriteFile(filepath.Join(c.Dir, "run"), nil, 0o600); err != nil { // where a folder should be
			t.Fatal(err)
		}
		a, j := c.adapter(t)
		defer j.Close()
		if err := a.Guard(context.Background(), through(1001), j.Recorder("op")); err == nil {
			t.Error("it does not say that the note is missing")
		}
		if live, err := readGuard(); err != nil || !live.Blocks {
			t.Errorf("the computer stays open because of a note: %+v %v", live, err)
		}
	})
	t.Run("the check after a start", func(t *testing.T) {
		c := fresh(t)
		c.Moment, c.Ports = "set", []uint16{1001, 1002}
		c.dies(t)
		a, j := c.adapter(t)
		defer j.Close()
		if f := a.checkBlock(through(1002)); f.ReasonCode == ReasonGuardChanged {
			t.Errorf("%+v", f)
		}
	})
}
