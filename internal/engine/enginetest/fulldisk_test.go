//go:build !windows

package enginetest

import (
	"context"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
)

// full makes the disk refuse every write that needs more room than the journal
// has now. The real calls fail, nothing is pretended. What it returns makes room
// again. The limit is one of the whole process, so no test that uses it may run
// beside another one.
func (w *world) full() (free func()) {
	w.t.Helper()
	signal.Ignore(syscall.SIGXFSZ)
	st, err := os.Stat(w.file(engine.JournalFile))
	if err != nil {
		w.t.Fatal(err)
	}
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was); err != nil {
		w.t.Fatal(err)
	}
	now := was
	now.Cur = uint64(st.Size())
	set := func(l syscall.Rlimit) {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &l); err != nil {
			w.t.Fatal(err)
		}
	}
	set(now)
	w.t.Cleanup(func() { set(was) })
	return func() { set(was) }
}

// answered waits until the agent has heard what the service says now.
func (w *world) answered() {
	for n := w.questions(); w.questions() == n; {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(time.Second)
}

// wronged is a strict connection that stays closed because of its address.
func (w *world) wronged() (a *app, exit string) {
	w.t.Helper()
	a, exit = w.ready(set{"failureMode": "strict"})
	a.known(exit)
	w.says(ofSomebody, nil)
	a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
	return a, exit
}

// The disk is full when the address turns wrong. A guard that is on record
// already has to close without another line.
func TestWrongAddressOnAFullDisk(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		defer w.busy()()
		time.Sleep(20 * time.Second)
		w.full()
		w.says(ofSomebody, nil)
		w.answered()
		time.Sleep(secondQuestion)
		if open := w.passed(time.Hour); open > 0 {
			t.Errorf("applications passed for %v after a wrong address, and it says %s", open, say(a.snap()))
		}
		a.until("BLOCKED EXIT_MISMATCH")
	})
}

// An answer that could not be written is written with the next one, and not
// forgotten because it is known already.
func TestAnswerThatCouldNotBeWritten(t *testing.T) {
	t.Run("wrong", func(t *testing.T) {
		in(t, func(w *world) {
			a, x := w.ready(set{"failureMode": "strict"})
			a.known(x)
			defer w.busy()()
			time.Sleep(20 * time.Second)
			free := w.full()
			w.says(ofSomebody, nil)
			w.answered()
			free()
			w.answered()
			w.says("", errSilent)
			w.crash()
			a = w.app(ann)
			time.Sleep(30 * time.Second)
			if open := w.passed(10 * time.Minute); open > 0 {
				t.Errorf("applications passed for %v through an exit whose every answer was wrong, and it says %s", open, say(a.snap()))
			}
		})
	})
	t.Run("right", func(t *testing.T) {
		in(t, func(w *world) {
			a, _ := w.wronged()
			defer w.busy()()
			free := w.full()
			w.says(ofExit, nil)
			w.answered()
			free()
			a.within(10*time.Minute, "EXIT_ACTIVE")
			time.Sleep(time.Hour)
			w.says("", errSilent)
			w.crash()
			a = w.app(ann)
			time.Sleep(10 * time.Minute)
			if s := say(a.snap()); s != "DEGRADED VERIFIER_UNREACHABLE" {
				t.Errorf("the last answer was right, and it says %s", s)
			}
		})
	})
}

// The disk is full when a strict profile connects by itself. Not even its guard
// can be recorded, so nothing is changed and it says so. It goes on by itself as
// soon as there is room.
func TestFullDiskWhenItConnectsByItself(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict", "autoConnect": alone(false, true)})
		free := w.full()
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"})
		time.Sleep(10 * time.Minute)
		if s := say(a.snap()); s != "ERROR STORAGE_FULL" {
			t.Errorf("it says %s, and applications reach %q", s, w.os.now())
		}
		free()
		a.within(3*time.Minute, "EXIT_ACTIVE")
	})
}

// A person gets out of it, also with a full disk, and the next start of the
// computer does not close the network again.
func TestWayBackOnAFullDisk(t *testing.T) {
	for how, leave := range map[string]func(w *world, a *app){
		"disconnect": func(_ *world, a *app) { a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "") },
		"recover through the agent": func(_ *world, a *app) {
			a.wantOp(a.op(a.ask("recovery.restore", set{"resourceIds": []string{}, "overrideConflicts": false})), "ok", "")
		},
		"recover without an agent": func(w *world, _ *app) {
			w.stop()
			jn, err := journal.Open(w.file(engine.JournalFile), journal.Options{})
			if err != nil {
				w.t.Fatal(err)
			}
			defer jn.Close()
			if left, err := rescue.Undo(context.Background(), w.os, jn, false, "recover"); err != nil || len(left) > 0 {
				w.t.Errorf("left %v, %v", left, err)
			}
		},
	} {
		t.Run(how, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.wronged()
				free := w.full()
				leave(w, a)
				if w.os.now() != "open" {
					t.Errorf("applications reach %q", w.os.now())
				}
				free()
				w.reboot()
				a = w.app(ann)
				time.Sleep(time.Minute)
				if s := a.snap(); s.State != "OFF" || w.os.now() != "open" {
					t.Errorf("after the next start it says %s, and applications reach %q", say(s), w.os.now())
				}
			})
		})
	}
}

// Not even an empty record can be written. The network is open again, but the
// next start would close it, so nobody may read that all went well.
func TestOffThatCannotBeRecorded(t *testing.T) {
	restore := func(a *app, ids []string) set {
		return a.ask("recovery.restore", set{"resourceIds": ids, "overrideConflicts": false})
	}
	for name, command := range map[string]func(a *app) set{
		"disconnect":  func(a *app) set { return a.ask("connection.disconnect", set{}) },
		"recover":     func(a *app) set { return restore(a, []string{}) },
		"recover all": func(a *app) set { return restore(a, removal) },
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.wronged()
				w.spoilJournal()
				a.wantOp(a.op(command(a)), "error", "STORAGE_FULL")
				if w.os.now() != "open" {
					t.Errorf("applications reach %q", w.os.now())
				}
				if s := say(a.snap()); !strings.HasSuffix(s, " STORAGE_FULL") {
					t.Errorf("it says %s", s)
				}
			})
		})
	}
}

// spoilJournal makes every write to the journal fail, and shortening it as well.
func (w *world) spoilJournal() {
	w.t.Helper()
	path := w.file(engine.JournalFile)
	var want unix.Stat_t
	if err := unix.Stat(path, &want); err != nil {
		w.t.Fatal(err)
	}
	ro, err := os.Open(path)
	if err != nil {
		w.t.Fatal(err)
	}
	defer ro.Close()
	if err := os.Mkdir(path+".new", 0o700); err != nil {
		w.t.Fatal(err)
	}
	for fd := 3; fd < 4096; fd++ {
		var st unix.Stat_t
		if fd == int(ro.Fd()) || unix.Fstat(fd, &st) != nil || st.Ino != want.Ino || st.Dev != want.Dev {
			continue
		}
		if err := unix.Dup2(int(ro.Fd()), fd); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	w.t.Fatal("the agent has no journal open")
}
