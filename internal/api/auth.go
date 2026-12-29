package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
)

// Password hashing, stronger than the minimum OWASP recommends and still fast
// enough for a small home server.
const (
	argonTime    = 3
	argonMemory  = 64 << 10 // KiB
	argonThreads = 1
	argonKey     = 32
	minPassword  = 12
	maxPassword  = 256
)

// oneHash keeps several sign-in attempts from filling the memory of a small
// machine.
var oneHash = make(chan struct{}, 1)

func argon(password string, salt []byte, t, m uint32, p uint8) []byte {
	oneHash <- struct{}{}
	defer func() {
		debug.FreeOSMemory() // or the machine misses these 64 MiB for minutes
		<-oneHash
	}()
	return argon2.IDKey([]byte(password), salt, t, m, p, argonKey)
}

// HashPassword returns the text that is stored instead of a password.
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k := argon(password, salt, argonTime, argonMemory, argonThreads)
	b := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads, b.EncodeToString(salt), b.EncodeToString(k)), nil
}

// VerifyPassword compares in constant time.
func VerifyPassword(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var v int
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m > 1<<20 || t == 0 || t > 20 || p == 0 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) != argonKey {
		return false
	}
	return subtle.ConstantTimeCompare(argon(password, salt, t, m, p), want) == 1
}

// CheckPassword refuses what is easy to guess. Length counts, special
// characters do not.
func CheckPassword(p string) error {
	switch n := utf8.RuneCountInString(p); {
	case !utf8.ValidString(p) || len(p) > maxPassword:
		return refuse("INVALID_REQUEST", "password")
	case n < minPassword:
		return refuse("INVALID_REQUEST", "password-short")
	}
	seen := map[rune]bool{}
	for _, r := range p {
		seen[r] = true
	}
	if len(seen) < 5 {
		return refuse("INVALID_REQUEST", "password-simple")
	}
	return nil
}

// guard slows guessing down. Everybody comes from this machine, so there is no
// address to tell people apart. After a few failures all wait, longer each
// time. The console is never affected.
//
// Passwords are compared one after the other. Guesses sent at the same moment
// would otherwise all be let in before the first of them has failed.
type guard struct {
	mu     sync.Mutex
	fails  int
	until  time.Time
	inside int // the one being compared, and those waiting for their turn
	turn   sync.Mutex
	now    func() time.Time // nil is the clock of the machine
}

// maxInside is how many may be there at once while nobody has failed, for
// example a second window. A person never waits behind a crowd.
const maxInside = 3

func (g *guard) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// enter waits for its turn, or says how long to stay away. Whoever got in has
// to call leave.
func (g *guard) enter() (away time.Duration) {
	g.mu.Lock()
	away = g.until.Sub(g.clock())
	if away <= 0 && g.inside > 0 && (g.fails > 0 || g.inside >= maxInside) {
		away = time.Second
	}
	if away > 0 {
		g.mu.Unlock()
		return away
	}
	g.inside++
	g.mu.Unlock()

	g.turn.Lock()
	g.mu.Lock()
	away = g.until.Sub(g.clock()) // the one before may have closed the door
	g.mu.Unlock()
	if away > 0 {
		g.leave()
		return away
	}
	return 0
}

func (g *guard) leave() {
	g.mu.Lock()
	g.inside--
	g.mu.Unlock()
	g.turn.Unlock()
}

// result counts what a comparison found, before the next one begins.
func (g *guard) result(ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok {
		g.fails, g.until = 0, time.Time{}
		return
	}
	g.fails++
	if g.fails >= 5 {
		g.until = g.clock().Add(min(15*time.Minute, 15*time.Second<<min(g.fails-5, 10)))
	}
}

// bucket limits how many requests are answered in a second.
type bucket struct {
	mu         sync.Mutex
	per, burst float64
	left       float64
	at         time.Time
}

func (b *bucket) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if b.at.IsZero() {
		b.left = b.burst
	} else {
		b.left = min(b.burst, b.left+now.Sub(b.at).Seconds()*b.per)
	}
	b.at = now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}

