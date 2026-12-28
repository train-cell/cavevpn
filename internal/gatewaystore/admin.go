package gatewaystore

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"time"
)

// Limits of a session.
const (
	SessionIdle   = 15 * time.Minute
	SessionMax    = 8 * time.Hour
	ReauthWindow  = 5 * time.Minute
	codeTries     = 5
	touchInterval = 30 * time.Second
)

// Admin is the one account of the gateway.
type Admin struct {
	ID           string
	PasswordHash string
}

func (t *Tx) Admin() (Admin, error) {
	var a Admin
	return a, t.one("SELECT id, password_hash FROM admins LIMIT 1", nil, &a.ID, &a.PasswordHash)
}

// SaveAdmin creates the account or changes its password. Every session ends,
// because a new password usually means somebody else may know the old one.
func (t *Tx) SaveAdmin(hash string) error {
	a, err := t.Admin()
	switch {
	case errors.Is(err, ErrNotFound):
		_, err = t.exec("INSERT INTO admins (id, password_hash, created_at, changed_at) VALUES (?, ?, ?, ?)", NewID("ad"), hash, t.now.UnixMilli(), t.now.UnixMilli())
		return err
	case err != nil:
		return err
	}
	if _, err := t.exec("UPDATE admins SET password_hash = ?, changed_at = ? WHERE id = ?", hash, t.now.UnixMilli(), a.ID); err != nil {
		return err
	}
	return t.EndAllSessions()
}

func digest(secret string) []byte { h := sha256.Sum256([]byte(secret)); return h[:] }

// PutCode stores a one-time code. Codes are random, so a plain hash is enough.
func (t *Tx) PutCode(purpose, code string, life time.Duration) error {
	_, err := t.exec(`INSERT INTO one_time_codes (purpose, hash, expires_at, tries_left) VALUES (?, ?, ?, ?)
		ON CONFLICT (purpose) DO UPDATE SET hash = excluded.hash, expires_at = excluded.expires_at, tries_left = excluded.tries_left`,
		purpose, digest(code), t.now.Add(life).UnixMilli(), codeTries)
	return err
}

// CodeWaiting says whether an unused code exists.
func (t *Tx) CodeWaiting(purpose string) (bool, error) {
	var n int
	err := t.one("SELECT count(*) FROM one_time_codes WHERE purpose = ? AND expires_at > ? AND tries_left > 0", []any{purpose, t.now.UnixMilli()}, &n)
	return n > 0, err
}

// UseCode spends a code. A wrong try is counted, so the caller has to commit
// the transaction in both cases.
func (t *Tx) UseCode(purpose, code string) (bool, error) {
	var hash []byte
	var expires int64
	var left int
	err := t.one("SELECT hash, expires_at, tries_left FROM one_time_codes WHERE purpose = ?", []any{purpose}, &hash, &expires, &left)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if left <= 0 || t.now.UnixMilli() >= expires {
		return false, nil
	}
	if subtle.ConstantTimeCompare(hash, digest(code)) != 1 {
		_, err := t.exec("UPDATE one_time_codes SET tries_left = tries_left - 1 WHERE purpose = ?", purpose)
		return false, err
	}
	_, err = t.exec("DELETE FROM one_time_codes WHERE purpose = ?", purpose)
	return true, err
}

// Session is a signed-in administrator. Tokens exist only as hashes.
type Session struct {
	Role        string
	Login       string // the sign-in it belongs to, the same after the password was given again
	CreatedAt   time.Time
	ExpiresAt   time.Time // the earlier of idle and absolute end
	ConfirmedAt time.Time // last time the password was given
	seen, end   time.Time
}

// Fresh reports whether the password was given a short time ago.
func (s Session) Fresh(now time.Time) bool { return now.Sub(s.ConfirmedAt) < ReauthWindow }

// ErrOtherScreen means that a request has the cookie of a session and not its
// request token.
var ErrOtherScreen = errors.New("the request token is not the one of the session")

// StartSession signs a screen in. An empty login begins a new one.
func (t *Tx) StartSession(token, request, role, login string) (Session, error) {
	a, err := t.Admin()
	if err != nil {
		return Session{}, err
	}
	if login == "" {
		login = NewID("lo")
	}
	s := Session{Role: role, Login: login, CreatedAt: t.now, ExpiresAt: t.now.Add(SessionIdle), ConfirmedAt: t.now}
	_, err = t.exec("INSERT INTO admin_sessions (token_hash, csrf_hash, admin_id, role, login, created_at, seen_at, expires_at, confirmed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		digest(token), digest(request), a.ID, role, login, t.now.UnixMilli(), t.now.UnixMilli(), t.now.Add(SessionMax).UnixMilli(), t.now.UnixMilli())
	return s, err
}

// UseSession finds the session that both secrets of a request belong to.
func (t *Tx) UseSession(token, request string) (Session, error) {
	var s Session
	var want []byte
	var created, seen, expires, confirmed int64
	id := digest(token)
	if err := t.one("SELECT role, login, created_at, seen_at, expires_at, confirmed_at, csrf_hash FROM admin_sessions WHERE token_hash = ?", []any{id},
		&s.Role, &s.Login, &created, &seen, &expires, &confirmed, &want); err != nil {
		return s, err
	}
	s.CreatedAt, s.ConfirmedAt = fromMilli(created), fromMilli(confirmed)
	idle := fromMilli(seen).Add(SessionIdle)
	if !t.now.Before(idle) || !t.now.Before(fromMilli(expires)) {
		return s, ErrNotFound // Clean removes the row
	}
	if subtle.ConstantTimeCompare(want, digest(request)) != 1 {
		return Session{}, ErrOtherScreen
	}
	s.seen, s.end = fromMilli(seen), fromMilli(expires)
	s.ExpiresAt = earlier(idle, s.end)
	return s, nil
}

// Touch counts a request as activity of a person. Reading events in the
// background must not keep an abandoned screen signed in.
func (t *Tx) Touch(token string, s *Session) error {
	s.ExpiresAt = earlier(t.now.Add(SessionIdle), s.end)
	if t.now.Sub(s.seen) <= touchInterval {
		return nil
	}
	_, err := t.exec("UPDATE admin_sessions SET seen_at = ? WHERE token_hash = ?", t.now.UnixMilli(), digest(token))
	return err
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// SignedIn reports whether a sign-in still has a session. Its token changes
// each time the password is given again, the sign-in does not.
func (t *Tx) SignedIn(login string) (bool, error) {
	var n int
	err := t.one("SELECT count(*) FROM admin_sessions WHERE login = ? AND seen_at > ? AND expires_at > ?", []any{login, t.now.Add(-SessionIdle).UnixMilli(), t.now.UnixMilli()}, &n)
	return n > 0, err
}

// EndSession signs one screen out.
func (t *Tx) EndSession(token string) error {
	_, err := t.exec("DELETE FROM admin_sessions WHERE token_hash = ?", digest(token))
	return err
}

// EndAllSessions signs everybody out.
func (t *Tx) EndAllSessions() error { _, err := t.exec("DELETE FROM admin_sessions"); return err }
