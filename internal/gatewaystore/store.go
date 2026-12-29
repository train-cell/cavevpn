// Package gatewaystore keeps what the gateway daemon has to remember: the
// administrator, devices, groups, policies, changes and a short record of
// administration. It never sees a private key.
package gatewaystore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Errors a caller can act on.
var (
	ErrNotFound = errors.New("not found")
	// ErrNoPolicy is the time before the network helper answered for the first
	// time. Nothing is missing then, it is only not known yet.
	ErrNoPolicy = fmt.Errorf("no policy yet: %w", ErrNotFound)
	ErrConflict = errors.New("conflict")
	ErrFull     = errors.New("storage is full")
	ErrNewer    = errors.New("the database belongs to a newer version")
)

// Store is one open database.
type Store struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

// Tx is one transaction. Everything that must happen together happens in one,
// and none stays open while the network or the helper is asked.
type Tx struct {
	tx  *sql.Tx
	ctx context.Context
	now time.Time
}

// NewID returns an identifier that is safe in a path and says nothing.
func NewID(prefix string) string {
	b := make([]byte, 10)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system has no randomness left, nothing is safe any more
	}
	return prefix + "-" + hex.EncodeToString(b)
}

// Open opens or creates the database in dir and brings it to this version. The
// previous version stays next to it as a file until the next upgrade.
func Open(ctx context.Context, dir string, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	path := filepath.Join(dir, "gateway.db")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return nil, err
	}
	q := url.Values{"_pragma": {"journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(ON)", "busy_timeout(5000)", "trusted_schema(OFF)", "secure_delete(ON)"}, "_txlock": {"immediate"}}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	// One writer at a time is all a home needs, and it rules out a whole class
	// of locking errors.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path, now: now}
	if err := s.prepare(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

// Close ends all work.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) prepare(ctx context.Context) error {
	var verdict string
	if err := s.db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&verdict); err != nil {
		return fmt.Errorf("the database cannot be read: %w", err)
	}
	if verdict != "ok" {
		return errors.New("the database is damaged")
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return ErrNewer
	}
	if version > 0 && version < len(migrations) {
		if err := s.keepOld(ctx, version); err != nil {
			return fmt.Errorf("no copy before the upgrade, so no upgrade: %w", err)
		}
	}
	for ; version < len(migrations); version++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, migrations[version])
		if err == nil {
			_, err = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version+1))
		}
		if err != nil {
			return errors.Join(fmt.Errorf("upgrade step %d: %w", version+1, err), tx.Rollback())
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return s.Do(ctx, func(t *Tx) error {
		_, err := t.exec(`INSERT INTO installation (only_row, gateway_id, label, created_at, latest_at) VALUES (1, ?1, '', ?2, ?2) ON CONFLICT DO NOTHING`, NewID("gw"), t.now.UnixMilli())
		return err
	})
}

// keepOld writes a complete copy, so going back to the previous version of the
// program means putting one file back.
func (s *Store) keepOld(ctx context.Context, version int) error {
	to := fmt.Sprintf("%s.v%d", s.path, version)
	if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", to); err != nil {
		return err
	}
	return os.Chmod(to, 0o600)
}

// Do runs f in one transaction with a time that never goes back.
func (s *Store) Do(ctx context.Context, f func(*Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return known(err)
	}
	t := &Tx{tx: tx, ctx: ctx, now: s.now().UTC().Truncate(time.Millisecond)}
	var latest int64
	switch err := tx.QueryRowContext(ctx, "SELECT latest_at FROM installation").Scan(&latest); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return errors.Join(known(err), tx.Rollback())
	case t.now.UnixMilli() < latest:
		t.now = fromMilli(latest)
	case t.now.UnixMilli() > latest+1000:
		// Once a second is enough, and saves a write for most readers.
		if _, err := t.exec("UPDATE installation SET latest_at = ?", t.now.UnixMilli()); err != nil {
			return errors.Join(err, tx.Rollback())
		}
	}
	if err := f(t); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return known(tx.Commit())
}

// Now is the time of the transaction.
func (t *Tx) Now() time.Time { return t.now }

func (t *Tx) exec(q string, args ...any) (int64, error) {
	r, err := t.tx.ExecContext(t.ctx, q, args...)
	if err != nil {
		return 0, known(err)
	}
	return r.RowsAffected()
}

func (t *Tx) one(q string, args []any, into ...any) error {
	return known(t.tx.QueryRowContext(t.ctx, q, args...).Scan(into...))
}

func (t *Tx) many(q string, args []any, row func(scan func(...any) error) error) error {
	rows, err := t.tx.QueryContext(t.ctx, q, args...)
	if err != nil {
		return known(err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return known(err)
		}
	}
	return known(rows.Err())
}

func known(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var e *sqlite.Error
	if errors.As(err, &e) {
		switch e.Code() & 0xff {
		case sqlite3.SQLITE_CONSTRAINT:
			return errors.Join(ErrConflict, err)
		case sqlite3.SQLITE_FULL, sqlite3.SQLITE_IOERR:
			return errors.Join(ErrFull, err)
		}
	}
	return err
}

