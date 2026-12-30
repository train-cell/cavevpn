package gatewaystore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var bg = context.Background()

func open(t *testing.T, dir string, c *clock) *Store {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the gateway runs only on Linux, and its database needs Unix permissions")
	}
	s, err := Open(bg, dir, c.now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func fresh(t *testing.T) (*Store, *clock) {
	t.Helper()
	c := &clock{time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
	s := open(t, t.TempDir(), c)
	do(t, s, func(tx *Tx) error {
		return errors.Join(tx.PutGroup("home", "Home"), tx.SavePolicy(netstate.DefaultPolicy(netstate.RoleGateway, nil)), tx.PutProfileName("home", "Home"))
	})
	return s, c
}

func do(t *testing.T, s *Store, f func(*Tx) error) {
	t.Helper()
	if err := s.Do(bg, f); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, got, target error) {
	t.Helper()
	if !errors.Is(got, target) {
		t.Fatalf("got %v, want %v", got, target)
	}
}

func member(t *testing.T, s *Store, name, key string) Device {
	t.Helper()
	var d Device
	do(t, s, func(tx *Tx) error {
		var err error
		if d, err = tx.Invite(name, "home", 200, 5*time.Minute, 0); err != nil {
			return err
		}
		return errors.Join(tx.BindKey(d.ID, key), tx.Activate(d.ID))
	})
	return d
}

func TestStateSurvivesReopening(t *testing.T) {
	c := &clock{time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	s := open(t, dir, c)
	var first Installation
	do(t, s, func(tx *Tx) (err error) {
		first, err = tx.Installation()
		return errors.Join(err, tx.SaveAdmin("hash"))
	})
	if !strings.HasPrefix(first.GatewayID, "gw-") || !first.CreatedAt.Equal(c.t) {
		t.Fatalf("%+v", first)
	}
	s.Close()
	s = open(t, dir, c)
	do(t, s, func(tx *Tx) error {
		i, err := tx.Installation()
		if i != first {
			t.Errorf("identity changed: %+v", i)
		}
		a, aerr := tx.Admin()
		if a.PasswordHash != "hash" {
			t.Error("the account is gone")
		}
		return errors.Join(err, aerr)
	})
	if st, err := os.Stat(filepath.Join(dir, "gateway.db")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
}

func TestFailedTransactionLeavesNothing(t *testing.T) {
	s, _ := fresh(t)
	boom := errors.New("boom")
	want(t, s.Do(bg, func(tx *Tx) error {
		if err := tx.PutGroup("tv", "TV"); err != nil {
			return err
		}
		return boom
	}), boom)
	do(t, s, func(tx *Tx) error {
		g, err := tx.Groups()
		if len(g) != 1 {
			t.Errorf("groups %v", g)
		}
		return err
	})
}

func TestKeysAndAddressesBelongToOneDevice(t *testing.T) {
	s, c := fresh(t)
	a := member(t, s, "Phone", "key-a")
	want(t, s.Do(bg, func(tx *Tx) error {
		d, err := tx.Invite("Laptop", "home", 200, time.Minute, 0)
		if err != nil {
			return err
		}
		if d.AddressIndex == a.AddressIndex {
			t.Error("address used twice")
		}
		return tx.BindKey(d.ID, "key-a")
	}), ErrConflict)
	do(t, s, func(tx *Tx) error { return tx.Revoke(a.ID) })
	// The address is free again, the key never is.
	do(t, s, func(tx *Tx) error {
		d, err := tx.Invite("Tablet", "home", 200, time.Minute, 0)
		if d.AddressIndex != a.AddressIndex {
			t.Errorf("index %d", d.AddressIndex)
		}
		if err := tx.BindKey(d.ID, "key-a"); !errors.Is(err, ErrConflict) {
			t.Errorf("a revoked key was accepted: %v", err)
		}
		return err
	})
	// Not even after the line itself is removed.
	do(t, s, func(tx *Tx) error { return tx.Forget(a.ID) })
	c.t = c.t.Add(30 * 24 * time.Hour)
	do(t, s, func(tx *Tx) error {
		if err := tx.Clean(); err != nil {
			return err
		}
		if used, err := tx.KeyUsed("key-a"); err != nil || !used {
			t.Errorf("forgotten key: %v %v", used, err)
		}
		return nil
	})
}

func TestInvitationsEndAfterTheirTime(t *testing.T) {
	s, c := fresh(t)
	var d Device
	do(t, s, func(tx *Tx) (err error) {
		d, err = tx.Invite("Phone", "home", 200, 5*time.Minute, 0)
		return errors.Join(err, tx.BindKey(d.ID, "key-a"))
	})
	c.t = c.t.Add(5 * time.Minute)
	want(t, s.Do(bg, func(tx *Tx) error { return tx.Activate(d.ID) }), ErrConflict)
	do(t, s, func(tx *Tx) error {
		list, err := tx.Expire()
		if len(list) != 1 || list[0].ID != d.ID {
			t.Errorf("%v", list)
		}
		if used, _ := tx.KeyUsed("key-a"); used {
			t.Error("a key that never worked is burnt")
		}
		return err
	})
}

func TestGuestsEndByThemselvesAndForEver(t *testing.T) {
	s, c := fresh(t)
	stays := member(t, s, "Laptop", "key-a")
	var guest Device
	do(t, s, func(tx *Tx) (err error) {
		if guest, err = tx.Invite("Guest", "home", 200, 5*time.Minute, time.Hour); err != nil {
			return err
		}
		return errors.Join(tx.BindKey(guest.ID, "key-b"), tx.Activate(guest.ID))
	})
	end := c.t.Add(time.Hour)
	do(t, s, func(tx *Tx) error {
		at, ok, err := tx.NextExpiry()
		if !ok || at.UnixMilli() != end.UnixMilli() {
			t.Errorf("the next deadline is %v %v, want %v", at, ok, end)
		}
		list, e := tx.Expire()
		if len(list) != 0 {
			t.Errorf("ended early: %v", list)
		}
		return errors.Join(err, e)
	})
	c.t = end
	do(t, s, func(tx *Tx) error {
		list, err := tx.Expire()
		if len(list) != 1 || list[0].ID != guest.ID || list[0].Status != Active {
			t.Errorf("%+v", list)
		}
		d, e := tx.Device(guest.ID)
		if d.Status != Revoked || d.AccessEndsAt == nil {
			t.Errorf("%+v", d)
		}
		if used, _ := tx.KeyUsed("key-b"); !used {
			t.Error("the key of the guest may come back")
		}
		if d, err := tx.Device(stays.ID); err != nil || d.Status != Active {
			t.Errorf("somebody else ended too: %+v %v", d, err)
		}
		if _, ok, _ := tx.NextExpiry(); ok {
			t.Error("a deadline is left")
		}
		return errors.Join(err, e)
	})
}

// A gateway that runs since the first version keeps its devices.
func TestUpgradeFromTheFirstVersion(t *testing.T) {
	c := &clock{time.Now()}
	dir := t.TempDir()
	all := migrations
	t.Cleanup(func() { migrations = all })
	migrations = all[:1]
	s := open(t, dir, c)
	do(t, s, func(tx *Tx) error {
		_, err := tx.exec("INSERT INTO device_groups VALUES ('home', 'Home', 1)")
		_, e := tx.exec("INSERT INTO device_bindings VALUES ('dev-1', 'Laptop', 'home', 'active', 'key-a', 0, 1, NULL, 1, NULL)")
		return errors.Join(err, e)
	})
	s.Close()
	migrations = all
	s = open(t, dir, c)
	do(t, s, func(tx *Tx) error {
		d, err := tx.Device("dev-1")
		if d.Status != Active || d.PublicKey != "key-a" || d.AccessEndsAt != nil {
			t.Errorf("%+v", d)
		}
		if list, _ := tx.Expire(); len(list) != 0 {
			t.Errorf("the upgrade ended %v", list)
		}
		return err
	})
	if _, err := os.Stat(filepath.Join(dir, "gateway.db.v1")); err != nil {
		t.Error("there is no copy of the old file:", err)
	}
}

func TestClockThatJumpsBackRevivesNothing(t *testing.T) {
	s, c := fresh(t)
	do(t, s, func(tx *Tx) error { return tx.PutCode("setup", "code", 10*time.Minute) })
	c.t = c.t.Add(11 * time.Minute)
	do(t, s, func(tx *Tx) error { return nil })
	c.t = c.t.Add(-time.Hour)
	do(t, s, func(tx *Tx) error {
		if ok, err := tx.UseCode("setup", "code"); ok || err != nil {
			t.Errorf("an old code works again: %v %v", ok, err)
		}
		return nil
	})
}

func TestCodeWorksOnceAndGuessingEnds(t *testing.T) {
	s, _ := fresh(t)
	try := func(code string) (ok bool) {
		do(t, s, func(tx *Tx) (err error) { ok, err = tx.UseCode("setup", code); return err })
		return ok
	}
	do(t, s, func(tx *Tx) error { return tx.PutCode("setup", "right", time.Minute) })
	if try("wrong") || !try("right") || try("right") {
		t.Fatal("a code must work exactly once")
	}
	do(t, s, func(tx *Tx) error { return tx.PutCode("setup", "right", time.Minute) })
	for range codeTries {
		try("wrong")
	}
	if try("right") {
		t.Fatal("guessing has no end")
	}
}

func TestSessionsEnd(t *testing.T) {
	s, c := fresh(t)
	do(t, s, func(tx *Tx) error { return tx.SaveAdmin("hash") })
	token := ""
	start := func() {
		token = NewID("tok")
		do(t, s, func(tx *Tx) error { _, err := tx.StartSession(token, "request", "admin", ""); return err })
	}
	use := func(touch bool) error {
		return s.Do(bg, func(tx *Tx) error {
			for _, other := range []string{"", "other", token} {
				if _, err := tx.UseSession(token, other); err == nil {
					t.Errorf("the request token %q is accepted", other)
				}
			}
			got, err := tx.UseSession(token, "request")
			if err == nil && touch {
				err = tx.Touch(token, &got)
			}
			return err
		})
	}
	start()
	c.t = c.t.Add(14 * time.Minute)
	if err := use(false); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(time.Minute)
	want(t, use(false), ErrNotFound) // watching is not activity
	start()
	for range 40 {
		c.t = c.t.Add(12 * time.Minute)
		if use(true) != nil {
			break
		}
	}
	if err := use(true); !errors.Is(err, ErrNotFound) {
		t.Fatal("a session lasts for ever")
	}
	start()
	do(t, s, func(tx *Tx) error { return tx.SaveAdmin("new") })
	want(t, use(true), ErrNotFound)
	start()
	c.t = c.t.Add(SessionIdle)
	do(t, s, (*Tx).Clean)
	do(t, s, func(tx *Tx) error {
		var n int
		err := tx.one("SELECT count(*) FROM admin_sessions", nil, &n)
		if n != 0 {
			t.Errorf("%d dead sessions are kept", n)
		}
		return err
	})
}

func TestSecretsAreNotInTheFile(t *testing.T) {
	c := &clock{time.Now()}
	dir := t.TempDir()
	s := open(t, dir, c)
	do(t, s, func(tx *Tx) error {
		if err := errors.Join(tx.SaveAdmin("argon"), tx.PutCode("setup", "one-time-value", time.Minute)); err != nil {
			return err
		}
		_, err := tx.StartSession("session-value", "request-value", "admin", "")
		return err
	})
	s.Close()
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, secret := range []string{"one-time-value", "session-value", "request-value"} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s is readable in %s", secret, filepath.Base(f))
			}
		}
	}
}

func TestIdempotency(t *testing.T) {
	s, c := fresh(t)
	claim := func(body string) (status int, done bool, err error) {
		err = s.Do(bg, func(tx *Tx) (err error) { status, _, done, err = tx.Claim("k", []byte(body)); return err })
		return
	}
	if _, done, err := claim("a"); done || err != nil {
		t.Fatal(done, err)
	}
	_, _, err := claim("a")
	want(t, err, ErrConflict) // still running
	do(t, s, func(tx *Tx) error { return tx.Answer("k", 201, []byte("{}")) })
	if status, done, err := claim("a"); !done || status != 201 || err != nil {
		t.Fatal(status, done, err)
	}
	_, _, err = claim("b")
	want(t, err, ErrConflict) // same key, other request
	c.t = c.t.Add(25 * time.Hour)
	do(t, s, (*Tx).Clean)
	if _, done, err := claim("b"); done || err != nil {
		t.Fatal("keys are kept for ever")
	}
}

func TestOneChangeRunsAtATime(t *testing.T) {
	s, _ := fresh(t)
	add := func(id string) Operation {
		o := Operation{ID: id, Kind: "filters", Policy: netstate.DefaultPolicy(netstate.RoleGateway, nil), Preview: []byte("{}"), Names: []byte("{}"), CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
		do(t, s, func(tx *Tx) error { return tx.AddOperation(o) })
		return o
	}
	add("a")
	add("b")
	do(t, s, func(tx *Tx) error { return tx.Advance("a", []string{Previewed}, Applying, "") })
	want(t, s.Do(bg, func(tx *Tx) error { return tx.Advance("a", []string{Previewed}, Applying, "") }), ErrConflict)
	want(t, s.Do(bg, func(tx *Tx) error { return tx.Advance("b", []string{Previewed}, Applying, "") }), ErrConflict)
	do(t, s, func(tx *Tx) error { return tx.Advance("a", []string{Applying}, Failed, "NO_SAFE_EXIT") })
	do(t, s, func(tx *Tx) error { return tx.Advance("b", []string{Previewed}, Applying, "") })
}

func TestGroupWithDevicesStays(t *testing.T) {
	s, _ := fresh(t)
	do(t, s, func(tx *Tx) error { return tx.PutGroup("tv", "TV") })
	d := member(t, s, "TV", "key-tv")
	do(t, s, func(tx *Tx) error { return tx.Move(d.ID, "tv") })
	want(t, s.Do(bg, func(tx *Tx) error { return tx.DropGroup("tv", "home") }), ErrConflict)
	do(t, s, func(tx *Tx) error { return errors.Join(tx.Revoke(d.ID), tx.DropGroup("tv", "home")) })
}

func TestAuditIsShortAndOptional(t *testing.T) {
	s, c := fresh(t)
	note := func() {
		do(t, s, func(tx *Tx) error { return tx.Audit(Event{Type: "device.revoked", Role: "admin", Result: "ok"}) })
	}
	page := func() (n int) {
		do(t, s, func(tx *Tx) error { l, _, err := tx.AuditPage(0, 100); n = len(l); return err })
		return n
	}
	note()
	c.t = c.t.Add(AuditKeep + time.Minute)
	if page() != 0 {
		t.Fatal("older than a week and still shown")
	}
	for range 5 {
		note()
	}
	do(t, s, func(tx *Tx) error {
		first, next, err := tx.AuditPage(0, 3)
		if len(first) != 3 || next == 0 {
			t.Errorf("page of %d, next %d", len(first), next)
		}
		rest, end, err2 := tx.AuditPage(next, 3)
		if len(rest) != 2 || end != 0 {
			t.Errorf("rest of %d, next %d", len(rest), end)
		}
		return errors.Join(err, err2)
	})
	do(t, s, func(tx *Tx) error { return errors.Join(tx.ClearAudit(), tx.Set("audit", "off")) })
	note()
	if page() != 0 {
		t.Fatal("recorded although it is off")
	}
}

func TestBackupHasNoSecretsAndRevivesNobody(t *testing.T) {
	s, _ := fresh(t)
	do(t, s, func(tx *Tx) error { return tx.SaveAdmin("argon-secret") })
	member(t, s, "Phone", "key-phone")
	lost := member(t, s, "Lost", "key-lost")
	var early []byte
	do(t, s, func(tx *Tx) error {
		b, err := tx.Export("gateway-key")
		if err != nil {
			return err
		}
		early, err = b.Encode()
		return err
	})
	for _, no := range []string{"argon-secret", "gw-", "session"} {
		if bytes.Contains(early, []byte(no)) {
			t.Errorf("backup contains %q", no)
		}
	}
	do(t, s, func(tx *Tx) error { return tx.Revoke(lost.ID) })
	later := member(t, s, "Later", "key-later")

	b, err := DecodeBackup(early)
	if err != nil {
		t.Fatal(err)
	}
	do(t, s, func(tx *Tx) error {
		n, err := tx.Import(b, true, nil)
		if n != 1 { // the lost one
			t.Errorf("%d devices came back as expired", n)
		}
		return err
	})
	status := func(s *Store) map[string]string {
		out := map[string]string{}
		do(t, s, func(tx *Tx) error {
			list, err := tx.Devices()
			for _, d := range list {
				out[d.Name] = d.Status
			}
			return err
		})
		return out
	}
	got := status(s)
	if got["Phone"] != Active || got["Lost"] == Active || got["Later"] != "" {
		t.Fatalf("%v", got)
	}
	do(t, s, func(tx *Tx) error {
		if used, _ := tx.KeyUsed("key-later"); !used {
			t.Errorf("%s could come back", later.Name)
		}
		return nil
	})

	other, _ := fresh(t)
	do(t, other, func(tx *Tx) error { _, err := tx.Import(b, false, []string{"x"}); return err })
	if got := status(other); got["Phone"] != Expired {
		t.Fatalf("a new gateway trusts old devices without asking: %v", got)
	}

	damaged := bytes.Replace(early, []byte("key-phone"), []byte("key-thief"), 1)
	_, err = DecodeBackup(damaged)
	want(t, err, ErrDamaged)
}

// A backup file that somebody edited cannot turn a guest into a member unseen.
func TestBackupKeepsTheEndOfAGuest(t *testing.T) {
	s, c := fresh(t)
	guest := member(t, s, "Guest", "key-guest")
	end := c.t.Add(time.Hour)
	do(t, s, func(tx *Tx) error {
		return tx.step("UPDATE device_bindings SET access_ends_at = ? WHERE id = ?", end.UnixMilli(), guest.ID)
	})
	var b Backup
	do(t, s, func(tx *Tx) (err error) { b, err = tx.Export("gateway-key"); return err })
	doubts := func(b Backup) (n int) {
		do(t, s, func(tx *Tx) error { list, err := tx.Doubts(b); n = len(list); return err })
		return n
	}
	if n := doubts(b); n != 0 {
		t.Fatalf("%d doubts about the own backup", n)
	}
	edited := b
	edited.Devices = slices.Clone(b.Devices)
	edited.Devices[0].AccessEndsAt = nil
	if n := doubts(edited); n != 1 {
		t.Fatal("nobody is told that the guest would stay for ever")
	}
	do(t, s, func(tx *Tx) error { _, err := tx.Import(b, true, nil); return err })
	c.t = end
	do(t, s, func(tx *Tx) error {
		if list, err := tx.Expire(); err != nil || len(list) != 1 {
			t.Errorf("the guest stays after the restore: %v %v", list, err)
		}
		return nil
	})
}

func TestUpgradeKeepsTheOldFileAndRefusesNewerOnes(t *testing.T) {
	c := &clock{time.Now()}
	dir := t.TempDir()
	s := open(t, dir, c)
	do(t, s, func(tx *Tx) error { return tx.SaveAdmin("hash") })
	s.Close()

	saved := migrations
	t.Cleanup(func() { migrations = saved })
	migrations = append(append([]string{}, saved...), "CREATE TABLE next (id INTEGER PRIMARY KEY) STRICT;")
	s = open(t, dir, c)
	do(t, s, func(tx *Tx) error { _, err := tx.exec("SELECT id FROM next"); return err })
	s.Close()
	migrations = saved
	_, err := Open(bg, dir, c.now)
	want(t, err, ErrNewer)

	// Going back means using the copy.
	if err := os.Rename(filepath.Join(dir, fmt.Sprintf("gateway.db.v%d", len(saved))), filepath.Join(dir, "gateway.db")); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir, c)
	do(t, s, func(tx *Tx) error { _, err := tx.Admin(); return err })
	s.Close()

	// A step that fails changes nothing.
	migrations = append(append([]string{}, saved...), "CREATE TABLE half (id INTEGER) STRICT; CREATE TABLE half (id INTEGER) STRICT;")
	if _, err := Open(bg, dir, c.now); err == nil {
		t.Fatal("a broken upgrade was accepted")
	}
	migrations = saved
	s = open(t, dir, c)
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'half'").Scan(&n); err != nil || n != 0 {
		t.Fatal("half of an upgrade stayed", n, err)
	}
}