func secret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // without randomness nobody can be signed in safely
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// SessionView is what a signed-in screen knows about its session.
type SessionView struct {
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expiresAt"`
	// PasswordUntil is until when critical actions need no new password.
	PasswordUntil time.Time `json:"passwordUntil"`
	// RequestToken is only in the answer to a password or a one-time code.
	RequestToken string `json:"csrfToken,omitempty"`
}

func view(s gatewaystore.Session) SessionView {
	return SessionView{Role: s.Role, ExpiresAt: s.ExpiresAt, PasswordUntil: s.ConfirmedAt.Add(gatewaystore.ReauthWindow)}
}

func (s *Server) cookie(w http.ResponseWriter, token string, life time.Duration) {
	c := &http.Cookie{Name: sessionName, Value: token, Path: "/v1/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(life / time.Second)}
	if token == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// begin starts a session. It has two secrets, because a browser sends the
// cookie to every port of localhost, and another program may listen there. The
// second one is in the answer, which only a page of this port can read, and
// each request has to bring both. Nothing else ever tells it.
//
// What has to happen with it, such as a new password
// that ends all others, goes into the same transaction: no reader may find the
// owner signed out in between.
func (s *Server) begin(c *call, login string, first func(*gatewaystore.Tx) error) (SessionView, error) {
	token, request := secret(), secret()
	var ss gatewaystore.Session
	defer s.Events.Wake()
	err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) {
		if first != nil {
			if err := first(t); err != nil {
				return err
			}
		}
		if c.token != "" { // a new sign-in never keeps an old token alive
			if err := t.EndSession(c.token); err != nil {
				return err
			}
		}
		if ss, err = t.StartSession(token, request, rolesAdmin, login); err != nil {
			return err
		}
		return t.Audit(gatewaystore.Event{Type: "session.started", Role: rolesAdmin, Result: "ok"})
	})
	if err != nil {
		return SessionView{}, err
	}
	s.cookie(c.w, token, gatewaystore.SessionMax)
	v := view(ss)
	v.RequestToken = request
	return v, nil
}

// password checks the administrator's password and counts failures.
func (s *Server) password(c *call, given string) error {
	if away := s.login.enter(); away > 0 {
		c.w.Header().Set("Retry-After", fmt.Sprint(int((away+time.Second-1)/time.Second)))
		return errWait
	}
	defer s.login.leave()
	var a gatewaystore.Admin
	err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) { a, err = t.Admin(); return err })
	if errors.Is(err, gatewaystore.ErrNotFound) {
		return refuse("CONFLICT", "setup-needed")
	}
	if err != nil {
		return err
	}
	ok := len(given) <= maxPassword && VerifyPassword(a.PasswordHash, given)
	s.login.result(ok)
	if !ok {
		_ = s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
			return t.Audit(gatewaystore.Event{Type: "session.refused", Role: "unknown", Result: "PERMISSION_DENIED"})
		})
		return refuse("PERMISSION_DENIED", "password")
	}
	return nil
}

var errWait = refuse("BUSY", "too-many-attempts")

func (s *Server) signIn(c *call) (any, error) {
	var q struct {
		Password string `json:"password"`
	}
	if err := c.into(&q); err != nil {
		return nil, err
	}
	if err := s.password(c, q.Password); err != nil {
		return nil, err
	}
	c.status = http.StatusCreated
	return s.begin(c, c.login, nil)
}

func (s *Server) readSession(c *call) (any, error) {
	if c.session == nil {
		return SessionView{Role: c.role}, nil
	}
	return view(*c.session), nil
}

func (s *Server) signOut(c *call) (any, error) {
	defer s.Events.Wake()
	if c.token != "" {
		if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error { return t.EndSession(c.token) }); err != nil {
			return nil, err
		}
	}
	s.cookie(c.w, "", 0)
	return struct{}{}, nil
}

// again asks for the password before something critical and replaces the
// session token at the same time.
func (s *Server) again(c *call) (any, error) {
	if c.session == nil {
		return SessionView{Role: c.role}, nil
	}
	return s.signIn(c)
}

