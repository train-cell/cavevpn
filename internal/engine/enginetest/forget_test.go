package enginetest

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/engine"
)

// What a person deletes is gone: from the settings, from older versions of
// them, from remembered answers and from every copy of the database.
func TestDeletedNamesAreGone(t *testing.T) {
	const (
		profileName, exitName = "Quokka holiday", "Wombat server"
		device, other         = "192.168.77.41", "192.168.77.42"
	)
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		x := a.addExit(exitName, "203.0.113.1:51820")
		y := a.addExit("Berlin", "203.0.113.2:51820")
		a.addProfile("keep", set{"preferredExitId": y})
		a.addProfile("p1", set{"displayName": profileName, "allowedExitIds": []string{x, y}})
		ruleOf := func(address string) string {
			pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule(address, "any-lan", nil)})
			a.wantOp(a.op(a.apply(pv)), "ok", "")
			return a.ownRule()["ruleId"].(string)
		}
		change := func(id string, c set) {
			pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile(id, c)})
			a.wantOp(a.op(a.apply(pv)), "ok", "")
		}
		// Every one of them gets into several versions of the policy.
		first := ruleOf(device)
		change("p1", set{"displayName": profileName, "allowedExitIds": []string{x, y}, "preset": "movie", "revision": 1})
		change("keep", set{"preferredExitId": y, "preset": "movie", "revision": 1})
		change("p1", set{"displayName": profileName, "allowedExitIds": []string{x, y}, "revision": 2})
		w.restart()
		a = w.app(ann)

		remove := func(id string) {
			pv := a.ask("policy.preview", set{"kind": "firewall-rule", "removeRuleId": id})
			a.wantOp(a.op(a.apply(pv)), "ok", "")
		}
		gone := func(what ...string) {
			t.Helper()
			time.Sleep(time.Second)
			synctest.Wait()
			w.nowhere(what...)
		}
		remove(first)
		gone(device)
		a.ask("profiles.remove", set{"profileId": "p1"})
		gone(profileName)
		a.ask("exits.remove", set{"exitId": x})
		gone(exitName)
		remove(ruleOf(other))
		gone(other)
		if len(a.ask("profiles.list", set{})["items"].([]any)) != 1 || len(a.exits()) != 1 {
			t.Error("something else was deleted too")
		}
		w.stop()
		w.nowhere(device, other, profileName, exitName)
		w.start()
	})
}

// What ends by itself is deleted as well.
func TestEndedNamesAreGone(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		pv := a.ask("policy.preview", set{"kind": "firewall-rule", "rule": rule("192.168.77.43", "any-lan", 5)})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		a.ask("exceptions.add", set{"domain": "wombat.example.net", "includeSubdomains": false, "categories": []string{"ads"}, "minutes": 5})
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		w.nowhere("192.168.77.43", "wombat.example.net")
		a.refused("policy.rollback", set{"changeId": pv["changeId"]}, "NOT_FOUND")
	})
}

// The way back from a change needs the exit it came from.
func TestWaitingChangeKeepsWhatItNeeds(t *testing.T) {
	in(t, func(w *world) {
		w.start()
		a := w.app(ann)
		x, y := a.addExit("one", "203.0.113.1:51820"), a.addExit("two", "203.0.113.2:51820")
		a.addProfile("p1", set{"preferredExitId": x})
		a.connect("p1")
		pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", set{"preferredExitId": y, "revision": 1})})
		a.wantOp(a.op(a.apply(pv)), "ok", "")
		a.refused("exits.remove", set{"exitId": x}, "CONFLICT", "WAITS_FOR_CONFIRMATION")
		time.Sleep(65 * time.Second) // nobody confirms
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != x {
			t.Errorf("not back on the old exit: %+v", s)
		}
		a.ask("exits.remove", set{"exitId": y})
	})
}

// The computer starts again with a clock that lost 45 minutes, as one with an
// empty battery does. An exception must not get that time as a present.
func TestExceptionAfterARestartWithAnOlderClock(t *testing.T) {
	for _, end := range []string{"switched off", "lost power"} {
		in(t, func(w *world) {
			a := w.filtering()
			a.ask("exceptions.add", set{"domain": "doubleclick.net", "includeSubdomains": false, "categories": []string{"ads"}, "minutes": 60})
			time.Sleep(50 * time.Minute)
			if end == "lost power" {
				w.crash()
			}
			w.stop()
			db, err := sql.Open("sqlite", filepath.Join(w.dir, engine.DatabaseFile))
			if err != nil {
				t.Fatal(err)
			}
			// A clock that is behind and dates that are ahead are the same thing.
			var made, ends time.Time
			var id, from, to string
			if err = db.QueryRow(`SELECT id, created_at, expires_at FROM leases`).Scan(&id, &from, &to); err == nil {
				made, err = time.Parse(time.RFC3339Nano, from)
			}
			if err == nil {
				ends, err = time.Parse(time.RFC3339Nano, to)
			}
			if err == nil {
				_, err = db.Exec(`UPDATE leases SET created_at=?, expires_at=? WHERE id=?`, made.Add(45*time.Minute).Format(time.RFC3339Nano), ends.Add(45*time.Minute).Format(time.RFC3339Nano), id)
			}
			if err = errors.Join(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			w.os.set((*fakeOS).startAgain)
			w.boot = "boot-2"
			w.start()
			a = w.app(ann)
			has := func() int { return len(a.ask("exceptions.list", set{})["items"].([]any)) }
			time.Sleep(8 * time.Minute)
			if has() != 1 {
				t.Errorf("%s: it ended too early", end)
			}
			time.Sleep(4 * time.Minute)
			if has() != 0 {
				t.Errorf("%s: it lasts longer than 60 minutes", end)
			}
		})
	}
}
