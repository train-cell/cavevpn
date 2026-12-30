// Package storage keeps the settings of the desktop agent in SQLite. Nothing
// secret is in there: a row has only the name under which the secret store keeps
// a key.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

var (
	// ErrReadOnly means the database or its disk refuses writes.
	ErrReadOnly = errors.New("the database cannot be written")
	// ErrStorageFull means there is no room for a write.
	ErrStorageFull = errors.New("there is no room for the database")
	// ErrCorruptDB means the file is damaged or not ours. It stays as it is.
	ErrCorruptDB = errors.New("the database is damaged")
	// ErrNewerSchema means a newer version wrote the file. It stays as it is.
	ErrNewerSchema = errors.New("the database belongs to a newer version")
	// ErrMigration means the file could not be given the form that this version
	// needs. It has the form it had, and CopyBeforeUpdate is a checked copy.
	ErrMigration = errors.New("the database could not be brought up to date")
	// ErrSecretLeaked means somebody tried to store a key instead of its name.
	ErrSecretLeaked = errors.New("a key does not belong in the database")
)

// agentApplicationID marks the file, so the agent never opens the database of
// the gateway or of another program by mistake. It spells "CVAG".
const agentApplicationID = 0x43564147

var agentMigrations = []string{`
CREATE TABLE installation (
	one INTEGER PRIMARY KEY CHECK (one = 1),
	id TEXT NOT NULL,
	hash_key BLOB NOT NULL,
	first_run_at TEXT NOT NULL
);
CREATE TABLE settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE exits (
	exit_id TEXT PRIMARY KEY,
	owner TEXT NOT NULL,
	doc TEXT NOT NULL,
	secret_ref TEXT NOT NULL UNIQUE,
	address_ref TEXT,
	same_tag TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE profiles (
	profile_id TEXT PRIMARY KEY,
	owner TEXT NOT NULL,
	doc TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE profile_exits (
	profile_id TEXT NOT NULL REFERENCES profiles(profile_id) ON DELETE CASCADE,
	exit_id TEXT NOT NULL REFERENCES exits(exit_id) ON DELETE RESTRICT,
	PRIMARY KEY (profile_id, exit_id)
) WITHOUT ROWID;
CREATE INDEX profile_exits_by_exit ON profile_exits(exit_id);
CREATE TABLE policy_revisions (
	id TEXT PRIMARY KEY,
	parent TEXT REFERENCES policy_revisions(id) ON DELETE SET NULL,
	doc TEXT NOT NULL,
	state TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX policy_revisions_by_parent ON policy_revisions(parent);
CREATE TABLE operations (
	id TEXT PRIMARY KEY,
	doc TEXT NOT NULL,
	started_at TEXT NOT NULL,
	finished INTEGER NOT NULL
);
CREATE TABLE idempotency (
	uid TEXT NOT NULL,
	key TEXT NOT NULL,
	command TEXT NOT NULL,
	digest BLOB NOT NULL,
	revision INTEGER NOT NULL,
	answer TEXT,
	created_at TEXT NOT NULL,
	PRIMARY KEY (uid, key)
) WITHOUT ROWID;
CREATE INDEX idempotency_by_age ON idempotency(created_at);
CREATE TABLE leases (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	owner TEXT NOT NULL,
	doc TEXT NOT NULL,
	created_at TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	boot TEXT NOT NULL,
	mono_ns INTEGER NOT NULL
);
CREATE TABLE personal_rules (
	id TEXT PRIMARY KEY,
	domain TEXT NOT NULL UNIQUE,
	include_subdomains INTEGER NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE filter_sources (
	category TEXT PRIMARY KEY,
	doc TEXT NOT NULL
);
CREATE TABLE audit_events (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	kind TEXT NOT NULL,
	role TEXT NOT NULL,
	result TEXT NOT NULL,
	revision INTEGER NOT NULL
);
CREATE INDEX audit_events_by_age ON audit_events(at);
`, `
-- Until now every line said "ok" as soon as a change was accepted, and nobody
-- could read it. What may be wrong is not kept.
DELETE FROM audit_events;
ALTER TABLE audit_events ADD COLUMN op TEXT;
ALTER TABLE audit_events ADD COLUMN reason TEXT;
CREATE INDEX audit_events_by_op ON audit_events(op);
`}

