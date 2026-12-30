package enginetest

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/platform"
)

// nowhere looks for text in everything the agent wrote.
func (w *world) nowhere(secrets ...string) {
	w.t.Helper()
	n := 0
	_ = filepath.WalkDir(w.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			w.t.Error(err)
		}
		n += len(b)
		for _, s := range secrets {
			if bytes.Contains(b, []byte(s)) {
				w.t.Errorf("%q is in %s", s, filepath.Base(p))
			}
		}
		return nil
	})
	if n == 0 {
		w.t.Error("no files to look at")
	}
}

func TestRestartOfTheAgent(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		in(t, func(w *world) {
			a, x := w.ready(set{"failureMode": mode})
			a.connect("p1")
			w.restart()
			a = w.app(ann)
			if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != x {
				t.Error("another exit")
			}
			if slices.Contains(w.os.flows()[1:], "open") {
				t.Errorf("%s: a gap: %q", mode, w.os.flows())
			}
		})
	}
}

func TestRestartOfTheComputer(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		w.reboot()
		a = w.app(ann)
		a.until("OFF")
		if w.os.has("dns") || w.os.now() != "open" {
			t.Error("something is left of a manual connection")
		}
	})
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		w.reboot()
		a = w.app(ann)
		a.until("EXIT_ACTIVE")
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
	})
}

func TestPauseEndsWithTheAgent(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		a.op(a.ask("connection.pause", set{"minutes": 30}))
		w.restart()
		w.app(ann).until("EXIT_ACTIVE")
	})
}

// Another program changed the names, and the guard is gone too. The names stay as
// they are, and nothing gets out.
func TestForeignChangeWithoutAGuard(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": mode})
			a.connect("p1")
			w.stop()
			w.os.set(func(o *fakeOS) {
				o.c.Foreign["dns"], o.c.DNS, o.c.Guard = true, []string{"192.0.2.53"}, nil
			})
			w.start()
			a = w.app(ann)
			time.Sleep(10 * time.Minute)
			if s := say(a.snap()); s != "BLOCKED RESTORE_CONFLICT" || w.os.now() != "closed" || !slices.Equal(w.os.c.DNS, []string{"192.0.2.53"}) {
				t.Errorf("%s: it says %s, applications reach %q, names go to %v", mode, s, w.os.now(), w.os.c.DNS)
			}
			a.wantOp(a.op(a.ask("recovery.restore", set{"resourceIds": []string{}, "overrideConflicts": false})), "ok", "")
			if a.until("OFF"); w.os.now() != "open" {
				t.Errorf("%s: after the recovery applications reach %q", mode, w.os.now())
			}
		})
	}
}

// Another program changed what we had set. That is never overwritten.
func TestForeignChange(t *testing.T) {
	for _, override := range []bool{false, true} {
		foreignChange(t, override)
	}
}

func foreignChange(t *testing.T, override bool) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		w.stop()
		w.os.set(func(o *fakeOS) { o.c.Foreign["dns"], o.c.DNS = true, []string{"192.0.2.53"} })
		w.start()
		a = w.app(ann)
		a.watch(true)
		a.until("BLOCKED RESTORE_CONFLICT")
		r := a.ask("recovery.inspect", set{})
		if r["needed"] != true || !slices.Contains(r["conflicts"].([]any), any("dns")) {
			t.Errorf("report %v", r)
		}
		a.refused("connection.connect", set{"profileId": "p1"}, "RESTORE_CONFLICT")
		time.Sleep(10 * time.Minute)
		w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		time.Sleep(10 * time.Minute)
		if !slices.Equal(w.os.c.DNS, []string{"192.0.2.53"}) || !w.os.has("guard") {
			t.Error("the change was overwritten, or the guard is gone")
		}
		// Only what is ours goes, unless the person says otherwise.
		a.wantOp(a.op(a.ask("recovery.restore", set{"resourceIds": []string{}, "overrideConflicts": override})), "ok", "")
		a.until("OFF")
		if got := slices.Equal(w.os.c.DNS, []string{"192.0.2.53"}); got == override {
			t.Errorf("the change of the other program is there: %v", got)
		}
		if w.os.now() != "open" || w.os.has("boot") {
			t.Error("the network is not back")
		}
		w.restart()
		a = w.app(ann)
		a.until("OFF")
	})
}

