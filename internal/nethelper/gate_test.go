package nethelper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// answers lets a test decide what websites see through each exit.
type answers struct {
	busy
	say func(exit, service string) (ExitIP, error)
}

func (a answers) ExitAddress(_ context.Context, _ netstate.View, x netstate.Exit, service string) (ExitIP, error) {
	return a.say(x.ID, service)
}

func (f *full) answer(say func(exit, service string) (ExitIP, error)) {
	f.sys = answers{busy{f.m, f.c}, say}
}

// second gives the gateway another group whose profile leaves through ex-2.
// The device stays in full protection through ex-1, in slot 2.
func (f *full) second(edit func(*netstate.Profile)) {
	f.t.Helper()
	p := f.view().Policy.Clone()
	p.Revision++
	p.Profiles[0].Slot = 5 // nobody uses it here
	q := p.Profiles[1]
	q.ID, q.Slot, q.Combined, q.ExitID, q.Filters = "other", 3, false, "ex-2", []string{}
	if edit != nil {
		edit(&q)
	}
	p.Profiles = append(p.Profiles, q)
	g := p.Groups[0]
	g.ID, g.ProfileID = "second", "other"
	p.Groups = append(p.Groups, g)
	f.apply("second", p)
	_, err := f.Confirm(bg, "second")
	f.must(err)
}

func (f *full) service(url string) {
	f.t.Helper()
	f.n++
	p, id := f.view().Policy.Clone(), fmt.Sprint("service", f.n)
	p.Revision++
	p.Verifier = url
	f.apply(id, p)
	_, err := f.Confirm(bg, id)
	f.must(err)
}

// fails makes a step of the machine fail until it is called again with nil.
func (f *full) fails(step string, err error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if delete(f.m.failAt, step); err != nil {
		f.m.failAt[step] = err
	}
}

// works ends all of these failures.
func (f *full) works() {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	clear(f.m.failAt)
}

// said is what people hear about the path of the device.
func (f *full) said() string {
	f.t.Helper()
	st, err := f.Status(bg)
	f.must(err)
	i := slices.IndexFunc(st.Health, func(h Health) bool { return h.ProfileID == "away" })
	return st.Health[i].Gate
}

// window is a panel that somebody left open. It asks only when it hears that
// there is something new.
type window struct {
	f      *full
	events <-chan Event
	gate   string
}

func (f *full) window() *window {
	events, end := f.Watch()
	f.t.Cleanup(end)
	return &window{f, events, f.said()}
}

func (w *window) shows() string {
	w.f.t.Helper()
	for {
		select {
		case <-w.events:
			w.gate = w.f.said()
		default:
			return w.gate
		}
	}
}

// openFor lets time pass as the helper itself would, and tells for how long
// the device still had a way out.
func (f *full) openFor(limit time.Duration) (d time.Duration) {
	for f.m.path("d1") == open && d < limit {
		next := f.checkAll(bg)
		if f.m.path("d1") != open {
			break
		}
		f.c.advance(next)
		d += next
	}
	return d
}

// rightFirst is full protection whose address was just seen right.
func rightFirst(t *testing.T) *full {
	f := fullProtection(t)
	f.says(right4["ex-1"], right6["ex-1"])
	f.later()
	f.want(open, "pass")
	return f
}

// Another profile is broken. In a lower slot it is looked at first, and that
// must not end the questions about the address of this one.
func TestABrokenProfileDoesNotStopTheQuestionsOfAnother(t *testing.T) {
	for _, slot := range []int{1, 4} {
		f := rightFirst(t)
		f.second(func(p *netstate.Profile) { p.Slot = slot })
		f.later()
		f.m.mu.Lock()
		f.m.health = func(p netstate.Profile) Health {
			h := good()
			if p.ID == "other" { // its exit is gone
				h.Tunnel = Finding{Status: "fail", Code: "NO_SAFE_EXIT"}
			}
			return h
		}
		f.m.mu.Unlock()
		f.says(other4, other6)
		if d := f.openFor(24 * time.Hour); d > addressEvery+checkUsed {
			t.Errorf("slot %d: the wrong address is not seen for %v", slot, d)
		}
	}
}

