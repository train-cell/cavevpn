package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

var t0 = time.Date(2026, 12, 29, 10, 0, 0, 123456789, time.UTC)

func openAgent(t testing.TB, path string, o AgentOptions) *Agent {
	t.Helper()
	a, err := OpenAgent(path, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func update(t testing.TB, a *Agent, fn func(*Tx)) {
	t.Helper()
	if err := a.Update(context.Background(), func(tx *Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

func load(t testing.TB, a *Agent) AgentState {
	t.Helper()
	s, err := a.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func anExit(id string) Exit {
	return Exit{Exit: contracts.Exit{ExitID: id, Label: id, Kind: "own-server", LocationKind: "unknown", Transport: "wireguard", Families: []string{"ipv4"}, Enabled: true},
		Owner: "501", SecretRef: "ref-" + id, SameTag: "tag-" + id, CreatedAt: t0}
}

func aProfile(id string, exits ...string) Profile {
	return Profile{Profile: contracts.Profile{ProfileID: id, DisplayName: id, RoutingMode: "DIRECT", AllowedExitIDs: exits}, Owner: "501", CreatedAt: t0}
}

func TestAgentStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	a := openAgent(t, path, AgentOptions{})
	rtt := 12.5
	measured := anExit("x1")
	measured.Health, measured.RttMs = "up", &rtt
	lease := Lease{ID: "l1", Kind: "exception", Owner: "501", Doc: json.RawMessage(`{"domain":"a.example"}`), CreatedAt: t0, ExpiresAt: t0.Add(time.Minute), Boot: "b", Mono: 5}
	update(t, a, func(tx *Tx) {
		tx.CreateInstallation("inst", []byte{1, 2, 3}, t0)
		tx.PutSetting("revision", 41)
		tx.PutExit(measured)
		tx.PutProfile(aProfile("p1", "x1"))
		tx.PutLease(lease)
		tx.PutPersonalRule(PersonalRule{ID: "r1", Domain: "b.example", IncludeSubdomains: true, CreatedAt: t0})
		tx.PutFilter("ads", map[string]any{"enabled": true})
		tx.PutOperation(contracts.Operation{OperationID: "op1", Type: "connect", Result: "pending", StartedAt: t0.Format(time.RFC3339)})
		tx.PutPolicy(PolicyRevision{ID: "pol1", Doc: json.RawMessage(`{}`), State: "active", CreatedAt: t0})
		tx.PutPolicy(PolicyRevision{ID: "pol2", Parent: "pol1", Doc: json.RawMessage(`{"a":1}`), State: "active", CreatedAt: t0})
		tx.PutAnswer(Answer{UID: "501", Key: "k", Command: "c", Digest: []byte{9}, Revision: 4, Body: []byte(`{}`), CreatedAt: t0})
	})
	// No Close: the process may be killed right after the answer went out.
	s := load(t, openAgent(t, path, AgentOptions{}))
	if s.InstallationID != "inst" || !bytes.Equal(s.HashKey, []byte{1, 2, 3}) || string(s.Settings["revision"]) != "41" {
		t.Fatalf("installation: %+v", s)
	}
	if len(s.Exits) != 1 || s.Exits[0].SecretRef != "ref-x1" || s.Exits[0].Health != "unknown" || s.Exits[0].RttMs != nil {
		t.Fatalf("a measurement must not survive a restart: %+v", s.Exits)
	}
	if len(s.Profiles) != 1 || s.Profiles[0].AllowedExitIDs[0] != "x1" || !s.Profiles[0].CreatedAt.Equal(t0) {
		t.Fatalf("profiles: %+v", s.Profiles)
	}
	if len(s.Leases) != 1 || !s.Leases[0].ExpiresAt.Equal(lease.ExpiresAt) || s.Leases[0].Mono != 5 || len(s.Personal) != 1 || len(s.Operations) != 1 {
		t.Fatalf("leases: %+v personal: %+v", s.Leases, s.Personal)
	}
	if s.LastPolicy.ID != "pol2" || s.LastPolicy.Parent != "pol1" {
		t.Fatalf("policy: %+v", s.LastPolicy)
	}
	r, ok, err := a.Answer(context.Background(), "501", "k")
	if err != nil || !ok || r.Revision != 4 || string(r.Body) != "{}" {
		t.Fatalf("answer: %+v %v %v", r, ok, err)
	}
	if _, ok, _ := a.Answer(context.Background(), "502", "k"); ok {
		t.Fatal("another user got the answer")
	}
}

func TestReferencedExitCannotDisappear(t *testing.T) {
	a := openAgent(t, filepath.Join(t.TempDir(), "agent.db"), AgentOptions{})
	update(t, a, func(tx *Tx) { tx.PutExit(anExit("x1")); tx.PutProfile(aProfile("p1", "x1")) })
	err := a.Update(context.Background(), func(tx *Tx) error {
		tx.PutSetting("before", true) // must be rolled back with the rest
		tx.DeleteExit("x1")
		return nil
	})
	if s := load(t, a); err == nil || len(s.Exits) != 1 || s.Settings["before"] != nil {
		t.Fatalf("err=%v state=%+v", err, s)
	}
	if err := a.Update(context.Background(), func(tx *Tx) error { tx.PutProfile(aProfile("p2", "nobody")); return nil }); err == nil {
		t.Fatal("a profile may not refer to an exit that does not exist")
	}
}

func TestRawKeyIsRefusedAsReference(t *testing.T) {
	a := openAgent(t, filepath.Join(t.TempDir(), "agent.db"), AgentOptions{})
	e := anExit("x1")
	e.SecretRef = "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE="
	if err := a.Update(context.Background(), func(tx *Tx) error { tx.PutExit(e); return nil }); !errors.Is(err, ErrSecretLeaked) {
		t.Fatalf("got %v", err)
	}
}

func hash(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func TestDamagedNewerOrForeignFilesStayUntouched(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "agent.db")
	a := openAgent(t, good, AgentOptions{})
	update(t, a, func(tx *Tx) { tx.CreateInstallation("inst", []byte{1}, t0) })
	backup := filepath.Join(dir, "backup.db")
	if err := a.Backup(backup); err != nil {
		t.Fatal(err)
	}
	a.Close()

	newer := filepath.Join(dir, "newer.db")
	foreign := filepath.Join(dir, "foreign.db")
	for path, q := range map[string]string{
		newer:   fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d; CREATE TABLE future(x);", agentApplicationID, len(agentMigrations)+1),
		foreign: "CREATE TABLE other(x); INSERT INTO other VALUES (1);",
	} {
		db, _ := sql.Open("sqlite", path)
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}
	broken := filepath.Join(dir, "broken.db")
	b, _ := os.ReadFile(good)
	copy(b[len(b)/3:], bytes.Repeat([]byte{0xee}, len(b)/3))
	if err := os.WriteFile(broken, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]error{newer: ErrNewerSchema, foreign: ErrCorruptDB, broken: ErrCorruptDB} {
		before := hash(t, path)
		if _, err := OpenAgent(path, AgentOptions{}); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", filepath.Base(path), err, want)
		}
		if hash(t, path) != before {
			t.Errorf("%s was changed", filepath.Base(path))
		}
	}

	before := hash(t, broken)
	if _, err := RestoreAgent(newer, broken, t0); err == nil || hash(t, broken) != before {
		t.Fatal("an unusable backup replaced the database")
	}
	kept, err := RestoreAgent(backup, broken, t0)
	if err != nil || hash(t, kept) != before {
		t.Fatalf("the damaged file was not kept: %v", err)
	}
	if s := load(t, openAgent(t, broken, AgentOptions{})); s.InstallationID != "inst" {
		t.Fatalf("restored state: %+v", s)
	}
}

func TestFullDiskRefusesTheWriteAndKeepsTheState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	openAgent(t, path, AgentOptions{}).Close()
	st, _ := os.Stat(path)
	a := openAgent(t, path, AgentOptions{MaxPages: int(st.Size()/4096) + 4})
	update(t, a, func(tx *Tx) { tx.PutSetting("kept", 1) })
	var err error
	for i := 0; i < 200 && err == nil; i++ {
		err = a.Update(context.Background(), func(tx *Tx) error {
			tx.PutSetting(fmt.Sprint("k", i), string(bytes.Repeat([]byte("x"), 1000)))
			tx.PutSetting("last", i)
			return nil
		})
	}
	if !errors.Is(err, ErrStorageFull) {
		t.Fatalf("got %v", err)
	}
	s := load(t, a)
	var last int
	_ = json.Unmarshal(s.Settings["last"], &last)
	if s.Settings["kept"] == nil || s.Settings[fmt.Sprint("k", last)] == nil || s.Settings[fmt.Sprint("k", last+1)] != nil {
		t.Fatalf("half of a write is visible, last=%d", last)
	}
}

// steps gives the database other steps to its present form for one test.
func steps(t *testing.T, more ...string) {
	was := agentMigrations
	agentMigrations = append(slices.Clone(was), more...)
	t.Cleanup(func() { agentMigrations = was })
}

// filled is a database with something in it that a person would miss.
func filled(t *testing.T) (path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "agent.db")
	a := openAgent(t, path, AgentOptions{})
	update(t, a, func(tx *Tx) {
		tx.CreateInstallation("inst", []byte{1}, t0)
		tx.PutExit(anExit("x1"))
		tx.PutProfile(aProfile("p1", "x1"))
	})
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func whole(t *testing.T, path string) {
	t.Helper()
	a := openAgent(t, path, AgentOptions{})
	if s := load(t, a); s.InstallationID != "inst" || len(s.Exits) != 1 || len(s.Profiles) != 1 {
		t.Errorf("%s lost something: %+v", filepath.Base(path), s)
	}
	a.Close()
}

func TestOpeningAgainChangesNothing(t *testing.T) {
	path := filled(t)
	before := hash(t, path)
	whole(t, path)
	if hash(t, path) != before {
		t.Error("the file is different")
	}
	if _, err := os.Stat(path + ".before-update"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a copy was made without a reason: %v", err)
	}
}

func TestNewFormKeepsEverythingAndACopy(t *testing.T) {
	path := filled(t)
	was := len(agentMigrations)
	steps(t, `CREATE TABLE later (x TEXT)`)
	whole(t, path)
	if v, err := inspectAgent(path); err != nil || v != was+1 {
		t.Fatalf("form %d, %v", v, err)
	}
	if v, err := inspectAgent(path + ".before-update"); err != nil || v != was {
		t.Fatalf("the copy has the form %d, %v", v, err)
	}
	whole(t, path+".before-update")
}

// A step to a new form that fails in the middle leaves the file as it was, and a
// copy next to it that was checked. The version before can go on with either.
func TestFailedStepLeavesTheDatabaseAndACopy(t *testing.T) {
	big := fmt.Sprintf(`CREATE TABLE later (x BLOB); INSERT INTO later VALUES (zeroblob(%d));`, 1<<20)
	for name, c := range map[string]struct {
		step  string
		pages int
		want  error
	}{
		"broken":    {`CREATE TABLE later (x TEXT); INSERT INTO nowhere VALUES (1);`, 0, ErrMigration},
		"full disk": {big, 60, ErrStorageFull},
	} {
		t.Run(name, func(t *testing.T) {
			path := filled(t)
			was := len(agentMigrations)
			t.Run("fails", func(t *testing.T) {
				steps(t, c.step)
				for range 2 { // the service is started again and tries again
					_, err := OpenAgent(path, AgentOptions{MaxPages: c.pages})
					if !errors.Is(err, ErrMigration) || !errors.Is(err, c.want) {
						t.Fatalf("got %v", err)
					}
				}
			})
			for _, file := range []string{path, path + ".before-update"} {
				if v, err := inspectAgent(file); err != nil || v != was {
					t.Errorf("%s has the form %d, %v", filepath.Base(file), v, err)
				}
				whole(t, file)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var n int
			if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='later'`).Scan(&n); err != nil || n != 0 {
				t.Errorf("half of the step is there: %d, %v", n, err)
			}
		})
	}
}

// Without a copy the step is not even tried.
func TestNoStepWithoutACopy(t *testing.T) {
	path := filled(t)
	was := len(agentMigrations)
	inTheWay := filepath.Join(path+".before-update.new", "x")
	if err := os.MkdirAll(inTheWay, 0o700); err != nil {
		t.Fatal(err)
	}
	steps(t, `CREATE TABLE later (x TEXT)`)
	if _, err := OpenAgent(path, AgentOptions{}); !errors.Is(err, ErrMigration) {
		t.Fatalf("got %v", err)
	}
	if v, err := inspectAgent(path); err != nil || v != was {
		t.Errorf("form %d, %v", v, err)
	}
}

func TestPruneKeepsWhatIsStillNeeded(t *testing.T) {
	a := openAgent(t, filepath.Join(t.TempDir(), "agent.db"), AgentOptions{})
	now := t0.Add(8 * 24 * time.Hour)
	update(t, a, func(tx *Tx) {
		tx.PutAnswer(Answer{UID: "1", Key: "old", Digest: []byte{1}, CreatedAt: t0})
		tx.PutAnswer(Answer{UID: "1", Key: "new", Digest: []byte{1}, CreatedAt: now.Add(-time.Hour)})
		tx.Audit(t0, "connect", "user", "ok", 1)
		tx.Audit(now.Add(-6*24*time.Hour), "connect", "user", "ok", 2)
		for i := 0; i < 250; i++ {
			tx.PutOperation(contracts.Operation{OperationID: fmt.Sprintf("op%03d", i), Result: "ok", StartedAt: t0.Add(time.Duration(i) * time.Second).Format(time.RFC3339)})
		}
		tx.PutOperation(contracts.Operation{OperationID: "unfinished", Result: "pending", StartedAt: t0.Add(-time.Hour).Format(time.RFC3339)})
		tx.PutOperation(contracts.Operation{OperationID: "op-last", Result: "ok", StartedAt: now.Format(time.RFC3339)})
		tx.Prune(now)
	})
	ctx := context.Background()
	if _, ok, _ := a.Answer(ctx, "1", "old"); ok {
		t.Error("old answer kept")
	}
	if _, ok, _ := a.Answer(ctx, "1", "new"); !ok {
		t.Error("recent answer lost")
	}
	count := func(q string) (n int) {
		if err := a.db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM audit_events`); n != 1 {
		t.Errorf("%d audit events", n)
	}
	if n := count(`SELECT count(*) FROM operations`); n != 201 {
		t.Errorf("%d operations", n)
	}
	if n := count(`SELECT count(*) FROM operations WHERE id='unfinished'`); n != 1 {
		t.Error("an unfinished operation was forgotten")
	}
}

// What a person deletes is gone from the disk, not only from the tables.
func TestDeletedRecordsLeaveNothingInTheFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	a := openAgent(t, path, AgentOptions{})
	const mark = "canary-7f3a91"
	onDisk := func() (found []string) {
		files, _ := filepath.Glob(path + "*")
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte(mark)) {
				found = append(found, filepath.Base(f))
			}
		}
		return found
	}
	if err := a.Update(context.Background(), func(tx *Tx) error {
		for i := range 300 {
			tx.Audit(time.Unix(int64(i), 0), mark, "owner", "ok", int64(i))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(onDisk()) == 0 {
		t.Fatal("the search does not find what is there")
	}
	for _, copy := range []string{path + ".backup", a.CopyBeforeUpdate()} {
		if err := a.Backup(copy); err != nil {
			t.Fatal(err)
		}
		if f := onDisk(); slices.Contains(f, filepath.Base(copy)) {
			t.Errorf("the record is in a copy: %v", f)
		}
	}
	if err := a.Update(context.Background(), func(tx *Tx) error { tx.ClearAudit(); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := a.Scrub(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f := onDisk(); len(f) > 0 {
		t.Errorf("still in %v after deleting", f)
	}
	b := openAgent(t, path+".backup", AgentOptions{}) // the copy is a database of its own
	if _, err := b.Load(context.Background()); err != nil {
		t.Errorf("the copy cannot be used: %v", err)
	}
}