// Agent is the database of the desktop agent. The engine loads it once and
// answers reads from memory, so this type only offers Load and Update.
type Agent struct {
	db   *sql.DB
	path string
}

// AgentOptions tune the database. The zero value is right for the product.
type AgentOptions struct {
	MaxPages int // a limit for tests that need a full disk
}

// OpenAgent opens or creates the database. It looks at an existing file
// read-only first: a file that is damaged, newer or not ours is left untouched.
func OpenAgent(path string, o AgentOptions) (*Agent, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	version, err := inspectAgent(path)
	if err != nil {
		return nil, err
	}
	pragmas := []string{"journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(ON)", "busy_timeout(2000)", "trusted_schema(OFF)", "secure_delete(ON)"}
	if o.MaxPages > 0 {
		pragmas = append(pragmas, fmt.Sprintf("max_page_count(%d)", o.MaxPages))
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma="+strings.Join(pragmas, "&_pragma="))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	a := &Agent{db: db, path: path}
	if err := os.Chmod(path, 0o600); err != nil && !os.IsNotExist(err) {
		db.Close()
		return nil, err
	}
	if version > 0 && version < len(agentMigrations) {
		// The step that could go wrong is the one after this line.
		if err := a.Backup(a.CopyBeforeUpdate()); err != nil {
			db.Close()
			return nil, errors.Join(ErrMigration, err)
		}
	}
	if err := a.migrate(version); err != nil {
		db.Close()
		if version > 0 {
			err = errors.Join(ErrMigration, err)
		}
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	return a, nil
}

func inspectAgent(path string) (version int, err error) {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && st.Size() == 0 {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var check string
	if err := db.QueryRow(`PRAGMA quick_check(1)`).Scan(&check); err != nil || check != "ok" {
		return 0, ErrCorruptDB
	}
	var app int
	if err := db.QueryRow(`PRAGMA application_id`).Scan(&app); err != nil {
		return 0, ErrCorruptDB
	}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return 0, ErrCorruptDB
	}
	if version > len(agentMigrations) {
		return 0, ErrNewerSchema
	}
	if app != agentApplicationID {
		return 0, ErrCorruptDB
	}
	return version, nil
}

func (a *Agent) migrate(from int) error {
	for v := from; v < len(agentMigrations); v++ {
		tx, err := a.db.Begin()
		if err != nil {
			return classify(err)
		}
		for _, q := range []string{
			agentMigrations[v],
			fmt.Sprintf(`PRAGMA user_version = %d`, v+1),
			fmt.Sprintf(`PRAGMA application_id = %d`, agentApplicationID),
		} {
			if _, err = tx.Exec(q); err != nil {
				tx.Rollback()
				return classify(err)
			}
		}
		if err := tx.Commit(); err != nil {
			return classify(err)
		}
	}
	return nil
}

// classify turns a database error into one the engine can explain. The text of
// the original never leaves this package.
func classify(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlitelib.SQLITE_FULL:
			return ErrStorageFull
		case sqlitelib.SQLITE_READONLY, sqlitelib.SQLITE_CANTOPEN, sqlitelib.SQLITE_IOERR, sqlitelib.SQLITE_PERM:
			return ErrReadOnly
		case sqlitelib.SQLITE_CORRUPT, sqlitelib.SQLITE_NOTADB:
			return ErrCorruptDB
		}
	}
	return err
}

// Close closes the database.
func (a *Agent) Close() error { return a.db.Close() }

// CopyBeforeUpdate is where the database was copied to before a newer version
// changed its form. It is there until somebody removes it.
func (a *Agent) CopyBeforeUpdate() string { return a.path + ".before-update" }