// The disk takes nothing for a moment, exactly when the result changes.
func TestAFullDiskOnlyDelaysTheList(t *testing.T) {
	for _, wrong := range []bool{true, false} {
		f := fullProtection(t)
		f.says(other4, right6["ex-1"])
		disk := f.files
		full := func() { f.files.dir = filepath.Join(f.dir, "gone") }
		if wrong {
			full()
		}
		f.later()
		f.want(shut, "fail")
		if !wrong {
			f.says(right4["ex-1"], right6["ex-1"])
			full()
			f.later()
			f.want(open, "pass")
		}
		if !f.unsaved.Load() {
			t.Fatal("nobody remembers that the list was not written")
		}
		f.files = disk
		f.silent()
		f.checkAll(bg) // the next look, long before the next question
		f.restart()
		if got := f.m.path("d1") == shut; got != wrong {
			t.Errorf("wrong before the restart: %v, closed after it: %v", wrong, got)
		}
	}
}

// The path closes as soon as the answer is there. It waits neither for the
// question about another exit nor for a slow disk.
func TestTheGateGoesFirst(t *testing.T) {
	t.Run("before the next question", func(t *testing.T) {
		f := fullProtection(t)
		f.second(nil)
		during := ""
		f.answer(func(exit, _ string) (ExitIP, error) {
			if exit == "ex-1" {
				return ExitIP{V4: other4, V6: other6}, nil
			}
			during = f.m.path("d1")
			return ExitIP{}, errBoom
		})
		f.later()
		if during != shut {
			t.Errorf("%q while another exit is asked", during)
		}
	})
	for _, how := range []string{"check", "button"} {
		t.Run("before the disk, "+how, func(t *testing.T) {
			f := fullProtection(t)
			f.says(other4, other6)
			f.c.advance(addressEvery)
			events, end := f.Watch()
			defer end()
			f.wrongs.Lock() // a disk that does not come to an end
			done := make(chan bool)
			go func() {
				if how == "check" {
					f.checkAll(bg)
				} else {
					_, _ = f.CheckAddress(bg, "away")
				}
				close(done)
			}()
			for end := time.Now().Add(30 * time.Second); f.m.path("d1") != shut && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			if f.m.path("d1") != shut {
				t.Error("open for as long as the disk needs")
			}
			select {
			case <-events:
			case <-time.After(30 * time.Second):
				t.Error("nobody hears of it for as long as the disk needs")
			}
			f.wrongs.Unlock()
			<-done
		})
	}
}

// The kernel refuses once to close. Nobody may hear that the path is closed
// before it is, and the next look tries again.
func TestTheGateIsTriedAgain(t *testing.T) {
	for _, how := range []string{"button", "check", "check while a change waits"} {
		t.Run(how, func(t *testing.T) {
			f := rightFirst(t)
			if how == "check while a change waits" {
				f.second(nil)
				p := f.view().Policy.Clone()
				p.Revision++
				p.Profiles[2].Filters = []string{"ads"}
				_, err := f.Apply(bg, ApplyArgs{ChangeID: "wait", Policy: p, ConfirmWithin: 10 * time.Minute})
				f.must(err)
			}
			for len(f.wake) > 0 { // left over from the changes before
				<-f.wake
			}
			f.says(other4, right6["ex-1"])
			f.fails("gate", errBoom)
			if how == "button" {
				if _, err := f.CheckAddress(bg, "away"); err == nil || len(f.wake) == 0 {
					t.Errorf("error %v, waiting to be woken: %d", err, len(f.wake))
				}
			} else if next := f.later(); next > time.Second {
				t.Errorf("the next look is only after %v", next)
			}
			if f.m.path("d1") != open || f.said() != "unknown" {
				t.Fatalf("path %s, said is %q", f.m.path("d1"), f.said())
			}
			f.fails("gate", nil)
			if f.healthy {
				f.checkAll(bg)
			} else {
				f.must(f.Repair(bg)) // what the background does then
			}
			f.want(shut, "fail")
			if f.said() != "closed" {
				t.Errorf("closed, and said is %q", f.said())
			}
		})
	}
	// The kernel refuses to open, and then there is nothing to open any more.
	// What it did is not known, so it has to be told again.
	t.Run("the old value once more", func(t *testing.T) {
		f := fullProtection(t)
		f.says(other4, right6["ex-1"])
		f.later()
		f.says(right4["ex-1"], right6["ex-1"])
		f.fails("gate", errBoom)
		if _, err := f.CheckAddress(bg, "away"); err == nil {
			t.Fatal("opened")
		}
		f.says(other4, right6["ex-1"])
		f.fails("gate", nil)
		f.later()
		f.want(shut, "fail")
		if f.said() != "closed" {
			t.Errorf("closed, and said is %q for good", f.said())
		}
	})
	t.Run("a change that cannot close", func(t *testing.T) {
		f := rightFirst(t)
		p := f.view().Policy.Clone()
		p.Revision++
		p.Profiles[1].ExitID = "ex-2"
		f.fails("gate", errBoom)
		if _, err := f.Apply(bg, ApplyArgs{ChangeID: "c9", Policy: p, ConfirmWithin: time.Minute}); err == nil {
			t.Fatal("applied without closing first")
		}
		if f.m.path("d1") == open && f.said() == "closed" {
			t.Error("called closed while the device has a way out")
		}
	})
}

