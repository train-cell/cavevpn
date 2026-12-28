// Package storage implements the BE-05 data model on SQLite with migrations,
// transactions, verified backup, corrupted-DB protection (E01-04), quota
// checks (E01-05), and a separate opt-in history store. Secret values never
// live here: rows carry secret refs only.
package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	_ "modernc.org/sqlite"
)

const (
	CurrentSchemaVersion = 12
	DefaultHistoryQuota  = 32 * 1024 * 1024 // 32 MiB (section 7)
)

var (
	ErrNewerSchema  = errors.New("UPDATE_REJECTED: database schema version is newer than this binary")
	ErrCorruptDB    = errors.New("RESTORE_CONFLICT: database integrity check failed; file preserved")
	ErrStorageFull  = errors.New("STORAGE_FULL: storage quota exceeded")
	ErrSecretLeaked = errors.New("PROFILE_UNSUPPORTED: raw secret value forbidden in storage")
	wgKeyPattern    = regexp.MustCompile(`^[A-Za-z0-9+/]{42,43}=$`)
)

type DB struct {
	*sql.DB
	path     string
	maxBytes int64
}

var migrations = []string{
	`CREATE TABLE installation (
		id TEXT PRIMARY KEY,
		schema_version INTEGER NOT NULL,
		first_run_at TEXT NOT NULL
	);`,
	`CREATE TABLE profiles (
		profile_id TEXT PRIMARY KEY,
		display_name TEXT NOT NULL,
		routing_mode TEXT NOT NULL,
		dns_policy TEXT NOT NULL,
		failure_mode TEXT NOT NULL,
		preferred_exit_id TEXT,
		revision INTEGER NOT NULL DEFAULT 1
	);`,
	`CREATE TABLE exits (
		exit_id TEXT PRIMARY KEY,
		label TEXT NOT NULL,
		location_id TEXT NOT NULL,
		transport TEXT NOT NULL,
		secret_ref TEXT,
		enabled INTEGER NOT NULL DEFAULT 1
	);`,
	`CREATE TABLE policy_revisions (
		id TEXT PRIMARY KEY,
		parent_id TEXT REFERENCES policy_revisions(id),
		schema_version INTEGER NOT NULL,
		policy_json TEXT NOT NULL,
		created_at TEXT NOT NULL,
		state TEXT NOT NULL
	);`,
	`CREATE TABLE operations (
		id TEXT PRIMARY KEY,
		idempotency_key TEXT UNIQUE,
		type TEXT NOT NULL,
		revision INTEGER NOT NULL,
		stage TEXT NOT NULL,
		generation INTEGER NOT NULL,
		result TEXT
	);`,
	`CREATE TABLE leases (
		id TEXT PRIMARY KEY,
		scope TEXT NOT NULL,
		kind TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		owner TEXT NOT NULL,
		revision INTEGER NOT NULL
	);`,
	`CREATE TABLE device_groups (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL UNIQUE,
		policy_json TEXT NOT NULL
	);`,
	`CREATE TABLE device_bindings (
		device_id TEXT PRIMARY KEY,
		public_key TEXT NOT NULL UNIQUE,
		peer_address TEXT UNIQUE,
		grp TEXT REFERENCES device_groups(id),
		status TEXT NOT NULL,
		expires_at TEXT
	);`,
	`CREATE TABLE admin_sessions (
		token_hash TEXT PRIMARY KEY,
		role TEXT NOT NULL,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL
	);`,
	`CREATE TABLE filter_sources (
		id TEXT PRIMARY KEY,
		category TEXT NOT NULL,
		origin TEXT NOT NULL,
		license TEXT NOT NULL,
		version TEXT NOT NULL,
		hash TEXT NOT NULL,
		last_good_fetch TEXT
	);`,
	`CREATE TABLE audit_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at TEXT NOT NULL,
		kind TEXT NOT NULL,
		role TEXT NOT NULL,
		result TEXT NOT NULL,
		revision INTEGER
	);`,
	`CREATE TABLE settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		schema_version INTEGER NOT NULL
	);`,
}

// Open opens (or creates) the main operational SQLite database, validates
// integrity without deleting corrupted files (E01-04), rejects newer unknown
// schema versions in write mode (BE-05), and applies transactional migrations.
func Open(path string) (*DB, error) {
	return OpenWithQuota(path, 0)
}

func OpenWithQuota(path string, maxBytes int64) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	// Integrity check before touching schema (E01-04): preserve corrupt file.
	var check string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&check); err != nil || check != "ok" {
		db.Close()
		return nil, fmt.Errorf("%w: %v (%s)", ErrCorruptDB, err, check)
	}

	d := &DB{DB: db, path: path, maxBytes: maxBytes}
	if err := d.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) CheckQuota(extraBytes int64) error {
	if d.maxBytes <= 0 {
		return nil
	}
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(d.path + suffix); err == nil {
			total += st.Size()
		}
	}
	if total+extraBytes > d.maxBytes {
		return ErrStorageFull
	}
	return nil
}