func TestDamagedFileIsNoticed(t *testing.T) {
	c := &clock{time.Now()}
	dir := t.TempDir()
	open(t, dir, c).Close()
	path := filepath.Join(dir, "gateway.db")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 4096; i < len(b); i++ {
		b[i] ^= 0x5a
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(bg, dir, c.now); err == nil {
		t.Fatal("a damaged database was opened")
	}
}

func TestHotQueriesUseIndexes(t *testing.T) {
	s, _ := fresh(t)
	for _, q := range []string{
		"SELECT * FROM device_bindings WHERE address_index = 5 AND status IN ('invited', 'pending', 'active') AND status <> 'invited'",
		"SELECT * FROM device_bindings WHERE public_key = 'k'",
		"SELECT * FROM admin_sessions WHERE token_hash = x'00'",
		"SELECT * FROM policy_revisions WHERE state = 'active'",
		"DELETE FROM audit_events WHERE at < 5",
	} {
		rows, err := s.db.Query("EXPLAIN QUERY PLAN " + q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var a, b, c sql.NullInt64
			var text string
			if err := rows.Scan(&a, &b, &c, &text); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(text, "SCAN") {
				t.Errorf("%s: %s", q, text)
			}
		}
		rows.Close()
	}
}

func BenchmarkSession(b *testing.B) {
	s, err := Open(bg, b.TempDir(), nil)
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if err := s.Do(bg, func(tx *Tx) error {
		if err := tx.SaveAdmin("h"); err != nil {
			return err
		}
		_, err := tx.StartSession("tok", "request", "admin", "")
		return err
	}); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if err := s.Do(bg, func(tx *Tx) error {
			ss, err := tx.UseSession("tok", "request")
			if err != nil {
				return err
			}
			return tx.Touch("tok", &ss)
		}); err != nil {
			b.Fatal(err)
		}
	}
}