// Two profiles use one exit, and somebody presses the button of the other one.
func TestTheButtonClosesEveryProfileOfTheExit(t *testing.T) {
	f := fullProtection(t)
	f.second(func(p *netstate.Profile) { p.ExitID = "ex-1" })
	f.says(other4, right6["ex-1"])
	_, err := f.CheckAddress(bg, "other")
	f.must(err)
	f.want(shut, "fail")
}

// A machine that could not be built is closed, and the button does not open it.
func TestTheButtonOpensNothingOnABrokenMachine(t *testing.T) {
	f := rightFirst(t)
	f.fails("paths", errBoom)
	if err := f.Repair(bg); err == nil {
		t.Fatal("built")
	}
	h, err := f.CheckAddress(bg, "away")
	f.must(err)
	if f.m.path("d1") != shut || h.Address.Status != "pass" {
		t.Fatalf("path %s, %+v", f.m.path("d1"), h.Address)
	}
}

// The owner leaves a service while its last answer is still on the way.
func TestAServiceThatWasLeftSaysNothingMore(t *testing.T) {
	f := rightFirst(t)
	started, release, done := make(chan bool), make(chan bool), make(chan bool)
	f.answer(func(_, service string) (ExitIP, error) {
		if service != "https://address.example/ip" {
			return ExitIP{}, errBoom
		}
		close(started)
		<-release
		return ExitIP{V4: other4}, nil
	})
	f.c.advance(addressEvery + time.Second)
	go func() { f.checkAll(bg); close(done) }()
	<-started
	f.service("https://new.example/ip")
	close(release)
	<-done
	f.later()
	if f.m.path("d1") != open {
		t.Error("closed by a service that is not in use any more")
	}
}

// Two questions overlap. The one that was asked first is answered last, and
// what it says is older than what is known.
func TestAnOlderAnswerDoesNotReplaceANewerOne(t *testing.T) {
	for _, late := range []netip.Addr{right4["ex-1"], other4, {}} {
		f := fullProtection(t)
		started, release, done := make(chan bool), make(chan bool), make(chan bool)
		var n atomic.Int64
		newer := ExitIP{V4: other4, V6: right6["ex-1"]}
		if late == other4 {
			newer.V4 = right4["ex-1"]
		}
		f.answer(func(string, string) (ExitIP, error) {
			if n.Add(1) == 1 {
				close(started)
				<-release
				return ExitIP{V4: late}, nil
			}
			return newer, nil
		})
		f.c.advance(addressEvery + time.Second)
		go func() { f.checkAll(bg); close(done) }()
		<-started
		f.c.advance(3 * time.Second)
		_, err := f.CheckAddress(bg, "away")
		f.must(err)
		path := f.m.path("d1")
		close(release)
		<-done
		if f.m.path("d1") != path || f.seen["ex-1"].V4 != newer.V4 {
			t.Errorf("late answer %v: path %s before and %s after, seen %v", late, path, f.m.path("d1"), f.seen["ex-1"].V4)
		}
		asked := n.Load()
		f.checkAll(bg)
		if n.Load() == asked {
			t.Errorf("late answer %v: two answers differ, and nobody asks again", late)
		}
	}
}

