package nethelper

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// busy is the pretend machine with a device that is connected all the time.
type busy struct {
	*machine
	c *clock
}

func (m busy) Observe(_ context.Context, _ netstate.View, st *Status) error {
	st.Peers = append(st.Peers, PeerStatus{ID: "d1", InKernel: true, LastHandshake: m.c.Now()})
	return nil
}

var (
	right4 = map[string]netip.Addr{"ex-1": netip.MustParseAddr("203.0.113.9"), "ex-2": netip.MustParseAddr("203.0.113.19")}
	right6 = map[string]netip.Addr{"ex-1": netip.MustParseAddr("2001:db8:9::9"), "ex-2": netip.MustParseAddr("2001:db8:19::19")}
	other4 = netip.MustParseAddr("198.51.100.77")
	other6 = netip.MustParseAddr("2001:db8:77::77")
)

// full is a gateway with full protection and two exits. Nothing runs in the
// background, so every check happens when the test asks for it.
type full struct {
	*rig
	exit string // the one in use
	n    int
}

func fullProtection(t *testing.T) *full {
	r := fresh(t)
	for _, c := range netstate.Categories {
		_, err := r.PutFilter(bg, FilterArgs{Category: c, Domains: []string{"one.example.com"}})
		r.must(err)
	}
	y := exit()
	y.ID, y.Label, y.PublicKey, y.OwnKey = "ex-2", "Other", key(3), key(204)
	y.Endpoint, y.Address4 = netip.MustParseAddrPort("203.0.113.19:51820"), netip.MustParseAddr("10.84.0.41")
	_, err := r.SaveExit(ExitSaveArgs{Exit: y, PrivateKey: make([]byte, 32)})
	r.must(err)
	for id := range right4 {
		x := r.st.Exits[id]
		x.Expected4, x.Expected6 = right4[id], right6[id]
		r.st.Exits[id] = x
	}
	p := r.awayPolicy()
	p.Profiles[1].Combined, p.Profiles[1].Filters = true, netstate.Categories
	p.Verifier = "https://address.example/ip"
	r.apply("c1", p)
	_, err = r.Confirm(bg, "c1")
	r.must(err)
	f := &full{rig: r, exit: "ex-1"}
	f.alone()
	return f
}

func (f *full) alone() {
	f.Stop()
	f.sys = busy{f.m, f.c}
}

// says sets what websites see from now on. An invalid address is silence.
func (f *full) says(v4, v6 netip.Addr) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.m.outside = func() (ExitIP, error) { return ExitIP{V4: v4, V6: v6, ObservedAt: f.c.Now()}, nil }
}

func (f *full) silent() { f.says(netip.Addr{}, netip.Addr{}) }

// later is the next regular check in which the service is asked again.
func (f *full) later() time.Duration {
	f.c.advance(addressEvery + time.Second)
	return f.checkAll(bg)
}

// use moves the profile to an exit.
func (f *full) use(exit string) {
	f.t.Helper()
	f.n++
	p, id := f.view().Policy.Clone(), fmt.Sprint("move", f.n)
	p.Revision++
	p.Profiles[1].ExitID = exit
	f.apply(id, p)
	_, err := f.Confirm(bg, id)
	f.must(err)
	f.exit = exit
}

// restart is a new helper on the same disk with a kernel that knows nothing.
func (f *full) restart() {
	f.t.Helper()
	m := newMachine()
	m.exits, m.outside = f.m.exits, f.m.outside
	f.rig = boot(f.t, f.dir, m, f.c)
	f.alone()
}

func (f *full) want(path, status string) {
	f.t.Helper()
	if a := f.health["away"].Address; f.m.path("d1") != path || a.Status != status {
		f.t.Fatalf("path %s, address %+v, want path %s and %s", f.m.path("d1"), a, path, status)
	}
}

const (
	shut = "closed"
	open = "GATEWAY_EXIT"
)