// Backup writes a checked copy. The old copy stays until the new one is good.
// It has no record of what was done and when: nobody needs that to get going
// again, and clearing it must not leave another one behind.
func (a *Agent) Backup(dest string) error {
	tmp := dest + ".new"
	_ = os.Remove(tmp)
	if _, err := a.db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		_ = os.Remove(tmp)
		return classify(err)
	}
	if err := errors.Join(os.Chmod(tmp, 0o600), withoutRecord(tmp)); err != nil {
		_ = os.Remove(tmp)
		return classify(err)
	}
	if _, err := inspectAgent(tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

// record is everything that tells what was done and when: the log, the finished
// operations, the replies kept for a request that is sent again, and the old
// changes, which have no content any more. Of the changes the last one stays: it
// can still be taken back.
var record = []string{
	`DELETE FROM audit_events`,
	`DELETE FROM operations WHERE finished=1`,
	`DELETE FROM idempotency WHERE answer IS NOT NULL`,
	`DELETE FROM policy_revisions WHERE rowid < (SELECT max(rowid) FROM policy_revisions)`,
}

func withoutRecord(path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=secure_delete(ON)&_pragma=foreign_keys(ON)")
	if err != nil {
		return err
	}
	// What was running then does not run any more.
	for _, q := range append(slices.Clone(record), `DELETE FROM operations`, `DELETE FROM idempotency`) {
		if _, err = db.Exec(q); err != nil {
			break
		}
	}
	return errors.Join(err, db.Close())
}

// CheckCopy says when a backup was made. It fails with os.ErrNotExist when
// there is none, and with another error when this program cannot read it.
func CheckCopy(backup string) (made time.Time, err error) {
	if v, err := inspectAgent(backup); err != nil {
		return made, err
	} else if v == 0 {
		return made, os.ErrNotExist
	}
	st, err := os.Stat(backup)
	if err != nil {
		return made, err
	}
	return st.ModTime(), nil
}

// RestoreAgent puts a backup in place of the database and keeps the replaced
// file next to it, if there was one. After an error everything is as it was.
// Only a person may ask for this.
func RestoreAgent(backup, path string, now time.Time) (kept string, err error) {
	if _, err := CheckCopy(backup); err != nil {
		return "", err
	}
	tmp := path + ".restore"
	if err := copyFile(backup, tmp); err != nil {
		os.Remove(tmp)
		return "", err
	}
	aside := path + ".damaged-" + now.UTC().Format("20060102T150405Z")
	var moved []string
	defer func() {
		if err != nil {
			os.Remove(tmp)
			for _, suffix := range moved {
				_ = os.Rename(aside+suffix, path+suffix)
			}
		}
	}()
	for _, suffix := range []string{"-wal", "-shm", ""} {
		switch err := os.Rename(path+suffix, aside+suffix); {
		case err == nil:
			moved, kept = append(moved, suffix), aside
		case !errors.Is(err, os.ErrNotExist):
			return "", err
		}
	}
	return kept, os.Rename(tmp, path)
}

// copyFile returns after the new file is on the disk.
func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

// Exit is a stored exit. Its key, endpoint and expected address are in the
// secret store behind SecretRef.
type Exit struct {
	contracts.Exit
	Owner      string
	SecretRef  string
	AddressRef string // last address of an endpoint given by name
	SameTag    string // equal for two exits with the same server and key
	CreatedAt  time.Time
}

// Profile is a stored profile.
type Profile struct {
	contracts.Profile
	Owner     string
	CreatedAt time.Time
}

// Lease is something that ends by itself: an exception or a firewall rule.
type Lease struct {
	ID        string
	Kind      string
	Owner     string
	Doc       json.RawMessage
	CreatedAt time.Time
	ExpiresAt time.Time
	// Spent is how much of it earlier starts of the computer used up, as far as
	// that was noted. It belongs to the reader and is not stored with the lease.
	Spent time.Duration
	// Boot and Mono are the system start and its running time at creation. They
	// notice a wall clock that was set back.
	Boot string
	Mono time.Duration
}

// PersonalRule is a name the person blocks.
type PersonalRule struct {
	ID                string
	Domain            string
	IncludeSubdomains bool
	CreatedAt         time.Time
}

// PolicyRevision is one immutable version of the settings that decide what is
// protected.
type PolicyRevision struct {
	ID, Parent, State string
	Doc               json.RawMessage
	CreatedAt         time.Time
}

// Event is one line of the log: who did what, when, and how it ended. It names
// nothing that a person chose.
type Event struct {
	ID       int64
	At       time.Time
	Kind     string
	Role     string
	Op       string // the operation that decides how it ends, if there is one
	Result   string // pending | ok | error | cancelled | taken-back
	Reason   string // code of an error
	Revision int64
}

// Answer is a remembered reply to a request.
type Answer struct {
	UID, Key, Command string
	Digest            []byte
	Revision          int64
	Body              []byte // empty while the outcome is unknown
	CreatedAt         time.Time
}

// AgentState is everything the engine keeps in memory.
type AgentState struct {
	InstallationID string
	HashKey        []byte
	Settings       map[string]json.RawMessage
	Exits          []Exit
	Profiles       []Profile
	Leases         []Lease
	Personal       []PersonalRule
	Filters        map[string]json.RawMessage
	Operations     []contracts.Operation
	LastPolicy     PolicyRevision
}

// aKey is what a key of WireGuard looks like.
var aKey = regexp.MustCompile(`^[A-Za-z0-9+/]{42,43}=$`)

func validRef(ref string) error {
	if aKey.MatchString(ref) {
		return ErrSecretLeaked
	}
	return nil
}

const stamp = "2006-01-02T15:04:05.000000000Z"

func ts(t time.Time) string { return t.UTC().Format(stamp) }

func at(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// Load reads the whole state in one transaction.
func (a *Agent) Load(ctx context.Context) (AgentState, error) {
	s := AgentState{Settings: map[string]json.RawMessage{}, Filters: map[string]json.RawMessage{}}
	tx, err := a.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return s, classify(err)
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT id, hash_key FROM installation`).Scan(&s.InstallationID, &s.HashKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s, classify(err)
	}
	each := func(q string, scan func(*sql.Rows) error) {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return
		}
		var rows *sql.Rows
		if rows, err = tx.QueryContext(ctx, q); err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			if err = scan(rows); err != nil {
				return
			}
		}
		err = rows.Err()
	}
	each(`SELECT key, value FROM settings`, func(r *sql.Rows) error {
		var k, v string
		if err := r.Scan(&k, &v); err != nil {
			return err
		}
		s.Settings[k] = json.RawMessage(v)
		return nil
	})
	each(`SELECT owner, doc, secret_ref, COALESCE(address_ref,''), same_tag, created_at FROM exits ORDER BY created_at, exit_id`, func(r *sql.Rows) error {
		var e Exit
		var doc, created string
		if err := r.Scan(&e.Owner, &doc, &e.SecretRef, &e.AddressRef, &e.SameTag, &created); err != nil {
			return err
		}
		e.CreatedAt = at(created)
		if err := json.Unmarshal([]byte(doc), &e.Exit); err != nil {
			return ErrCorruptDB
		}
		s.Exits = append(s.Exits, e)
		return nil
	})
	each(`SELECT owner, doc, created_at FROM profiles ORDER BY created_at, profile_id`, func(r *sql.Rows) error {
		var p Profile
		var doc, created string
		if err := r.Scan(&p.Owner, &doc, &created); err != nil {
			return err
		}
		p.CreatedAt = at(created)
		if err := json.Unmarshal([]byte(doc), &p.Profile); err != nil {
			return ErrCorruptDB
		}
		s.Profiles = append(s.Profiles, p)
		return nil
	})
	each(`SELECT id, kind, owner, doc, created_at, expires_at, boot, mono_ns FROM leases ORDER BY created_at, id`, func(r *sql.Rows) error {
		var l Lease
		var doc, created, expires string
		var mono int64
		if err := r.Scan(&l.ID, &l.Kind, &l.Owner, &doc, &created, &expires, &l.Boot, &mono); err != nil {
			return err
		}
		l.Doc, l.CreatedAt, l.ExpiresAt, l.Mono = json.RawMessage(doc), at(created), at(expires), time.Duration(mono)
		s.Leases = append(s.Leases, l)
		return nil
	})
	each(`SELECT id, domain, include_subdomains, created_at FROM personal_rules ORDER BY created_at, id`, func(r *sql.Rows) error {
		var p PersonalRule
		var created string
		if err := r.Scan(&p.ID, &p.Domain, &p.IncludeSubdomains, &created); err != nil {
			return err
		}
		p.CreatedAt = at(created)
		s.Personal = append(s.Personal, p)
		return nil
	})
	each(`SELECT category, doc FROM filter_sources`, func(r *sql.Rows) error {
		var k, v string
		if err := r.Scan(&k, &v); err != nil {
			return err
		}
		s.Filters[k] = json.RawMessage(v)
		return nil
	})
	each(`SELECT doc FROM operations ORDER BY started_at DESC, id LIMIT 200`, func(r *sql.Rows) error {
		var doc string
		if err := r.Scan(&doc); err != nil {
			return err
		}
		var o contracts.Operation
		if err := json.Unmarshal([]byte(doc), &o); err != nil {
			return ErrCorruptDB
		}
		s.Operations = append(s.Operations, o)
		return nil
	})
	each(`SELECT id, COALESCE(parent,''), doc, state, created_at FROM policy_revisions ORDER BY created_at DESC, rowid DESC LIMIT 1`, func(r *sql.Rows) error {
		var doc, created string
		if err := r.Scan(&s.LastPolicy.ID, &s.LastPolicy.Parent, &doc, &s.LastPolicy.State, &created); err != nil {
			return err
		}
		s.LastPolicy.Doc, s.LastPolicy.CreatedAt = json.RawMessage(doc), at(created)
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return s, classify(err)
}

// Answer looks up a remembered reply.
func (a *Agent) Answer(ctx context.Context, uid, key string) (Answer, bool, error) {
	r := Answer{UID: uid, Key: key}
	var body sql.NullString
	var created string
	err := a.db.QueryRowContext(ctx, `SELECT command, digest, revision, answer, created_at FROM idempotency WHERE uid=? AND key=?`, uid, key).
		Scan(&r.Command, &r.Digest, &r.Revision, &body, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, classify(err)
	}
	r.Body, r.CreatedAt = []byte(body.String), at(created)
	return r, true, nil
}

// Events reads the log from the newest line on, and before is the ID of the line
// after which to go on, or 0. more says that there are older ones.
func (a *Agent) Events(ctx context.Context, before int64, limit int, now time.Time) (list []Event, more bool, err error) {
	if before == 0 {
		before = math.MaxInt64
	}
	rows, err := a.db.QueryContext(ctx, `SELECT id, at, kind, role, COALESCE(op,''), result, COALESCE(reason,''), revision FROM audit_events
		WHERE id < ? AND at >= ? ORDER BY id DESC LIMIT ?`, before, ts(now.Add(-RecordKept)), limit+1)
	if err != nil {
		return nil, false, classify(err)
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		var when string
		if err := rows.Scan(&e.ID, &when, &e.Kind, &e.Role, &e.Op, &e.Result, &e.Reason, &e.Revision); err != nil {
			return nil, false, classify(err)
		}
		e.At = at(when)
		list = append(list, e)
	}
	if len(list) > limit {
		list, more = list[:limit], true
	}
	return list, more, classify(rows.Err())
}

// Update runs fn in one transaction: either everything it wrote is on disk
// afterwards, or nothing is.
func (a *Agent) Update(ctx context.Context, fn func(*Tx) error) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(err)
	}
	t := &Tx{tx: tx, ctx: ctx}
	err = fn(t)
	if err == nil {
		err = t.err
	}
	if err != nil {
		tx.Rollback()
		return classify(err)
	}
	return classify(tx.Commit())
}

var errRead = errors.New("another program reads the database")

// Scrub takes deleted records out of the journal file too. Until then a copy of
// them stays next to the database. It fails while another program reads it.
func (a *Agent) Scrub(ctx context.Context) error {
	var busy, pages, moved int
	if err := a.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &pages, &moved); err != nil {
		return classify(err)
	}
	if busy != 0 {
		return errRead
	}
	return nil
}

// Tx collects writes. The first error sticks and makes Update roll back, so
// callers do not have to check every call.
type Tx struct {
	tx  *sql.Tx
	ctx context.Context
	err error
}

func (t *Tx) exec(q string, args ...any) {
	if t.err == nil {
		_, t.err = t.tx.ExecContext(t.ctx, q, args...)
	}
}

func (t *Tx) doc(v any) string {
	b, err := json.Marshal(v)
	if err != nil && t.err == nil {
		t.err = err
	}
	return string(b)
}

// CreateInstallation writes the identity of this installation once.
func (t *Tx) CreateInstallation(id string, hashKey []byte, now time.Time) {
	t.exec(`INSERT INTO installation(one, id, hash_key, first_run_at) VALUES (1,?,?,?)`, id, hashKey, ts(now))
}

// PutSetting stores one setting as JSON.
func (t *Tx) PutSetting(key string, v any) {
	t.exec(`INSERT INTO settings(key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, t.doc(v))
}

// PutExit stores an exit without anything secret.
func (t *Tx) PutExit(e Exit) {
	if err := errors.Join(validRef(e.SecretRef), validRef(e.AddressRef)); err != nil && t.err == nil {
		t.err = err
	}
	// These describe the present, not the exit, so they are not stored.
	e.Exit.Health, e.Exit.LastCheckedAt, e.Exit.RttMs, e.Exit.Rank, e.Exit.RankReason, e.Exit.UsedByProfileIDs = "unknown", nil, nil, nil, nil, nil
	t.exec(`INSERT INTO exits(exit_id, owner, doc, secret_ref, address_ref, same_tag, created_at) VALUES (?,?,?,?,NULLIF(?,''),?,?)
		ON CONFLICT(exit_id) DO UPDATE SET doc=excluded.doc, secret_ref=excluded.secret_ref, address_ref=excluded.address_ref, same_tag=excluded.same_tag`,
		e.ExitID, e.Owner, t.doc(e.Exit), e.SecretRef, e.AddressRef, e.SameTag, ts(e.CreatedAt))
}

// DeleteExit removes an exit. It fails while a profile still refers to it.
func (t *Tx) DeleteExit(id string) { t.erase(`DELETE FROM exits WHERE exit_id=?`, id) }

// erase deletes a record, and the remembered replies that repeat it. A request
// that is sent again later is still not run twice: it names an old revision.
func (t *Tx) erase(q, id string) {
	t.exec(q, id)
	t.exec(`DELETE FROM idempotency WHERE instr(answer, ?) > 0`, id)
}

// PutProfile stores a profile and its references to exits.
func (t *Tx) PutProfile(p Profile) {
	t.exec(`INSERT INTO profiles(profile_id, owner, doc, created_at) VALUES (?,?,?,?)
		ON CONFLICT(profile_id) DO UPDATE SET doc=excluded.doc`, p.ProfileID, p.Owner, t.doc(p.Profile), ts(p.CreatedAt))
	t.exec(`DELETE FROM profile_exits WHERE profile_id=?`, p.ProfileID)
	ids := p.AllowedExitIDs
	if p.PreferredExitID != nil {
		ids = append(ids[:len(ids):len(ids)], *p.PreferredExitID)
	}
	for _, id := range ids {
		t.exec(`INSERT OR IGNORE INTO profile_exits(profile_id, exit_id) VALUES (?,?)`, p.ProfileID, id)
	}
}

// DeleteProfile removes a profile.
func (t *Tx) DeleteProfile(id string) { t.erase(`DELETE FROM profiles WHERE profile_id=?`, id) }

// PutLease stores a lease.
func (t *Tx) PutLease(l Lease) {
	t.exec(`INSERT INTO leases(id, kind, owner, doc, created_at, expires_at, boot, mono_ns) VALUES (?,?,?,?,?,?,?,?)`,
		l.ID, l.Kind, l.Owner, string(l.Doc), ts(l.CreatedAt), ts(l.ExpiresAt), l.Boot, int64(l.Mono))
}

// DeleteLease removes a lease.
func (t *Tx) DeleteLease(id string) { t.erase(`DELETE FROM leases WHERE id=?`, id) }

// PutPersonalRule stores a personal rule.
func (t *Tx) PutPersonalRule(p PersonalRule) {
	t.exec(`INSERT INTO personal_rules(id, domain, include_subdomains, created_at) VALUES (?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET include_subdomains=excluded.include_subdomains`, p.ID, p.Domain, p.IncludeSubdomains, ts(p.CreatedAt))
}

// DeletePersonalRule removes a personal rule.
func (t *Tx) DeletePersonalRule(id string) { t.erase(`DELETE FROM personal_rules WHERE id=?`, id) }

// PutFilter stores the state of one filter category.
func (t *Tx) PutFilter(category string, v any) {
	t.exec(`INSERT INTO filter_sources(category, doc) VALUES (?,?) ON CONFLICT(category) DO UPDATE SET doc=excluded.doc`, category, t.doc(v))
}

// PutOperation stores an operation and forgets the oldest finished ones.
func (t *Tx) PutOperation(o contracts.Operation) {
	finished := o.Result != "pending"
	t.exec(`INSERT INTO operations(id, doc, started_at, finished) VALUES (?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET doc=excluded.doc, finished=excluded.finished`, o.OperationID, t.doc(o), ts(at(o.StartedAt)), finished)
	if finished {
		t.exec(`DELETE FROM operations WHERE finished=1 AND id NOT IN (SELECT id FROM operations ORDER BY started_at DESC, id LIMIT 200)`)
	}
}

// PutAnswer remembers a reply.
func (t *Tx) PutAnswer(r Answer) {
	t.exec(`INSERT INTO idempotency(uid, key, command, digest, revision, answer, created_at) VALUES (?,?,?,?,?,NULLIF(?,''),?)
		ON CONFLICT(uid, key) DO UPDATE SET revision=excluded.revision, answer=excluded.answer`,
		r.UID, r.Key, r.Command, r.Digest, r.Revision, string(r.Body), ts(r.CreatedAt))
}

// DropAnswer forgets a reply, so the same request may run again.
func (t *Tx) DropAnswer(uid, key string) {
	t.exec(`DELETE FROM idempotency WHERE uid=? AND key=?`, uid, key)
}

// PutPolicy stores a policy revision, or a new version of it, and keeps the last
// fifty. Only the newest keeps its content, because only that can be taken back.
// Of the others it is enough to know that they were there and how they ended.
func (t *Tx) PutPolicy(p PolicyRevision) {
	t.exec(`INSERT INTO policy_revisions(id, parent, doc, state, created_at) VALUES (?,NULLIF(?,''),?,?,?)
		ON CONFLICT(id) DO UPDATE SET doc=excluded.doc, state=excluded.state`,
		p.ID, p.Parent, string(p.Doc), p.State, ts(p.CreatedAt))
	t.exec(`DELETE FROM policy_revisions WHERE rowid NOT IN (SELECT rowid FROM policy_revisions ORDER BY rowid DESC LIMIT 50)`)
	t.KeepPolicy(p.ID)
}

// KeepPolicy removes the content of every revision but one, or of all of them.
func (t *Tx) KeepPolicy(id string) {
	t.exec(`UPDATE policy_revisions SET doc='{}' WHERE id<>? AND doc<>'{}'`, id)
}

// SetPolicyState changes only the state of a revision.
func (t *Tx) SetPolicyState(id, state string) {
	t.exec(`UPDATE policy_revisions SET state=? WHERE id=?`, state, id)
}

// Audit adds a line to the log.
func (t *Tx) Audit(e Event) {
	t.exec(`INSERT INTO audit_events(at, kind, role, op, result, reason, revision) VALUES (?,?,?,NULLIF(?,''),?,NULLIF(?,''),?)`,
		ts(e.At), e.Kind, e.Role, e.Op, e.Result, e.Reason, e.Revision)
}

// Ended says in the log how an operation ended, or that what it did was taken
// back later. Without a line there is nothing to say.
func (t *Tx) Ended(op, result, reason string) {
	if op != "" {
		t.exec(`UPDATE audit_events SET result=?, reason=NULLIF(?,'') WHERE op=?`, result, reason, op)
	}
}

// CutOff ends the lines of what ran when the agent before ended.
func (t *Tx) CutOff(reason string) {
	t.exec(`UPDATE audit_events SET result='error', reason=? WHERE result='pending'`, reason)
}

// DropOperation removes an operation that is over.
func (t *Tx) DropOperation(id string) { t.exec(`DELETE FROM operations WHERE id=?`, id) }

// ForgetRecord deletes what tells what was done and when. What still runs stays,
// because the next start has to know that it was cut off.
func (t *Tx) ForgetRecord() {
	for _, q := range record {
		t.exec(q)
	}
}

const (
	// RecordKept is the longest time for which the log and finished operations
	// stay, and PruneEvery how often Prune has to run for that to be true.
	RecordKept = 7 * 24 * time.Hour
	PruneEvery = time.Hour
)

// Prune removes what has outlived its use: replies after two days, and the
// record of what was done before it is seven days old.
func (t *Tx) Prune(now time.Time) {
	t.exec(`DELETE FROM idempotency WHERE created_at < ?`, ts(now.Add(-48*time.Hour)))
	t.exec(`DELETE FROM idempotency WHERE (uid, key) NOT IN (SELECT uid, key FROM idempotency ORDER BY created_at DESC LIMIT 5000)`)
	old := ts(now.Add(PruneEvery - RecordKept))
	t.exec(`DELETE FROM audit_events WHERE at < ?`, old)
	t.exec(`DELETE FROM operations WHERE finished=1 AND started_at < ?`, old)
}
