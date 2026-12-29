package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the driver for the history file

	"github.com/train-cell/cavevpn/internal/speed"
)

const (
	historyFile = "history.db"
	// Quota limits the file. The largest possible history is about a tenth of
	// it, so reaching it means something is wrong with the file.
	quota      = 32 << 20
	page       = 4096
	schema     = 1
	keepMinute = 24 * time.Hour
	keepHour   = 7 * 24 * time.Hour
)

var errNewer = errors.New("history belongs to a newer version")

// store is the history file. It exists only while the person wants history.
//
// The file is written once a minute by one connection, so it uses a plain
// journal that is emptied after every write. There is no write-ahead log that
// could keep a copy of deleted rows.
type store struct {
	path  string
	limit int64
	db    *sql.DB
}

func openStore(folder string, limit int64) (*store, error) {
	s := &store{path: filepath.Join(folder, historyFile), limit: limit}
	if err := s.open(); err != nil {
		if errors.Is(err, errNewer) {
			return nil, err
		}
		// A damaged history is worth less than a working one.
		if err := s.erase(); err != nil {
			return nil, err
		}
		if err := s.open(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *store) open() error {
	// Created here, so that it never exists with wider permissions.
	f, err := os.OpenFile(s.path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return err
	}
	// While it writes, SQLite keeps the old pages in a journal next to the file,
	// at worst all of them. Half for each keeps the promise at every moment.
	most := s.limit / 2 / page
	db, err := sql.Open("sqlite", s.path+fmt.Sprintf("?_pragma=page_size(%d)&_pragma=journal_mode(TRUNCATE)"+
		"&_pragma=synchronous(NORMAL)&_pragma=secure_delete(ON)&_pragma=busy_timeout(1000)"+
		"&_pragma=cache_size(-256)&_pragma=max_page_count(%d)", page, most))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	if err := prepare(db); err != nil {
		db.Close()
		return err
	}
	s.db = db
	return nil
}

func prepare(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > schema {
		return errNewer
	}
	_, err := db.Exec(fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS bucket (
			width INTEGER NOT NULL, start INTEGER NOT NULL, series INTEGER NOT NULL,
			sum REAL NOT NULL, covered REAL NOT NULL, samples INTEGER NOT NULL, hist BLOB,
			PRIMARY KEY (width, start, series)
		) STRICT, WITHOUT ROWID;
		CREATE TABLE IF NOT EXISTS speed (at INTEGER NOT NULL, data BLOB NOT NULL) STRICT;
		PRAGMA user_version = %d;`, schema))
	return err
}

func (s *store) close() {
	if s.db != nil {
		s.db.Close()
		s.db = nil
	}
}

// erase closes and removes the file with everything SQLite may keep next to
// it, and checks that nothing is left.
func (s *store) erase() error {
	s.close()
	return eraseHistory(filepath.Dir(s.path))
}

func eraseHistory(folder string) error {
	var errs []error
	for _, end := range []string{"", "-journal", "-wal", "-shm"} {
		path := filepath.Join(folder, historyFile+end)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// write stores finished minutes and adds them to their hours, removes what is
// too old, and removes what the clock says has not happened yet.
func (s *store) write(ctx context.Context, rows []*row, now time.Time) error {
	err := s.writeOnce(ctx, rows, now, keepMinute)
	// Most likely the quota. Older minutes make room, the hours stay. The pages
	// of deleted rows are used again only by the next transaction.
	for keep := keepMinute / 4; err != nil && ctx.Err() == nil && keep > 5*time.Minute; keep /= 4 {
		if e := s.writeOnce(ctx, nil, now, keep); e != nil {
			return e
		}
		err = s.writeOnce(ctx, rows, now, keep)
	}
	return err
}

func (s *store) writeOnce(ctx context.Context, rows []*row, now time.Time, keep time.Duration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // after a commit this does nothing
	for _, limit := range []struct {
		width int64
		keep  time.Duration
	}{{60, keep}, {3600, keepHour}} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM bucket WHERE width = ? AND (start < ? OR start > ?)",
			limit.width, now.Add(-limit.keep).Unix(), now.Unix()); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM speed WHERE at < ? OR at > ?", now.Add(-keepHour).Unix(), now.Unix()); err != nil {
		return err
	}
	for _, r := range rows {
		for _, width := range []int64{60, 3600} {
			for i := range r.cells {
				if r.cells[i].empty() {
					continue
				}
				if err := upsert(ctx, tx, width, floor(r.start, width), i, &r.cells[i]); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}

func upsert(ctx context.Context, tx *sql.Tx, width, start int64, series int, c *Cell) error {
	key := []any{width, start, Catalog[series].ID}
	merged := Cell{}
	var hist []byte
	err := tx.QueryRowContext(ctx,
		"SELECT sum, covered, samples, hist FROM bucket WHERE width = ? AND start = ? AND series = ?", key...,
	).Scan(&merged.Sum, &merged.Covered, &merged.Samples, &hist)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if merged.Hist, err = unpack(hist); err != nil {
		return err
	}
	merged.absorb(Catalog[series].Metric.Kind, c)
	hist = nil
	if merged.Hist != nil {
		hist = merged.Hist.pack()
	}
	_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO bucket VALUES (?, ?, ?, ?, ?, ?, ?)",
		append(key, merged.Sum, merged.Covered, merged.Samples, hist)...)
	return err
}

// read returns the stored rows of one width since a time, oldest first.
func (s *store) read(ctx context.Context, width int64, since, now time.Time) ([]*row, error) {
	found, err := s.db.QueryContext(ctx,
		`SELECT start, series, sum, covered, samples, hist FROM bucket
		 WHERE width = ? AND start >= ? AND start <= ? ORDER BY start`, width, since.Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer found.Close()
	var rows []*row
	for found.Next() {
		var start int64
		var id uint8
		var c Cell
		var hist []byte
		if err := found.Scan(&start, &id, &c.Sum, &c.Covered, &c.Samples, &hist); err != nil {
			return nil, err
		}
		i, ok := byID[id]
		if !ok {
			continue // a retired series
		}
		if c.Hist, err = unpack(hist); err != nil {
			return nil, err
		}
		if n := len(rows); n == 0 || rows[n-1].start != start {
			rows = append(rows, newRow(start))
		}
		rows[len(rows)-1].cells[i] = c
	}
	return rows, found.Err()
}

// writeSpeed replaces the results of speed tests. There are only a few.
func (s *store) writeSpeed(ctx context.Context, rows []speed.Kept) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // after a commit this does nothing
	if _, err := tx.ExecContext(ctx, "DELETE FROM speed"); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, "INSERT INTO speed VALUES (?, ?)", r.At.Unix(), r.Data); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) readSpeed(ctx context.Context, now time.Time) (rows []speed.Kept, err error) {
	found, err := s.db.QueryContext(ctx, "SELECT at, data FROM speed WHERE at >= ? AND at <= ? ORDER BY at", now.Add(-keepHour).Unix(), now.Unix())
	if err != nil {
		return nil, err
	}
	defer found.Close()
	for found.Next() {
		var at int64
		var k speed.Kept
		if err := found.Scan(&at, &k.Data); err != nil {
			return nil, err
		}
		k.At = time.Unix(at, 0)
		rows = append(rows, k)
	}
	return rows, found.Err()
}

// existing opens the history only when there is one.
func existing(folder string, limit int64) (*store, error) {
	if _, err := os.Stat(filepath.Join(folder, historyFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return openStore(folder, limit)
}