// One family was wrong and is silent now. The path stays closed, so its wrong
// address has to stay on show beside the right one of the other family.
func TestTheWrongAddressStaysOnShow(t *testing.T) {
	for _, six := range []bool{true, false} {
		f := fullProtection(t)
		first, then := ExitIP{V4: right4["ex-1"], V6: other6}, ExitIP{V4: right4["ex-1"]}
		if !six {
			first, then = ExitIP{V4: other4, V6: right6["ex-1"]}, ExitIP{V6: right6["ex-1"]}
		}
		f.says(first.V4, first.V6)
		f.later()
		f.says(then.V4, then.V6)
		f.later()
		f.want(shut, "fail")
		for _, when := range []string{"before", "after"} {
			st, err := f.Status(bg)
			f.must(err)
			if got := st.Seen["ex-1"]; got.V4 != first.V4 || got.V6 != first.V6 {
				t.Errorf("%s a restart: closed because of %v %v, shown is %v %v", when, first.V4, first.V6, got.V4, got.V6)
			}
			f.restart()
		}
	}
	// The two ways out that the guide names.
	f := fullProtection(t)
	f.says(right4["ex-1"], other6)
	f.later()
	f.says(right4["ex-1"], netip.Addr{})
	f.service("https://other.example/ip")
	f.later()
	f.want(shut, "fail") // another service cannot see an address that is gone either
	f.service("")
	f.want(open, "unknown")
	f.service("https://address.example/ip")
	f.want(shut, "fail")
	x := f.st.Exits["ex-1"]
	f.use("ex-2")
	f.must(f.RemoveExit("ex-1"))
	x.ID = "ex-3"
	right4["ex-3"], right6["ex-3"] = right4["ex-1"], right6["ex-1"]
	defer func() { delete(right4, "ex-3"); delete(right6, "ex-3") }()
	_, err := f.SaveExit(ExitSaveArgs{Exit: x, PrivateKey: make([]byte, 32)})
	f.must(err)
	f.says(right4["ex-1"], netip.Addr{})
	f.use("ex-3")
	f.checkAll(bg)
	f.want(open, "unknown") // the other family has not answered for the new exit
}

// The gate can move later than the proof, or not at all. Whoever has a window
// open hears of it in every case.
func TestWindowsHearWhereTheGateIs(t *testing.T) {
	hears := func(f *full, w *window, want string) {
		t.Helper()
		if got := w.shows(); got != want || f.said() != want {
			t.Fatalf("a window shows %q, it is %q and should be %q", got, f.said(), want)
		}
	}
	for _, closing := range []bool{true, false} {
		begin := func(t *testing.T) (f *full, w *window, before, after string) {
			f = rightFirst(t) // one profile, because news about another would hide what is missing
			if closing {
				w = f.window()
				f.says(other4, right6["ex-1"])
				return f, w, "open", "closed"
			}
			f.says(other4, right6["ex-1"])
			f.later()
			w = f.window()
			f.says(right4["ex-1"], right6["ex-1"])
			return f, w, "closed", "open"
		}
		name := map[bool]string{true: "closing", false: "opening"}[closing]
		t.Run(name+" while somebody adds a device", func(t *testing.T) {
			f, w, before, after := begin(t)
			f.change.Lock()
			f.later()
			hears(f, w, before)
			f.change.Unlock()
			f.checkAll(bg)
			hears(f, w, after)
		})
		t.Run(name+", and the kernel refuses while a change waits", func(t *testing.T) {
			f, w, before, after := begin(t)
			p := f.view().Policy.Clone()
			p.Revision++
			_, err := f.Apply(bg, ApplyArgs{ChangeID: "wait", Policy: p, ConfirmWithin: 10 * time.Minute})
			f.must(err)
			f.change.Lock()
			f.later() // the proof is there, and the gate has to wait
			hears(f, w, before)
			f.change.Unlock()
			f.fails("gate", errBoom)
			f.checkAll(bg)
			hears(f, w, "unknown")
			f.works()
			f.checkAll(bg)
			hears(f, w, after)
		})
		t.Run(name+" with the button, and the kernel refuses", func(t *testing.T) {
			f, w, _, after := begin(t)
			f.fails("gate", errBoom)
			if _, err := f.CheckAddress(bg, "away"); err == nil {
				t.Fatal("it moved")
			}
			hears(f, w, "unknown")
			f.works()
			f.checkAll(bg)
			hears(f, w, after)
		})
	}
	t.Run("the machine cannot be built", func(t *testing.T) {
		f := rightFirst(t)
		w := f.window()
		f.fails("rules", errBoom)
		if f.Repair(bg) == nil {
			t.Fatal("it was built")
		}
		hears(f, w, f.said())
		f.works()
		f.must(f.Repair(bg))
		hears(f, w, "open")
	})
}