func TestAnAddressResultBelongsToOneExit(t *testing.T) {
	t.Run("a right exit says nothing about the next one", func(t *testing.T) {
		f := fullProtection(t)
		f.says(right4["ex-1"], right6["ex-1"])
		f.later()
		f.want(open, "pass")
		f.says(other4, right6["ex-2"])
		f.use("ex-2")
		f.want(open, "unknown")
		if len(f.wake) == 0 {
			t.Error("the new exit is not asked about at once")
		}
		f.checkAll(bg) // without any waiting
		f.want(shut, "fail")
	})
	t.Run("a wrong exit does not close the next one", func(t *testing.T) {
		f := fullProtection(t)
		f.says(other4, right6["ex-1"])
		f.later()
		f.want(shut, "fail")
		f.silent()
		f.use("ex-2")
		f.want(open, "unknown")
		f.checkAll(bg)
		f.want(open, "unknown")
		f.use("ex-1") // still nobody said that this one is right again
		f.want(shut, "fail")
		f.says(right4["ex-1"], right6["ex-1"])
		f.later()
		f.want(open, "pass")
	})
	t.Run("a right answer from before a break does not count", func(t *testing.T) {
		f := fullProtection(t)
		f.says(right4["ex-1"], right6["ex-1"])
		f.later()
		f.use("ex-2")
		f.says(other4, right6["ex-1"])
		f.use("ex-1")
		f.want(open, "unknown")
		f.checkAll(bg) // without any waiting
		f.want(shut, "fail")
	})
	t.Run("another expected address is another question", func(t *testing.T) {
		f := fullProtection(t)
		f.says(other4, right6["ex-1"])
		f.later()
		f.use("ex-2")
		x := f.st.Exits["ex-1"]
		x.Expected4 = other4 // the owner had declared the wrong one
		_, err := f.SaveExit(ExitSaveArgs{Exit: x})
		f.must(err)
		f.silent()
		f.use("ex-1")
		f.want(open, "unknown")
	})
	t.Run("a removed exit leaves nothing behind", func(t *testing.T) {
		f := fullProtection(t)
		f.says(other4, right6["ex-1"])
		f.later()
		f.use("ex-2")
		f.must(f.RemoveExit("ex-1"))
		if b, err := os.ReadFile(filepath.Join(f.dir, fileWrong)); err != nil || strings.Contains(string(b), "ex-1") {
			t.Fatalf("%s %v", b, err)
		}
	})
}

// A service can be gone for good. Then the owner switches the check off or
// chooses another service, but the wrong answer is not forgotten by that.
func TestTheOwnerCanLeaveASilentService(t *testing.T) {
	f := fullProtection(t)
	service := func(url string) {
		t.Helper()
		f.n++
		p, id := f.view().Policy.Clone(), fmt.Sprint("service", f.n)
		p.Revision++
		p.Verifier = url
		f.apply(id, p)
		_, err := f.Confirm(bg, id)
		f.must(err)
	}
	f.says(other4, right6["ex-1"])
	f.later()
	f.silent()
	service("")
	f.want(open, "unknown")
	service("https://address.example/ip")
	f.want(shut, "fail")
	f.checkAll(bg)
	f.want(shut, "fail")
	f.says(right4["ex-1"], right6["ex-1"])
	service("https://other.example/ip")
	f.want(shut, "fail")
	f.checkAll(bg) // without any waiting
	f.want(open, "pass")
}