func (s *Server) changePassword(c *call) (any, error) {
	var q struct {
		Current string `json:"current"`
		Next    string `json:"next"`
	}
	if err := c.into(&q); err != nil {
		return nil, err
	}
	if c.channel != Console {
		if err := s.password(c, q.Current); err != nil {
			return nil, err
		}
	}
	set, err := newPassword(q.Next, "admin.password", c.role)
	if err != nil {
		return nil, err
	}
	if c.channel == Console {
		defer s.Events.Wake()
		return struct{}{}, s.Store.Do(c.Context(), set)
	}
	return s.begin(c, c.login, set)
}

func newPassword(next, event, role string) (func(*gatewaystore.Tx) error, error) {
	if err := CheckPassword(next); err != nil {
		return nil, err
	}
	hash, err := HashPassword(next)
	if err != nil {
		return nil, err
	}
	return func(t *gatewaystore.Tx) error {
		if err := t.SaveAdmin(hash); err != nil { // ends every session
			return err
		}
		return t.Audit(gatewaystore.Event{Type: event, Role: role, Result: "ok"})
	}, nil
}

// SetupLife is how long the code from the console works.
const SetupLife = 15 * time.Minute

// NewCode makes a one-time code that is easy to read and to type.
func NewCode() string {
	const letters = "ABCDEFGHJKMNPQRSTVWXYZ23456789" // nothing that looks like something else
	b := make([]byte, 16)
	for i := range b {
		for {
			var r [1]byte
			if _, err := rand.Read(r[:]); err != nil {
				panic(err)
			}
			if int(r[0]) < 256-256%len(letters) {
				b[i] = letters[int(r[0])%len(letters)]
				break
			}
		}
	}
	return fmt.Sprintf("%s-%s-%s-%s", b[0:4], b[4:8], b[8:12], b[12:16])
}

func tidyCode(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
}

// setup is the first sign-in, or a new password after the console allowed it.
func (s *Server) setup(purpose string) func(*call) (any, error) {
	return func(c *call) (any, error) {
		var q struct {
			Code     string `json:"code"`
			Password string `json:"password"`
			Label    string `json:"label"`
		}
		if err := c.into(&q); err != nil {
			return nil, err
		}
		if err := CheckPassword(q.Password); err != nil {
			return nil, err
		}
		if q.Label != "" && !invite.ValidName(q.Label) {
			return nil, refuse("INVALID_REQUEST", "name")
		}
		if err := s.setupOpen(c.Context(), purpose); err != nil {
			return nil, err
		}
		ok := false
		if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) { ok, err = t.UseCode(purpose, tidyCode(q.Code)); return err }); err != nil {
			return nil, err
		}
		if !ok {
			return nil, refuse("PERMISSION_DENIED", "code")
		}
		set, err := newPassword(q.Password, "admin."+purpose, rolesAdmin)
		if err != nil {
			return nil, err
		}
		s.login.result(true)
		c.status = http.StatusCreated
		v, err := s.begin(c, "", func(t *gatewaystore.Tx) error {
			if err := set(t); err != nil || q.Label == "" {
				return err
			}
			return t.SetLabel(q.Label)
		})
		if err == nil && q.Label != "" {
			s.Events.Publish(TopicIdentity)
		}
		return v, err
	}
}

func (s *Server) setupOpen(ctx context.Context, purpose string) error {
	return s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		_, err := t.Admin()
		exists := err == nil
		if err != nil && !errors.Is(err, gatewaystore.ErrNotFound) {
			return err
		}
		if purpose == "setup" && exists {
			return refuse("CONFLICT", "setup-done")
		}
		return nil
	})
}

// issue makes a code. Only root on the machine itself can ask for one.
func (s *Server) issue(c *call) (any, error) {
	purpose := "setup"
	if s.setupOpen(c.Context(), purpose) != nil {
		purpose = "recovery"
	}
	code := NewCode()
	defer s.Events.Wake()
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		if purpose == "recovery" {
			// Whoever lost control of the account starts with nobody signed in.
			if err := t.EndAllSessions(); err != nil {
				return err
			}
		}
		if err := t.PutCode(purpose, tidyCode(code), SetupLife); err != nil {
			return err
		}
		return t.Audit(gatewaystore.Event{Type: "admin.code", Role: rolesConsole, Result: "ok"})
	}); err != nil {
		return nil, err
	}
	s.login.result(true)
	return map[string]any{"purpose": purpose, "code": code, "minutes": int(SetupLife / time.Minute)}, nil
}