// The file is damaged. A gateway without an exit does not care, and on one
// with exits nobody knows which of them were wrong.
func TestADamagedListOfWrongAddresses(t *testing.T) {
	damage := []string{"", "null", "{}", "[{", "[{}]", `[{"exitId":"ex-1","publicKey":"x","want4":"nonsense"}]`, `{"exits":[],"sum":""}`}
	for _, b := range damage {
		t.Run(b, func(t *testing.T) {
			f := rightFirst(t)
			f.must(os.WriteFile(filepath.Join(f.dir, fileWrong), []byte(b), 0o600))
			f.silent()
			for range 2 { // the second start reads a whole list again
				f.c.advance(time.Minute)
				f.restart()
				f.want(shut, "fail")
				f.checkAll(bg)
				f.want(shut, "fail")
			}
			st, err := f.Status(bg)
			f.must(err)
			if len(st.SetAside) != 1 {
				t.Fatalf("set aside: %v", st.SetAside)
			}
			if kept, err := os.ReadFile(filepath.Join(f.dir, st.SetAside[0])); err != nil || string(kept) != b {
				t.Errorf("kept is %q, %v", kept, err)
			}
			f.says(right4["ex-1"], right6["ex-1"])
			f.later()
			f.want(open, "pass")
			f.silent()
			f.use("ex-2")
			f.want(shut, "fail") // this one was not seen yet
		})
	}
	r := fresh(t)
	r.quiet()
	r.must(r.RemoveExit("ex-1"))
	for _, b := range append(damage, "[]") {
		r.must(os.WriteFile(filepath.Join(r.dir, fileWrong), []byte(b), 0o600))
		m := newMachine()
		boot(t, r.dir, m, r.c).Stop()
		if m.path("d1") != "HOME_GATEWAY" {
			t.Errorf("%q: a gateway without any exit has path %s", b, m.path("d1"))
		}
	}
}

// Damage can leave a file that is still easy to read. An entry must not vanish
// for it, so whatever changes, the list is the same or counts as damaged.
func TestDamageThatStaysReadable(t *testing.T) {
	f := rightFirst(t)
	f.says(other4, right6["ex-1"])
	f.later()
	f.want(shut, "fail")
	path := filepath.Join(f.dir, fileWrong)
	whole, err := os.ReadFile(path)
	f.must(err)
	want, plain, err := unpackWrong(whole)
	if err != nil || plain || len(want) != 1 || !want[0].Wrong4 {
		t.Fatalf("%s: %+v, plain %v, %v", whole, want, plain, err)
	}
	for i := range whole {
		for _, c := range []byte{whole[i] ^ 1, whole[i] ^ 2, whole[i] ^ 0x20, '0', 'A', ' ', '"', '['} {
			b := slices.Clone(whole)
			b[i] = c
			if got, _, err := unpackWrong(b); err == nil && !reflect.DeepEqual(got, want) {
				t.Fatalf("%q at %d is accepted as %+v", c, i, got)
			}
		}
	}
	i := bytes.Index(whole, []byte(`"publicKey":"`)) + len(`"publicKey":"`)
	b := slices.Clone(whole)
	if b[i]++; !json.Valid(b) {
		t.Fatalf("%s", b)
	}
	f.must(os.WriteFile(path, b, 0o600))
	f.silent()
	f.restart()
	f.want(shut, "fail")
	if st, err := f.Status(bg); err != nil || len(st.SetAside) != 1 {
		t.Errorf("set aside: %v, %v", st.SetAside, err)
	}
}

