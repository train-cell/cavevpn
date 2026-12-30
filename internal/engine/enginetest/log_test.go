package enginetest

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/telemetry"
)

// lines is the log, the oldest line first, as "kind role result reason".
func (a *app) lines() (out []string) {
	a.w.t.Helper()
	req := set{"limit": 3} // small pages, so that the way from one to the next is tried too
	for {
		page := a.ask("audit.list", req)
		for _, i := range page["items"].([]any) {
			m := i.(map[string]any)
			l := m["kind"].(string) + " " + m["role"].(string) + " " + m["result"].(string)
			if r, ok := m["reasonCode"].(string); ok {
				l += " " + r
			}
			out = append(out, l)
		}
		if page["nextCursor"] == nil {
			slices.Reverse(out)
			return out
		}
		req["cursor"] = page["nextCursor"]
	}
}

// logged waits for the end of what is being written and compares the last lines.
func (a *app) logged(want ...string) {
	a.w.t.Helper()
	synctest.Wait()
	if got := tail(a.lines(), len(want)); !slices.Equal(got, want) {
		a.w.t.Errorf("the log says\n  %s\ninstead of\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestLogSaysHowItEnded(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.logged("exit-saved user ok", "profile-saved user ok")
		a.wantOp(a.connect("p1"), "ok", "")
		a.logged("connect user ok")
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		a.logged("connect user ok", "disconnect user ok")

		w.os.set(func(o *fakeOS) { o.dead = map[string]bool{"203.0.113.1:51820": true} })
		started := a.ask("connection.connect", set{"profileId": "p1"})
		a.logged("connect user pending")
		o := a.op(started)
		if o.Result != "error" || o.ReasonCode == nil {
			t.Fatalf("%+v", o)
		}
		a.logged("disconnect user ok", "connect user error "+*o.ReasonCode)

		started = a.ask("connection.connect", set{"profileId": "p1"})
		a.ask("connection.cancel", set{"operationId": started["operationId"]})
		a.wantOp(a.op(started), "cancelled", "")
		a.logged("connect user cancelled", "cancel user ok")

		w.app("0").ask("preferences.patch", set{"theme": "dark"})
		a.logged("settings-changed administrator ok")
		a.ask("preferences.patch", set{"homeLocationId": "city-gr-athens"}) // this one is nobody else's business
		a.logged("settings-changed administrator ok")
		a.refused("audit.list", set{"cursor": "somewhere"}, "INVALID_REQUEST", "cursor")
	})
}

// A change can work at first and be taken back a minute later. Then "ok" is not
// true any more.
func TestLogOfAChangeThatIsTakenBack(t *testing.T) {
	change := func(a *app, to string) map[string]any {
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"preferredExitId": to, "revision": 1})})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		return pv
	}
	for name, c := range map[string]struct {
		then func(w *world, a *app, pv map[string]any) *app
		want []string
	}{
		"nobody answers": {func(w *world, a *app, _ map[string]any) *app {
			time.Sleep(65 * time.Second)
			a.until("EXIT_ACTIVE")
			time.Sleep(time.Second)
			return a
		}, []string{"policy-applied user taken-back", "policy-rolled-back service ok"}},
		"a person says no": {func(w *world, a *app, pv map[string]any) *app {
			a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": pv["changeId"]})), "ok", "")
			return a
		}, []string{"policy-applied user taken-back", "policy-rolled-back user ok"}},
		"a person says yes": {func(w *world, a *app, pv map[string]any) *app {
			a.ask("policy.confirm", set{"changeId": pv["changeId"]})
			return a
		}, []string{"policy-applied user ok", "policy-confirmed user ok"}},
		"the service is killed": {func(w *world, _ *app, _ map[string]any) *app {
			w.crash()
			a := w.app(ann)
			a.until("EXIT_ACTIVE")
			return a
		}, []string{"policy-applied user taken-back", "policy-rolled-back service ok"}},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.start()
				a := w.app(ann)
				x, y := a.addExit("one", "203.0.113.1:51820"), a.addExit("two", berlin)
				a.addProfile("p1", set{"preferredExitId": x})
				a.connect("p1")
				a = c.then(w, a, change(a, y))
				a.logged(c.want...)
			})
		})
	}
	t.Run("it does not work", func(t *testing.T) {
		in(t, func(w *world) {
			w.start()
			a := w.app(ann)
			x, y := a.addExit("one", "203.0.113.1:51820"), a.addExit("two", berlin)
			a.addProfile("p1", set{"preferredExitId": x})
			a.connect("p1")
			w.os.set(func(o *fakeOS) { o.dead = map[string]bool{berlin: true} })
			pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"preferredExitId": y, "revision": 1})})
			o := a.op(a.apply(pv))
			if o.Result != "error" || o.ReasonCode == nil {
				t.Fatalf("%+v", o)
			}
			a.logged("connect user ok", "policy-applied user error "+*o.ReasonCode)
		})
	})
}