func TestDamagedJournal(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		w.stop()
		if err := os.WriteFile(w.file(engine.JournalFile), []byte("this is not a journal\nat all\nreally\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.start()
		a = w.app(ann)
		a.until("ERROR RECOVERY_RECORD_DAMAGED")
		if !w.os.has("guard") {
			t.Error("the guard was taken away without asking")
		}
		r := a.ask("recovery.inspect", set{})
		if r["needed"] != true || r["guardActive"] != true || len(r["ownedResources"].([]any)) != 5 {
			t.Errorf("report %v", r)
		}
		a.refused("connection.connect", set{"profileId": "p1"}, "INTERNAL", "RECOVERY_RECORD_DAMAGED")
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "error", "RECOVERY_RECORD_DAMAGED")
		if s := say(a.snap()); s != "ERROR RECOVERY_RECORD_DAMAGED" {
			t.Errorf("after an attempt to disconnect: %s", s)
		}
		a.wantOp(a.op(a.ask("recovery.restore", set{"resourceIds": []string{}, "overrideConflicts": false})), "ok", "")
		a.until("OFF")
		if w.os.now() != "open" || w.os.has("boot") {
			t.Error("the network is not back")
		}
		if old, _ := filepath.Glob(w.file(engine.JournalFile + ".damaged-*")); len(old) != 1 {
			t.Error("the damaged file was not kept")
		}
		a.wantOp(a.connect("p1"), "ok", "")
		w.restart()
		w.app(ann).until("EXIT_ACTIVE")
	})
}

func TestMissingJournalWithAGuard(t *testing.T) {
	disconnect := func(a *app) contracts.Operation { return a.op(a.ask("connection.disconnect", set{})) }
	restore := func(ids ...string) func(a *app) contracts.Operation {
		return func(a *app) contracts.Operation {
			return a.op(a.ask("recovery.restore", set{"resourceIds": append([]string{}, ids...), "overrideConflicts": false}))
		}
	}
	for name, c := range map[string]struct {
		out func(a *app) contracts.Operation
		ok  bool
	}{
		"disconnect":         {disconnect, true},
		"restore":            {restore(), true},
		"restore all of it":  {restore("boot", "dns", "guard", "route", "tunnel"), true},
		"restore only names": {restore("dns"), false},
	} {
		for _, mode := range []string{"manual", "strict"} {
			t.Run(name+", "+mode, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": mode})
					a.connect("p1")
					w.stop()
					if err := os.Remove(w.file(engine.JournalFile)); err != nil {
						t.Fatal(err)
					}
					w.start()
					a = w.app(ann)
					a.until("ERROR RECOVERY_RECORD_MISSING")
					if !w.os.has("guard") {
						t.Error("the guard was taken away without asking")
					}
					if !c.ok {
						a.wantOp(c.out(a), "error", "RECOVERY_RECORD_MISSING")
						if a.until("ERROR RECOVERY_RECORD_MISSING"); !w.os.has("guard") {
							t.Error("the guard was taken away, and nobody asked for that")
						}
						return
					}
					a.wantOp(c.out(a), "ok", "")
					if a.until("OFF"); w.os.now() != "open" || w.os.has("tunnel") || w.os.has("boot") {
						t.Errorf("it says OFF, applications reach %q, and this is left: %+v", w.os.now(), w.os.c)
					}
				})
			})
		}
	}
}

// Somebody changed something in the guard. It is ours all the same, and whoever
// disconnects gets the network back. What is not ours stays, and is said.
func TestDisconnectWithAGuardSomebodyChanged(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		for name, change := range map[string]func(o *fakeOS){
			"ours, changed": func(o *fakeOS) { o.c.Edited["guard"], o.c.Edited["boot"] = true, o.c.Boot },
			"not ours":      func(o *fakeOS) { o.c.Foreign["guard"] = true },
		} {
			t.Run(name+", "+mode, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": mode})
					a.connect("p1")
					w.os.set(change)
					op := a.op(a.ask("connection.disconnect", set{}))
					if name == "not ours" {
						a.wantOp(op, "error", "RESTORE_CONFLICT")
						if a.until("ERROR RESTORE_CONFLICT"); !w.os.has("guard") {
							t.Error("rules of another program were taken away")
						}
						return
					}
					a.wantOp(op, "ok", "")
					if a.until("OFF"); w.os.now() != "open" || w.os.has("guard") || w.os.has("boot") {
						t.Errorf("applications reach %q, and this is left: %+v", w.os.now(), w.os.c)
					}
					a.wantOp(a.connect("p1"), "ok", "")
				})
			})
		}
	}
}

