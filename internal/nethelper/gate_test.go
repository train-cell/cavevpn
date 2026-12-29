package nethelper

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/netip"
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

// fails makes a step of the machine fail until it is called again with nil.
func (f *full) fails(step string, err error) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	if delete(f.m.failAt, step); err != nil {
		f.m.failAt[step] = err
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

// The path closes as soon as the answer is there. It does not wait for the
// question about another exit.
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
}

// The kernel refuses once to close. Nobody may hear that the path is closed
// before it is, and the next look tries again.
func TestTheGateIsTriedAgain(t *testing.T) {
	said := func(f *full) string {
		t.Helper()
		st, err := f.Status(bg)
		f.must(err)
		i := slices.IndexFunc(st.Health, func(h Health) bool { return h.ProfileID == "away" })
		return st.Health[i].Gate
	}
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
			if f.m.path("d1") != open || said(f) != "unknown" {
				t.Fatalf("path %s, said is %q", f.m.path("d1"), said(f))
			}
			f.fails("gate", nil)
			if f.healthy {
				f.checkAll(bg)
			} else {
				f.must(f.Repair(bg)) // what the background does then
			}
			f.want(shut, "fail")
			if said(f) != "closed" {
				t.Errorf("closed, and said is %q", said(f))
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
		if said(f) != "closed" {
			t.Errorf("closed, and said is %q for good", said(f))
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
		if f.m.path("d1") == open && said(f) == "closed" {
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
	for end := time.Now().Add(20 * time.Second); passes.Load() < 200 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(time.Second)
	close(stop)
	wg.Wait()
	if leaks.Load() > 0 || passes.Load() == 0 {
		t.Errorf("open in %d looks, %d of them through the wrong exit", passes.Load(), leaks.Load())
	}
}