// What looks unusual and is no damage: a list from before there was a sum, and
// an exit that was removed, also when the power was cut in the middle.
func TestAListThatIsNotDamaged(t *testing.T) {
	quiet := func(f *full) {
		t.Helper()
		if st, err := f.Status(bg); err != nil || len(st.SetAside) != 0 {
			t.Errorf("set aside: %v, %v", st.SetAside, err)
		}
	}
	t.Run("without a sum", func(t *testing.T) {
		f := rightFirst(t)
		f.says(other4, right6["ex-1"])
		f.later()
		path := filepath.Join(f.dir, fileWrong)
		whole, err := os.ReadFile(path)
		f.must(err)
		var file wrongList
		f.must(json.Unmarshal(whole, &file))
		f.must(os.WriteFile(path, file.Exits, 0o600))
		f.silent()
		f.restart()
		f.want(shut, "fail")
		quiet(f)
		if now, err := os.ReadFile(path); err != nil || !bytes.Equal(now, whole) {
			t.Errorf("the list has no sum after the start: %s, %v", now, err)
		}
		f.use("ex-2")
		f.want(open, "unknown") // nobody said anything about this one
	})
	t.Run("an exit was removed", func(t *testing.T) {
		f := rightFirst(t)
		f.says(other4, right6["ex-1"])
		f.later()
		path := filepath.Join(f.dir, fileWrong)
		before, err := os.ReadFile(path)
		f.must(err)
		f.silent()
		f.use("ex-2")
		f.must(f.RemoveExit("ex-1"))
		for _, cut := range []bool{false, true} {
			if cut { // the exit is gone, and its entry is still there
				f.must(os.WriteFile(path, before, 0o600))
			}
			f.restart()
			f.want(open, "unknown")
			quiet(f)
		}
	})
}

// Everything the owner and the machine can do, in many orders. The model knows
// one rule: a wrong answer stays with its exit until the right one, for each
// address family, and only that or missing proof closes a path.
func TestEveryOrderOfEvents(t *testing.T) {
	for number := range uint64(2) {
		r := rand.New(rand.NewPCG(number, 5))
		f := fullProtection(t)
		f.silent()
		f.later()
		type wrong struct{ v4, v6 bool }
		want := map[string]*wrong{"ex-1": {}, "ex-2": {}}
		other := map[string]string{"ex-1": "ex-2", "ex-2": "ex-1"}
		service, k := true, 0
		var steps []string
		check := func(when string) {
			t.Helper()
			w := want[f.exit]
			path := open
			if service && (w.v4 || w.v6) {
				path = shut
			}
			if got := f.m.path("d1"); got != path {
				t.Fatalf("seed %d, %s: path %s, model %+v, service %v, after %s", number, when, got, *w, service, strings.Join(steps[max(0, len(steps)-14):], ", "))
			}
		}
		change := func(how string) {
			k++
			p, id := f.view().Policy.Clone(), fmt.Sprint("m", k)
			p.Revision++
			switch how {
			case "service off":
				p.Verifier = ""
			case "service on":
				p.Verifier = "https://address.example/ip"
			case "other service":
				p.Verifier = fmt.Sprintf("https://s%d.example/ip", k)
			default:
				p.Profiles[1].ExitID = other[f.exit]
			}
			f.apply(id, p)
			switch how {
			case "move and back", "move and nobody confirms":
				f.exit = other[f.exit]
				check("while the change waits")
				if how == "move and back" {
					_, err := f.Rollback(bg, id)
					f.must(err)
				} else {
					f.c.advance(time.Minute)
				}
				f.exit = other[f.exit]
			case "restart while a move waits":
				f.Stop() // the old process is gone, with its timers
				f.restart()
			case "move":
				_, err := f.Confirm(bg, id)
				f.must(err)
				f.exit = other[f.exit]
			default:
				_, err := f.Confirm(bg, id)
				f.must(err)
				service = p.Verifier != ""
			}
		}
		for range 60 {
			step := []string{"answer", "answer", "answer", "button", "button", "restart", "move", "move and back", "move and nobody confirms",
				"restart while a move waits", "service off", "service on", "other service", "build again"}[r.IntN(14)]
			steps = append(steps, step)
			f.silent()
			switch step {
			case "answer", "button":
				w := want[f.exit]
				var a [2]netip.Addr
				for i, x := range []struct {
					right, other netip.Addr
					wrong        *bool
				}{{right4[f.exit], other4, &w.v4}, {right6[f.exit], other6, &w.v6}} {
					switch r.IntN(3) {
					case 0:
						steps[len(steps)-1] += " silent"
						continue
					case 1:
						a[i] = x.right
					case 2:
						a[i] = x.other
					}
					if service {
						*x.wrong = a[i] == x.other
					}
					steps[len(steps)-1] += fmt.Sprint(" ", a[i])
				}
				f.says(a[0], a[1])
				if step == "answer" {
					f.later()
				} else if _, err := f.CheckAddress(bg, "away"); service {
					f.must(err)
				}
			case "restart":
				f.restart()
			case "build again":
				f.must(f.Repair(bg))
			default:
				change(step)
			}
			check("right after")
			if r.IntN(2) == 0 {
				f.silent()
				f.c.advance([]time.Duration{0, time.Second, addressStale, 26 * time.Hour}[r.IntN(4)])
				f.checkAll(bg)
				check("after a silent look")
			}
		}
	}
}