// The system does not say what is there. Nobody is told that all is off while
// something of ours may still stop traffic, and it is taken away all the same.
func TestDisconnectWhenNobodyCanLook(t *testing.T) {
	for name, before := range map[string]func(w *world){
		"no record": func(w *world) {
			w.stop()
			if err := os.Remove(w.file(engine.JournalFile)); err != nil {
				t.Fatal(err)
			}
			w.start()
		},
		"the guard was changed": func(w *world) { w.os.set(func(o *fakeOS) { o.c.Edited["guard"] = true }) },
	} {
		for _, mode := range []string{"manual", "strict"} {
			t.Run(name+", "+mode, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": mode})
					a.connect("p1")
					before(w)
					a = w.app(ann)
					time.Sleep(time.Second)
					w.refuse(errors.New("no buffer space"), "Inspect")
					if op := a.op(a.ask("connection.disconnect", set{})); op.Result != "error" || name == "the guard was changed" && val(op.ReasonCode) != "RESTORE_CONFLICT" {
						t.Errorf("disconnecting ended with %s %s", op.Result, val(op.ReasonCode))
					}
					if s := a.snap(); s.State != "ERROR" || w.os.has("guard") || w.os.now() != "open" {
						t.Errorf("it says %s, applications reach %q, and this is left: %+v", say(s), w.os.now(), w.os.c)
					}
					w.refuse(nil)
					a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
					a.until("OFF")
				})
			})
		}
	}
}

// The same, and what stands in the place of the guard is not ours.
func TestMissingJournalAndAGuardOfOthers(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		w.stop()
		if err := os.Remove(w.file(engine.JournalFile)); err != nil {
			t.Fatal(err)
		}
		w.os.set(func(o *fakeOS) { o.c.Foreign["guard"] = true })
		w.start()
		a = w.app(ann)
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "error", "RESTORE_CONFLICT")
		if a.until("ERROR RESTORE_CONFLICT"); !w.os.has("guard") || w.os.has("tunnel") {
			t.Errorf("this is left: %+v", w.os.c)
		}
	})
}

// A damaged database is never replaced. The network can still be put back.
func TestDamagedDatabase(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		w.stop()
		junk := bytes.Repeat([]byte("damaged "), 4096)
		if err := os.WriteFile(w.file(engine.DatabaseFile), junk, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(w.file(engine.DatabaseFile + "-wal"))
		w.start()
		a = w.app(ann)
		s := a.snap()
		for !strings.HasSuffix(say(s), "DATABASE_DAMAGED") {
			time.Sleep(time.Second)
			s = a.snap()
		}
		if !w.os.has("guard") {
			t.Error("the guard was taken away")
		}
		a.refused("favorites.set", set{"exitId": "exit-1", "favorite": true}, "NOT_FOUND")
		a.refused("preferences.patch", set{"theme": "dark"}, "INTERNAL", "DATABASE_DAMAGED")
		if st := a.ask("service.status", set{})["service"].(map[string]any); st["storage"] != "read-only" {
			t.Errorf("status %v", st)
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		a.until("OFF")
		if w.os.now() != "open" {
			t.Errorf("applications reach %q", w.os.now())
		}
		if b, _ := os.ReadFile(w.file(engine.DatabaseFile)); !bytes.Equal(b, junk) {
			t.Error("the damaged file was changed")
		}
		if _, err := os.Stat(w.file(engine.BackupFile)); err != nil {
			t.Error("there is no copy to go back to")
		}
	})
}