func TestAWrongAddressSurvivesARestart(t *testing.T) {
	f := fullProtection(t)
	f.says(other4, right6["ex-1"])
	f.later()
	f.silent()
	for range 2 {
		f.restart()
		f.want(shut, "fail") // before the first question
		f.checkAll(bg)
		f.want(shut, "fail")
	}
	if st, err := f.Status(bg); err != nil || st.Seen["ex-1"].V4 != other4 {
		t.Fatalf("the owner cannot see which address was wrong: %+v %v", st.Seen, err)
	}
	f.says(right4["ex-1"], right6["ex-1"])
	f.later()
	f.want(open, "pass")
	f.silent()
	f.restart()
	f.want(open, "unknown")

	// A file that cannot be read is no reason to open.
	if err := os.WriteFile(filepath.Join(f.dir, fileWrong), []byte("[{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Host: host(), Dir: f.dir, System: newMachine(), Clock: f.c, Seed: seed}); err == nil {
		t.Fatal("started without knowing which exits are wrong")
	}
}

// Whatever happens between two questions, devices pass nothing from a wrong
// answer until the right one to the same question. Every address family counts.
func TestOnlyTheRightAnswerClearsAWrongOne(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	f := fullProtection(t)
	f.silent()
	f.later()
	type wrong struct{ v4, v6 bool }
	want, outcome := map[string]*wrong{"ex-1": {}, "ex-2": {}}, [2]string{"silent", "silent"}
	var steps []string
	for range 150 {
		step := ""
		switch r.IntN(5) {
		case 0:
			f.restart()
			step = "restart"
		case 1:
			step = "move"
			f.use(map[string]string{"ex-1": "ex-2", "ex-2": "ex-1"}[f.exit])
		default:
			var a [2]netip.Addr
			for i, good := range []netip.Addr{right4[f.exit], right6[f.exit]} {
				bad := []netip.Addr{other4, other6}[i]
				outcome[i] = []string{"silent", "right", "wrong"}[r.IntN(3)]
				a[i] = map[string]netip.Addr{"right": good, "wrong": bad}[outcome[i]]
			}
			f.says(a[0], a[1])
			step = outcome[0] + "/" + outcome[1]
		}
		steps = append(steps, step)
		w := want[f.exit]
		closed := func(when string) {
			t.Helper()
			if got := f.m.path("d1") == shut; got != (w.v4 || w.v6) {
				t.Fatalf("%s: closed is %v after %s", when, got, strings.Join(steps[max(0, len(steps)-12):], ", "))
			}
		}
		if step == "restart" || step == "move" {
			// The answers of before belong to the other exit now.
			closed("before the first question")
			f.silent()
			outcome = [2]string{"silent", "silent"}
		}
		f.c.advance([]time.Duration{0, addressStale, 3 * time.Hour}[r.IntN(3)])
		f.later()
		for i, bad := range []*bool{&w.v4, &w.v6} {
			if outcome[i] != "silent" && (step != "restart" && step != "move") {
				*bad = outcome[i] == "wrong"
			}
		}
		closed("after the question")
	}
}

// A check can end while something else changes the gateway. The gate has to
// follow afterwards, also when the next check finds nothing new.
func TestTheGateFollowsWhenACheckMetAChange(t *testing.T) {
	f := fullProtection(t)
	f.says(other4, right6["ex-1"])
	f.change.Lock()
	again := f.later()
	f.change.Unlock()
	if again > time.Second {
		t.Errorf("the next look is only after %v", again)
	}
	f.later()
	f.want(shut, "fail")
}

func TestFalseSignaturesAreNoSilence(t *testing.T) {
	for code, want := range map[byte]bool{6: true, 7: true, 8: true, 10: true, 12: true, 9: false, 22: false, 23: false, 0: false} {
		r := dnsmessage.Resource{Body: &dnsmessage.OPTResource{Options: []dnsmessage.Option{{Code: 10, Data: []byte("cookie12")}, {Code: 15, Data: []byte{0, code, 'x'}}}}}
		if falseSignatures(r) != want {
			t.Errorf("reason %d", code)
		}
	}
	if falseSignatures(dnsmessage.Resource{Body: &dnsmessage.OPTResource{Options: []dnsmessage.Option{{Code: 15, Data: []byte{0}}}}}) || falseSignatures(dnsmessage.Resource{Body: &dnsmessage.AResource{}}) {
		t.Error("a broken option counts")
	}
}

func TestWrongAddressOnDiskNamesNoService(t *testing.T) {
	f := fullProtection(t)
	f.says(other4, netip.Addr{})
	f.later()
	b, err := os.ReadFile(filepath.Join(f.dir, fileWrong))
	f.must(err)
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil || len(list) != 1 || list[0]["wrong4"] != true || list[0]["wrong6"] != nil || strings.Contains(string(b), "address.example") {
		t.Fatalf("%s %v", b, err)
	}
}