// The same while steps of the machine and the disk fail now and then. In no
// moment may people hear "closed" while the device gets out. And when nothing
// fails any more, two looks bring the path to where the last real answers say,
// every open window shows it, and a restart finds it there.
func TestEveryOrderOfFailures(t *testing.T) {
	other := map[string]string{"ex-1": "ex-2", "ex-2": "ex-1"}
	for number := range uint64(2) {
		r := rand.New(rand.NewPCG(number, 7))
		f := fullProtection(t)
		f.silent()
		f.later()
		disk, w, k := f.files, f.window(), 0
		wrong := map[string]*[2]bool{"ex-1": {}, "ex-2": {}}
		var steps []string
		wants := func(when, path, said string) {
			t.Helper()
			t.Fatalf("seed %d, %s: path %s, people hear %s, a window shows %s, it should be %s and %s, after\n%s", number, when, f.m.path("d1"), f.said(), w.shows(), path, said, strings.Join(steps[max(0, len(steps)-12):], "\n"))
		}
		honest := func(when string) {
			t.Helper()
			if f.said() == "closed" && f.m.path("d1") == open {
				wants(when, shut, "closed")
			}
		}
		inUse := func() string { p := f.view().Policy; return p.ProfileByID("away").ExitID }
		settled := func(when string) {
			t.Helper()
			path, said := open, "open"
			if x := wrong[inUse()]; x[0] || x[1] {
				path, said = shut, "closed"
			}
			if f.m.path("d1") != path || f.said() != said || w.shows() != said {
				wants(when, path, said)
			}
		}
		restart := func() {
			f.restart()
			w = f.window()
		}
		for range 50 {
			step := []string{"answer", "answer", "answer", "button", "button", "restart", "move", "move and back", "move and nobody confirms",
				"build again", "fail", "fail", "full disk", "works again"}[r.IntN(14)]
			f.silent()
			switch step {
			case "answer", "button":
				x := inUse()
				var a [2]netip.Addr
				for i, both := range [][2]netip.Addr{{right4[x], other4}, {right6[x], other6}} {
					if n := r.IntN(3); n < 2 {
						a[i] = both[n]
					}
				}
				asked := false // a broken machine asks nobody
				f.says(a[0], a[1])
				f.m.mu.Lock()
				say := f.m.outside
				f.m.outside = func() (ExitIP, error) { asked = true; return say() }
				f.m.mu.Unlock()
				if step == "answer" {
					f.later()
				} else {
					_, _ = f.CheckAddress(bg, "away")
				}
				for i, other := range []netip.Addr{other4, other6} {
					if asked && a[i].IsValid() {
						wrong[x][i] = a[i] == other
					}
				}
				step += fmt.Sprint(" ", x, " ", a, ", asked ", asked)
			case "restart":
				f.files = disk
				f.checkAll(bg) // the disk works again, and one look has passed
				restart()
			case "build again":
				_ = f.Repair(bg)
			case "fail":
				at := []string{"gate", "gate", "rules", "paths", "resolvers", "sync", "tidy"}[r.IntN(7)]
				f.fails(at, errBoom)
				step += " " + at
			case "full disk":
				f.files.dir = filepath.Join(f.dir, "gone")
			case "works again":
				f.files = disk
				f.works()
			default:
				k++
				p, id := f.view().Policy.Clone(), fmt.Sprint("m", k)
				p.Revision++
				away := p.ProfileByID("away")
				away.ExitID = other[away.ExitID]
				_, err := f.Apply(bg, ApplyArgs{ChangeID: id, Policy: p, ConfirmWithin: time.Minute})
				honest("while a change waits")
				switch {
				case err != nil:
				case step == "move":
					_, err = f.Confirm(bg, id)
				case step == "move and back":
					_, err = f.Rollback(bg, id)
				default:
					f.c.advance(time.Minute)
				}
				step += fmt.Sprint(" ", err)
			}
			steps = append(steps, fmt.Sprintf("%s: %s, %s", step, f.m.path("d1"), f.said()))
			honest("right after")
			if r.IntN(3) > 0 {
				continue
			}
			f.files = disk
			f.works()
			f.silent()
			for range 2 {
				if !f.healthy {
					f.must(f.Repair(bg)) // what the background does then
				}
				f.checkAll(bg)
				f.c.advance(time.Second)
			}
			settled("nothing fails any more")
			if r.IntN(3) == 0 {
				restart()
				steps = append(steps, "restart")
				settled("after a restart")
			}
		}
	}
}