// A person had a connection and did not end it. That its settings cannot be read
// when the service starts again is no reason to open everything, in no profile.
func TestSettingsThatCannotBeRead(t *testing.T) {
	junk := func(w *world) error {
		_ = os.Remove(w.file(engine.DatabaseFile + "-wal"))
		return os.WriteFile(w.file(engine.DatabaseFile), bytes.Repeat([]byte("damaged "), 4096), 0o600)
	}
	away := func(w *world) error {
		_ = os.Remove(w.file(engine.DatabaseFile + "-wal"))
		return os.Remove(w.file(engine.DatabaseFile))
	}
	for name, c := range map[string]struct {
		spoil  func(w *world) error
		reason string
	}{"damaged": {junk, "DATABASE_DAMAGED"}, "not there": {away, "EXIT_REMOVED"}} {
		for _, mode := range []string{"manual", "strict"} {
			t.Run(name+", "+mode, func(t *testing.T) {
				in(t, func(w *world) {
					a, _ := w.ready(set{"failureMode": mode})
					a.connect("p1")
					w.stop()
					if err := c.spoil(w); err != nil {
						t.Fatal(err)
					}
					w.start()
					a = w.app(ann)
					for range 2 {
						time.Sleep(10 * time.Minute)
						if s := say(a.snap()); s != "BLOCKED "+c.reason || w.os.now() != "closed" {
							t.Errorf("it says %s, and applications reach %q", s, w.os.now())
						}
					}
					if f := w.os.flows(); slices.Contains(f[1:], "open") {
						t.Errorf("applications reached %q", f)
					}
					w.reboot()
					a = w.app(ann)
					state, reach := "OFF ", "open" // a manual connection ends with the computer
					if mode == "strict" {
						state, reach = "BLOCKED ", "closed"
					}
					if a.until(state + c.reason); w.os.now() != reach {
						t.Errorf("after a restart of the computer applications reach %q", w.os.now())
					}
					a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
					if a.until("OFF"); w.os.now() != "open" {
						t.Errorf("after disconnecting applications reach %q", w.os.now())
					}
				})
			})
		}
	}
	// Filters without a VPN never closed anything.
	t.Run("filters only", func(t *testing.T) {
		in(t, func(w *world) {
			w.filtering()
			w.stop()
			if err := junk(w); err != nil {
				t.Fatal(err)
			}
			w.start()
			if w.app(ann).until("OFF DATABASE_DAMAGED"); w.os.now() != "open" || len(w.os.c.DNS) > 0 {
				t.Errorf("applications reach %q, names go to %v", w.os.now(), w.os.c.DNS)
			}
		})
	})
}

// A fault that ends the agent in every attempt does not repeat for ever.
func TestAgentDiesInEveryAttempt(t *testing.T) {
	for _, mode := range []string{"strict", "manual"} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": mode})
			a.connect("p1")
			from := len(w.os.flows())
			w.os.hook(func(ctx context.Context, step string) error {
				if step == "Activate" {
					<-ctx.Done() // the process ends in the middle
				}
				return nil
			})
			starts := 0
			for ; starts < 10; starts++ {
				n := w.os.count("Activate")
				w.crash()
				time.Sleep(5 * time.Second)
				if w.os.count("Activate") == n {
					break
				}
			}
			if starts != 3 {
				t.Errorf("%s: %d starts tried it", mode, starts)
			}
			// It stays closed, and the next fault does not come by itself.
			a = w.app(ann)
			n := w.os.count("Activate")
			for range 3 {
				if s := say(a.snap()); s != "BLOCKED INTERRUPTED" || w.os.now() != "closed" {
					t.Errorf("%s: it says %s, and applications reach %q", mode, s, w.os.now())
				}
				time.Sleep(20 * time.Minute)
			}
			if now := w.os.count("Activate"); now != n {
				t.Errorf("%s: tried %d more times", mode, now-n)
			}
			if f := w.os.flows()[from:]; slices.Contains(f, "open") {
				t.Errorf("%s: applications reached %q", mode, f)
			}
			w.os.hook(nil)
			a.wantOp(a.connect("p1"), "ok", "")
			a.until("EXIT_ACTIVE")
			a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
			if a.until("OFF"); w.os.now() != "open" {
				t.Errorf("%s: after disconnecting applications reach %q", mode, w.os.now())
			}
		})
	}
}