// The agent dies while it connects. Nobody can say later that this went well, or
// that it still goes on.
func TestLogAfterTheAgentWasKilled(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		stop := make(chan struct{})
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Activate" {
				select {
				case <-stop:
				case <-ctx.Done():
				}
			}
			return nil
		})
		started := a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(time.Second)
		a.logged("connect user pending")
		w.os.hook(nil)
		w.crash()
		close(stop)
		a = w.app(ann)
		time.Sleep(time.Second)
		a.logged("connect user error INTERRUPTED")
		a.wantOp(a.op(started), "error", "INTERRUPTED")
		w.restart()
		a = w.app(ann)
		a.logged("connect user error INTERRUPTED")
		if n := w.rows(`SELECT count(*) FROM operations WHERE finished=0`); n != 0 {
			t.Errorf("%d operations still run on the disk", n)
		}
	})
}

// rows counts something in the database while the agent does not run.
func (w *world) rows(q string) (n int) {
	w.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.dir, engine.DatabaseFile))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(q).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// keepsNumbers adds the module that clears the log for a person.
func (w *world) keepsNumbers() {
	w.modules = []agentapi.Module{telemetry.New(telemetry.Options{ClearAudit: func(ctx context.Context) error { return w.eng.ClearAudit(ctx) }})}
}

// The times at which a person was connected leave this computer after seven days,
// when they clear the log and when they switch it off. Every operation has an ID
// that is nowhere else, so it is looked for in every file.
func TestTimesOfConnectionsDoNotStay(t *testing.T) {
	const week = 7 * 24 * time.Hour
	for name, c := range map[string]struct {
		off  bool // no log from the beginning
		then func(w *world, a *app)
	}{
		"a week later":      {then: func(*world, *app) { time.Sleep(week) }},
		"cleared":           {then: func(_ *world, a *app) { a.ask("history.clear", set{"scope": "audit"}) }},
		"switched off":      {then: func(_ *world, a *app) { a.ask("preferences.patch", set{"auditLog": false}) }},
		"never switched on": {off: true, then: func(*world, *app) { time.Sleep(49 * time.Hour) }},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.keepsNumbers()
				a, _ := w.ready(nil)
				if c.off {
					a.ask("preferences.patch", set{"auditLog": false})
				}
				var ops []string
				for range 3 {
					for _, o := range []contracts.Operation{a.connect("p1"), a.op(a.ask("connection.disconnect", set{}))} {
						a.wantOp(o, "ok", "")
						ops = append(ops, o.OperationID)
					}
				}
				time.Sleep(25 * time.Hour) // the daily copy is a new one
				synctest.Wait()
				if there := w.anywhere(ops...); !c.off && len(there) == 0 {
					t.Fatal("the search finds nothing, not even now")
				}
				if b, err := os.ReadFile(w.file(engine.BackupFile)); err != nil || slices.ContainsFunc(ops, func(op string) bool { return strings.Contains(string(b), op) }) {
					t.Errorf("the daily copy has them: %v", err)
				}
				c.then(w, a)
				time.Sleep(time.Second)
				synctest.Wait()
				w.nowhere(ops...)
				if c.off {
					if l := a.lines(); len(l) > 0 {
						t.Errorf("the log is off and says %q", l)
					}
				}
				// Nothing else was lost, and it goes on.
				a.wantOp(a.connect("p1"), "ok", "")
				w.stop()
				w.keepsNumbers()
				if n := w.rows(`SELECT count(*) FROM operations WHERE finished=1`); (n > 0) == (c.off || name == "switched off") {
					t.Errorf("%d finished operations are kept", n)
				}
				w.start()
			})
		})
	}
}

// anywhere names the files in which one of these is.
func (w *world) anywhere(what ...string) (files []string) {
	w.t.Helper()
	err := filepath.WalkDir(w.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if slices.ContainsFunc(what, func(s string) bool { return strings.Contains(string(b), s) }) {
			files = append(files, filepath.Base(p))
		}
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return files
}

// A connection that is up when the log is cleared is still taken care of by the
// next start.
func TestClearingTheLogDuringAConnection(t *testing.T) {
	in(t, func(w *world) {
		w.keepsNumbers()
		a, x := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		a.ask("history.clear", set{"scope": "audit"})
		w.keepsNumbers()
		w.crash()
		a = w.app(ann)
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != x {
			t.Errorf("another exit: %+v", s)
		}
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		if w.os.has("guard") || w.os.now() != "open" {
			t.Errorf("something is left: %+v", w.os.c)
		}
	})
}