// Checks, buttons, changes and repairs at the same time. One exit is always
// wrong and was seen so, the other is always right. In no moment may the
// device have a way out through the wrong one.
func TestEverythingAtOnce(t *testing.T) {
	f := fullProtection(t)
	f.answer(func(exit, _ string) (ExitIP, error) {
		if exit == "ex-1" {
			return ExitIP{V4: other4, V6: right6["ex-1"]}, nil
		}
		return ExitIP{V4: right4[exit], V6: right6[exit]}, nil
	})
	f.later()
	f.want(shut, "fail")
	var leaks, passes atomic.Int64
	stop := make(chan bool)
	var wg sync.WaitGroup
	run := func(rest time.Duration, work func(i int)) {
		wg.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(rest):
					work(i)
				}
			}
		})
	}
	run(50*time.Microsecond, func(int) { // the witness
		f.m.mu.Lock()
		defer f.m.mu.Unlock()
		if p := f.m.rules.Policy.Profiles[1]; !slices.Contains(f.m.closed, p.Slot) {
			passes.Add(1)
			if p.ExitID == "ex-1" {
				leaks.Add(1)
			}
		}
	})
	run(time.Millisecond, func(int) { f.checkAll(bg) })
	run(time.Millisecond, func(int) { _, _ = f.CheckAddress(bg, "away") })
	run(time.Millisecond, func(int) { _, _ = f.CheckAddress(bg, "away") })
	run(time.Millisecond, func(int) { _, _ = f.Status(bg) })
	run(2*time.Millisecond, func(int) { f.c.advance(37 * time.Second) })
	run(20*time.Millisecond, func(int) { _ = f.Repair(bg) })
	run(3*time.Millisecond, func(i int) {
		p, id := f.view().Policy.Clone(), fmt.Sprint("all", i)
		p.Revision++
		p.Profiles[1].ExitID = []string{"ex-2", "ex-1"}[i%2]
		if _, err := f.Apply(bg, ApplyArgs{ChangeID: id, Policy: p, ConfirmWithin: 10 * time.Minute}); err != nil {
			return
		}
		if i%5 == 0 {
			_, _ = f.Rollback(bg, id)
		} else {
			_, _ = f.Confirm(bg, id)
		}
	})
	for end := time.Now().Add(time.Minute); passes.Load() < 200 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(time.Second)
	close(stop)
	wg.Wait()
	if leaks.Load() > 0 || passes.Load() == 0 {
		t.Errorf("open in %d looks, %d of them through the wrong exit", passes.Load(), leaks.Load())
	}
}