// Another network is a reason to try once more, and the computer starts with a
// manual connection off.
func TestAfterAgentDiedInEveryAttempt(t *testing.T) {
	for _, next := range []string{"another network", "a restart of the computer"} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"failureMode": "manual"})
			a.connect("p1")
			w.os.hook(func(ctx context.Context, step string) error {
				if step == "Activate" {
					<-ctx.Done()
				}
				return nil
			})
			for range 4 {
				w.crash()
				time.Sleep(5 * time.Second)
			}
			w.os.hook(nil)
			a = w.app(ann)
			a.until("BLOCKED INTERRUPTED")
			if next == "another network" {
				w.os.move(platform.NetworkInfo{ID: "net-hotel", Kind: "wifi"})
				a.within(time.Minute, "EXIT_ACTIVE")
				return
			}
			w.reboot()
			a = w.app(ann)
			if a.until("OFF INTERRUPTED"); w.os.now() != "open" {
				t.Errorf("applications reach %q", w.os.now())
			}
		})
	}
}

// Losing the network again and again is not a crash.
func TestFailuresAreNotCountedAsCrashes(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		for i := range 5 {
			w.os.set(func(o *fakeOS) { o.dead[athens] = true })
			w.os.move(platform.NetworkInfo{ID: "net-" + string(rune('a'+i)), Kind: "wifi"})
			a.within(5*time.Minute, "BLOCKED TUNNEL_LOST")
			time.Sleep(3 * time.Minute)
		}
		w.os.set(func(o *fakeOS) { delete(o.dead, athens) })
		w.restart()
		w.app(ann).until("EXIT_ACTIVE")
	})
}

// The agent dies after the tunnel was built and before applications may use
// it. They still may not after the next start, until it was checked again.
func TestHoldSurvivesTheAgent(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Guard" {
				<-ctx.Done()
			}
			return nil
		})
		a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(2 * time.Second)
		opened := ""
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Verify" {
				opened += w.os.now() + " "
			}
			return nil
		})
		w.restart()
		w.app(ann).until("EXIT_ACTIVE")
		if strings.Contains(opened, "tunnel") || slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("open before the checks: %q %q", opened, w.os.flows())
		}
	})
}

func TestStoredExitOfAStrictProfileIsGone(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		a.refused("exits.remove", set{"exitId": x}, "CONFLICT", "EXIT_IN_USE")
		a.refused("profiles.remove", set{"profileId": "p1"}, "CONFLICT", "PROFILE_IN_USE")
	})
}

func (w *world) report(a *app) contracts.RecoveryReport {
	w.t.Helper()
	var r contracts.RecoveryReport
	into(w.t, a.ask("recovery.inspect", set{}), &r)
	return r
}

// A newer version cannot give the database the form it needs. It goes on without
// the settings, as with a damaged file, and says what is the case. The file and a
// copy of it are what they were, so the version before can use either.
func TestDatabaseThatCannotBeUpdated(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.connect("p1")
		w.stop()
		db, err := sql.Open("sqlite", w.file(engine.DatabaseFile))
		if err != nil {
			t.Fatal(err)
		}
		// It says that it has the first form, and what the next step adds is there.
		if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		w.start()
		a = w.app(ann)
		a.until("BLOCKED DATABASE_NOT_UPDATED")
		a.refused("preferences.patch", set{"theme": "dark"}, "INTERNAL", "DATABASE_NOT_UPDATED")
		a.refused("audit.list", set{}, "INTERNAL", "DATABASE_NOT_UPDATED")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		if a.until("OFF"); w.os.now() != "open" {
			t.Errorf("applications reach %q", w.os.now())
		}
		w.stop()
		for _, name := range []string{engine.DatabaseFile, engine.DatabaseFile + ".before-update"} {
			db, err := sql.Open("sqlite", w.file(name))
			if err != nil {
				t.Fatal(err)
			}
			var n, form int
			if err := errors.Join(db.QueryRow(`SELECT count(*) FROM profiles`).Scan(&n), db.QueryRow(`PRAGMA user_version`).Scan(&form), db.Close()); err != nil || n != 1 || form != 1 {
				t.Errorf("%s has %d profiles and the form %d: %v", name, n, form, err)
			}
		}
		w.start()
	})
}