func fromMilli(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func optional(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

func pointer(ms sql.NullInt64) *time.Time {
	if !ms.Valid {
		return nil
	}
	t := fromMilli(ms.Int64)
	return &t
}

// Installation identifies this gateway. It is new on every installation and
// never part of a backup.
type Installation struct {
	GatewayID string
	Label     string
	CreatedAt time.Time
}

func (t *Tx) Installation() (Installation, error) {
	var i Installation
	var at int64
	err := t.one("SELECT gateway_id, label, created_at FROM installation", nil, &i.GatewayID, &i.Label, &at)
	i.CreatedAt = fromMilli(at)
	return i, err
}

// SetLabel names the gateway for people.
func (t *Tx) SetLabel(label string) error {
	_, err := t.exec("UPDATE installation SET label = ?", label)
	return err
}

// Settings are small switches.
func (t *Tx) Setting(key, otherwise string) (string, error) {
	var v string
	err := t.one("SELECT value FROM settings WHERE key = ?", []any{key}, &v)
	if errors.Is(err, ErrNotFound) {
		return otherwise, nil
	}
	return v, err
}

func (t *Tx) Set(key, value string) error {
	_, err := t.exec("INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// Audit

// AuditKeep is how long administration is remembered.
const AuditKeep = 7 * 24 * time.Hour

// Event is one line of the administrative record. It never says which device,
// address or website was involved.
type Event struct {
	At       time.Time `json:"at"`
	Type     string    `json:"type"`
	Role     string    `json:"role"`
	Result   string    `json:"result"`
	Revision *uint64   `json:"revision"`
}

// Audit adds a line when the owner keeps the record on.
func (t *Tx) Audit(e Event) error {
	on, err := t.Setting("audit", "on")
	if err != nil || on != "on" {
		return err
	}
	var rev any
	if e.Revision != nil {
		rev = int64(*e.Revision)
	}
	_, err = t.exec("INSERT INTO audit_events (at, type, role, result, revision) VALUES (?, ?, ?, ?, ?)", t.now.UnixMilli(), e.Type, e.Role, e.Result, rev)
	return err
}

// AuditPage returns lines before the given one, newest first.
func (t *Tx) AuditPage(before int64, limit int) (list []Event, next int64, err error) {
	if before <= 0 {
		before = 1 << 62
	}
	list = []Event{}
	var last int64
	err = t.many("SELECT id, at, type, role, result, revision FROM audit_events WHERE id < ? AND at >= ? ORDER BY id DESC LIMIT ?",
		[]any{before, t.now.Add(-AuditKeep).UnixMilli(), limit + 1}, func(scan func(...any) error) error {
			var e Event
			var id, at int64
			var rev sql.NullInt64
			if err := scan(&id, &at, &e.Type, &e.Role, &e.Result, &rev); err != nil {
				return err
			}
			if len(list) == limit {
				next = last
				return nil
			}
			e.At = fromMilli(at)
			if rev.Valid {
				n := uint64(rev.Int64)
				e.Revision = &n
			}
			list, last = append(list, e), id
			return nil
		})
	return list, next, err
}

// ClearAudit empties the record.
func (t *Tx) ClearAudit() error { _, err := t.exec("DELETE FROM audit_events"); return err }

// Clean removes what is too old to keep. Settled changes stay for a week, so
// the screen can explain what happened.
func (t *Tx) Clean() error {
	day, week := t.now.Add(-24*time.Hour).UnixMilli(), t.now.Add(-AuditKeep).UnixMilli()
	for _, q := range []struct {
		sql string
		arg int64
	}{
		{"DELETE FROM audit_events WHERE at < ?", week},
		{"DELETE FROM idempotency WHERE created_at < ?", day},
		{"DELETE FROM admin_sessions WHERE expires_at <= ?", t.now.UnixMilli()},
		{"DELETE FROM admin_sessions WHERE seen_at <= ?", t.now.Add(-SessionIdle).UnixMilli()},
		{"DELETE FROM one_time_codes WHERE expires_at <= ?", t.now.UnixMilli()},
		{"DELETE FROM operations WHERE stage = 'previewed' AND expires_at <= ?", t.now.UnixMilli()},
		{"DELETE FROM operations WHERE stage IN ('confirmed', 'rolled-back', 'failed') AND settled_at < ?", week},
		{"DELETE FROM policy_revisions WHERE state <> 'active' AND created_at < ?", week},
		{"DELETE FROM device_bindings WHERE status = 'expired' AND ended_at < ?", day},
	} {
		if _, err := t.exec(q.sql, q.arg); err != nil {
			return err
		}
	}
	return nil
}

// Idempotency

// Claim reserves a key for one request. It returns the stored answer when the
// same request already ran, and ErrConflict when the key was used for another
// one or the first is still running.
func (t *Tx) Claim(key string, request []byte) (status int, response []byte, done bool, err error) {
	n, err := t.exec("INSERT INTO idempotency (key, request, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", key, request, t.now.UnixMilli())
	if err != nil || n == 1 {
		return 0, nil, false, err
	}
	var was []byte
	var st sql.NullInt64
	if err := t.one("SELECT request, status, response FROM idempotency WHERE key = ?", []any{key}, &was, &st, &response); err != nil {
		return 0, nil, false, err
	}
	if !slices.Equal(was, request) || !st.Valid {
		return 0, nil, false, ErrConflict
	}
	return int(st.Int64), response, true, nil
}

// Answer stores the result of a claimed request.
func (t *Tx) Answer(key string, status int, response []byte) error {
	_, err := t.exec("UPDATE idempotency SET status = ?, response = ? WHERE key = ?", status, response, key)
	return err
}

// Release forgets a claim whose request changed nothing, so it can be tried
// again with the same key.
func (t *Tx) Release(key string) error {
	_, err := t.exec("DELETE FROM idempotency WHERE key = ? AND status IS NULL", key)
	return err
}

// ReleaseUnfinished runs at start. A claim without an answer belongs to a
// process that no longer exists.
func (t *Tx) ReleaseUnfinished() error {
	_, err := t.exec("DELETE FROM idempotency WHERE status IS NULL")
	return err
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