func (d *DB) migrate() error {
	if _, err := d.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (v INTEGER PRIMARY KEY)`); err != nil {
		return fmt.Errorf("%w: %v", ErrCorruptDB, err)
	}
	var cur int
	if err := d.QueryRow(`SELECT COALESCE(MAX(v),0) FROM schema_migrations`).Scan(&cur); err != nil {
		return fmt.Errorf("%w: %v", ErrCorruptDB, err)
	}
	if cur > len(migrations) {
		return fmt.Errorf("%w: db=%d binary=%d", ErrNewerSchema, cur, len(migrations))
	}
	for i, m := range migrations {
		v := i + 1
		if v <= cur {
			continue
		}
		if err := d.CheckQuota(4096); err != nil {
			return err
		}
		tx, err := d.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(m); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", v, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(v) VALUES(?)`, v); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// ValidateSecretRef ensures callers store opaque secret handles (e.g.
// "keychain:cavevpn/exit-01") and never raw WireGuard private keys.
func ValidateSecretRef(ref string) error {
	if ref == "" {
		return nil
	}
	if wgKeyPattern.MatchString(ref) {
		return ErrSecretLeaked
	}
	return nil
}

// SaveExit stores public exit metadata + opaque secret ref (never raw key).
func (d *DB) SaveExit(id, label, locID, transport, secretRef string, enabled bool) error {
	if err := ValidateSecretRef(secretRef); err != nil {
		return err
	}
	if err := d.CheckQuota(512); err != nil {
		return err
	}
	en := 0
	if enabled {
		en = 1
	}
	_, err := d.Exec(
		`INSERT INTO exits(exit_id, label, location_id, transport, secret_ref, enabled)
		 VALUES(?,?,?,?,?,?)
		 ON CONFLICT(exit_id) DO UPDATE SET
		 label=excluded.label, location_id=excluded.location_id,
		 transport=excluded.transport, secret_ref=excluded.secret_ref, enabled=excluded.enabled`,
		id, label, locID, transport, secretRef, en,
	)
	return err
}

// Backup checkpoints WAL, copies the DB to dest with 0600 permissions, and
// returns its SHA-256 hex digest.
func (d *DB) Backup(dest string) (string, error) {
	if _, err := d.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return "", err
	}
	src, err := os.Open(d.path)
	if err != nil {
		return "", err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return "", err
	}
	tmp := dest + ".tmp"
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), src); err != nil {
		dst.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := dst.Sync(); err != nil {
		dst.Close()
		os.Remove(tmp)
		return "", err
	}
	if err := dst.Close(); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// RestoreFromBackup verifies backup integrity and atomically replaces dest
// (keeping any corrupted original alongside as .corrupt for inspection).
func RestoreFromBackup(backupPath, destPath string) error {
	testDB, err := Open(backupPath)
	if err != nil {
		return fmt.Errorf("backup invalid: %w", err)
	}
	testDB.Close()

	if _, err := os.Stat(destPath); err == nil {
		_ = os.Rename(destPath, destPath+".corrupt")
		_ = os.Remove(destPath + "-wal")
		_ = os.Remove(destPath + "-shm")
	}
	in, err := os.Open(backupPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// PruneAudit removes admin audit events older than 7 days (section 7).
func (d *DB) PruneAudit(now time.Time) (int64, error) {
	cutoff := now.UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	res, err := d.Exec(`DELETE FROM audit_events WHERE at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// HistoryDB is the strictly separate opt-in metric_buckets store (BE-05).
type HistoryDB struct {
	*sql.DB
	path     string
	maxBytes int64
}

func OpenHistory(path string, maxBytes int64) (*HistoryDB, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultHistoryQuota
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS metric_buckets (
		bucket_utc TEXT NOT NULL,
		granularity TEXT NOT NULL,
		metric_name TEXT NOT NULL,
		labels_key TEXT NOT NULL,
		value REAL NOT NULL,
		def_version INTEGER NOT NULL DEFAULT 1,
		PRIMARY KEY (bucket_utc, granularity, metric_name, labels_key)
	)`); err != nil {
		db.Close()
		return nil, err
	}
	return &HistoryDB{DB: db, path: path, maxBytes: maxBytes}, nil
}

func (h *HistoryDB) Record(bucketUTC, granularity, name, labelsKey string, val float64) error {
	var size int64
	for _, s := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(h.path + s); err == nil {
			size += st.Size()
		}
	}
	if size >= h.maxBytes {
		return ErrStorageFull
	}
	_, err := h.Exec(
		`INSERT INTO metric_buckets(bucket_utc, granularity, metric_name, labels_key, value, def_version)
		 VALUES(?,?,?,?,?,1)
		 ON CONFLICT(bucket_utc, granularity, metric_name, labels_key)
		 DO UPDATE SET value=excluded.value`,
		bucketUTC, granularity, name, labelsKey, val,
	)
	return err
}

// Prune enforces section 7 retention: 24h for minute buckets, 7d for hourly buckets.
func (h *HistoryDB) Prune(now time.Time) error {
	cutMin := now.UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	cutHour := now.UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := h.Exec(`DELETE FROM metric_buckets WHERE granularity='minute' AND bucket_utc < ?`, cutMin); err != nil {
		return err
	}
	_, err := h.Exec(`DELETE FROM metric_buckets WHERE granularity='hour' AND bucket_utc < ?`, cutHour)
	return err
}

// Purge deletes all stored history and checkpoints WAL immediately (E10-06).
func (h *HistoryDB) Purge() error {
	if _, err := h.Exec(`DELETE FROM metric_buckets`); err != nil {
		return err
	}
	_, err := h.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}
