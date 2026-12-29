// Package api is the management interface of a gateway.
//
// It never listens on a network. A browser reaches it on localhost, directly
// or through an SSH tunnel. The desktop app uses a TLS channel whose key its
// owner confirmed. The console uses a local socket that only root can open.
// Devices see one other listener, inside the tunnel, that tells each of them
// about itself and nothing else.
package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/enrollment"
	"github.com/train-cell/cavevpn/internal/gatewaymetrics"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Channel is the way a request came in. Each has its own rules.
type Channel string

const (
	Browser Channel = "browser"
	Desktop Channel = "desktop"
	Console Channel = "console"
)

const (
	maxBody      = 64 << 10
	maxRestore   = 4 << 20
	maxRunning   = 32
	requestTime  = 30 * time.Second
	changeTime   = 90 * time.Second
	sessionName  = "cavevpn-session"
	csrfHeader   = "X-CSRF-Token"
	idemHeader   = "Idempotency-Key"
	rolesAdmin   = "admin"
	rolesConsole = "console"
)

// Helper is everything the API asks of the privileged helper.
type Helper interface {
	enrollment.Helper
	changes.Helper
	Probe(ctx context.Context, profile string) (nethelper.Health, error)
	CheckAddress(ctx context.Context, profile string) (nethelper.Health, error)
}

// Server answers requests of all channels.
type Server struct {
	Store   *gatewaystore.Store
	Devices *enrollment.Service
	Changes *changes.Service
	Helper  Helper
	Metrics *gatewaymetrics.Recorder
	Events  *Bus
	Host    netstate.Host
	Version string
	Filters string        // folder with the lists in force, for "why is this blocked"
	Panel   fs.FS         // the admin panel, nil when it is not installed
	Key     crypto.Signer // of the admin channel, for answers inside the tunnel
	Log     *slog.Logger
	// Patience is how long questions wait for the first answer of the network
	// helper, counted from the first question. Without a helper only the first
	// ones are slow. Zero means five seconds.
	Patience time.Duration

	running chan struct{}
	closing chan struct{}
	begun   chan struct{} // closed when there is a policy to talk about
	beginOn sync.Once
	waitOn  sync.Once
	patient time.Time     // nobody waits for it any longer after this
	asked   chan struct{} // somebody waits for it
	conns   []*http.Server
	rate    bucket
	login   guard
	routes  map[Channel]http.Handler
}

// Prepare builds the routing tables. Call it once, before serving.
func (s *Server) Prepare() {
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
	s.running, s.closing = make(chan struct{}, maxRunning), make(chan struct{})
	s.begun, s.asked = make(chan struct{}), make(chan struct{}, 1)
	s.rate = bucket{per: 100, burst: 300}
	s.routes = map[Channel]http.Handler{}
	for _, c := range []Channel{Browser, Desktop, Console} {
		s.routes[c] = s.handler(c)
	}
}

// While a question waits for the helper, it is tried this often.
const retryWait = 250 * time.Millisecond

// errNoPolicy is what a question gets after that. Asking again helps.
var errNoPolicy = refuse("AGENT_UNREACHABLE", "helper")

// Begin ends the waiting. The daemon calls it when the store has a policy.
func (s *Server) Begin() {
	s.beginOn.Do(func() { close(s.begun) })
}

// Asked tells that a question waits for the helper.
func (s *Server) Asked() <-chan struct{} { return s.asked }

// await holds a question that comes right after the first start and tells
// whether asking again makes sense.
func (s *Server) await(ctx context.Context) bool {
	select {
	case <-s.begun:
		return false // the policy was there, so something else is wrong
	default:
	}
	s.waitOn.Do(func() { s.patient = time.Now().Add(cmp.Or(s.Patience, 5*time.Second)) })
	for time.Now().Before(s.patient) {
		select {
		case s.asked <- struct{}{}:
		default:
		}
		select {
		case <-s.begun:
			return true
		case <-time.After(retryWait):
		case <-s.closing:
			return false
		case <-ctx.Done():
			return false
		}
	}
	return false
}

// run answers a question. When only the first word of the helper is missing,
// it waits for it and asks once more. Nothing has happened by then.
func (s *Server) run(c *call, rt route) (any, error) {
	out, err := rt.run(c)
	if nethelper.Code(err) == "AGENT_UNREACHABLE" && s.await(c.Context()) {
		out, err = rt.run(c)
	}
	return out, err
}

// Handler returns the handler of one channel.
func (s *Server) Handler(c Channel) http.Handler { return s.routes[c] }

type openedKey struct{}

// Close ends the open streams, so the listeners can stop.
func (s *Server) Close() { close(s.closing) }

// Listen returns a server for one listener. HTTP/1.1 only: a confirmation has
// to come on a new connection, and there a connection is easy to end. Call it
// before serving, not from several goroutines.
func (s *Server) Listen(c Channel) *http.Server {
	h := &http.Server{
		Handler: s.Handler(c), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			return context.WithValue(ctx, openedKey{}, time.Now())
		},
		ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError), // it would log client addresses
	}
	s.conns = append(s.conns, h)
	return h
}

// renew ends the connections that wait for their next request. The one that
// confirms a change then has to be new.
func (s *Server) renew() {
	for _, h := range s.conns {
		h.SetKeepAlivesEnabled(false)
		h.SetKeepAlivesEnabled(true)
	}
}

// call is one request on its way through a route.
type call struct {
	*http.Request
	client  context.Context // ends when the caller goes away, without a time limit
	w       http.ResponseWriter
	channel Channel
	role    string
	fresh   bool
	login   string
	session *gatewaystore.Session
	token   string
	body    []byte
	status  int
	raw     bool // the route wrote the answer itself
}

func (c *call) opened() time.Time {
	t, _ := c.Context().Value(openedKey{}).(time.Time)
	return t
}

// into reads the body. Unknown fields are an error, so a misspelled option is
// not silently ignored.
func (c *call) into(v any) error {
	d := json.NewDecoder(bytes.NewReader(c.body))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return refuse("INVALID_REQUEST", "body")
	}
	if _, err := d.Token(); err != io.EOF {
		return refuse("INVALID_REQUEST", "body")
	}
	return nil
}

// revision reads If-Match.
func (c *call) revision() (uint64, error) {
	text := strings.Trim(strings.TrimSpace(c.Header.Get("If-Match")), `"`)
	n, err := strconv.ParseUint(text, 10, 63)
	if err != nil {
		return 0, refuse("INVALID_REQUEST", "if-match")
	}
	return n, nil
}

// Who may use a route.
type access int

const (
	open   access = iota // before signing in
	signed               // a session, or the console
	recent               // a session whose password was given a moment ago
	root                 // the console only
)

// What a route does.
type effect int

const (
	reads  effect = iota
	plain         // changes something, repeating it is harmless
	writes        // changes something, needs an idempotency key
	waits         // stays open and is counted apart from ordinary requests
)

type route struct {
	pattern string
	access  access
	effect  effect
	run     func(*call) (any, error)
}

func refuse(code, detail string) error { return nethelper.Refuse(code, detail) }

var (
	idemKey   = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	localHost = regexp.MustCompile(`^localhost(:[0-9]{1,5})?$`)
)

func (s *Server) handler(ch Channel) http.Handler {
	mux := http.NewServeMux()
	for _, r := range s.table() {
		if r.access == root && ch != Console {
			continue
		}
		mux.Handle(r.pattern, s.serve(ch, r))
	}
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, _ *http.Request) { s.fail(w, refuse("NOT_FOUND", "route")) })
	if ch == Browser {
		mux.Handle("/", s.panel())
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { s.fail(w, refuse("NOT_FOUND", "route")) })
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		harden(w.Header())
		if err := origin(ch, r); err != nil {
			s.fail(w, err)
			return
		}
		if !s.rate.take() && ch != Console {
			w.Header().Set("Retry-After", "1")
			s.failWith(w, http.StatusTooManyRequests, refuse("BUSY", "too-many-requests"))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// harden sets headers that belong on every answer.
func harden(h http.Header) {
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), usb=()")
	h.Set("Cache-Control", "no-store")
}

// origin stops requests that another website or another name caused. A page
// elsewhere can make a browser send requests to localhost, and a name that
// resolves to 127.0.0.1 can pretend to be it.
func origin(ch Channel, r *http.Request) error {
	from, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
	switch ch {
	case Browser:
		if !localHost.MatchString(r.Host) {
			return refuse("PERMISSION_DENIED", "host")
		}
		if from != "" && from != "http://"+r.Host {
			return refuse("PERMISSION_DENIED", "origin")
		}
		if site != "" && site != "same-origin" && site != "none" {
			return refuse("PERMISSION_DENIED", "origin")
		}
		if from == "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			return refuse("PERMISSION_DENIED", "origin")
		}
	case Desktop:
		// The app is no browser. Whatever sends these headers is.
		if from != "" || site != "" {
			return refuse("PERMISSION_DENIED", "origin")
		}
	}
	return nil
}

func (s *Server) serve(ch Channel, rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rt.effect != waits {
			select {
			case s.running <- struct{}{}:
				defer func() { <-s.running }()
			default:
				w.Header().Set("Retry-After", "1")
				s.failWith(w, http.StatusTooManyRequests, refuse("BUSY", "too-many-requests"))
				return
			}
		}
		limit := requestTime
		if rt.effect == writes {
			limit = changeTime
		}
		ctx, cancel := context.WithTimeout(r.Context(), limit)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(limit + 5*time.Second))
		c := &call{Request: r.WithContext(ctx), client: r.Context(), w: w, channel: ch, status: http.StatusOK}

		if err := s.admit(c, rt); err != nil {
			s.fail(w, err)
			return
		}
		if err := c.readBody(rt); err != nil {
			s.fail(w, err)
			return
		}
		if rt.effect == writes {
			s.once(c, rt)
			return
		}
		out, err := s.run(c, rt)
		switch {
		case err != nil:
			s.fail(w, err)
		case !c.raw:
			s.answer(w, c.status, out)
		}
	})
}

// admit finds out who is asking and whether that is enough.
func (s *Server) admit(c *call, rt route) error {
	if c.channel == Console {
		c.role, c.fresh = rolesConsole, true
		return nil
	}
	c.role = rolesAdmin
	if k, err := c.Cookie(sessionName); err == nil {
		c.token = k.Value
	}
	if rt.access == open {
		return nil
	}
	if c.token == "" {
		return errSignIn
	}
	var now time.Time
	err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) error {
		ss, err := t.UseSession(c.token, c.Header.Get(csrfHeader))
		if err != nil {
			return err
		}
		// What a screen reads by itself is no sign that somebody is there.
		if rt.effect != waits && c.URL.Query().Get("background") != "1" {
			err = t.Touch(c.token, &ss)
		}
		c.session, now = &ss, t.Now()
		return err
	})
	if errors.Is(err, gatewaystore.ErrOtherScreen) {
		return refuse("PERMISSION_DENIED", "request-token")
	}
	if errors.Is(err, gatewaystore.ErrNotFound) {
		return errSignIn
	}
	if err != nil {
		return err
	}
	c.role, c.login, c.fresh = c.session.Role, c.session.Login, c.session.Fresh(now)
	if rt.access == recent && !c.fresh {
		return refuse("PERMISSION_DENIED", "password-again")
	}
	return nil
}

var errSignIn = nethelper.Refuse("PERMISSION_DENIED", "sign-in")

func (c *call) readBody(rt route) error {
	if c.Method == http.MethodGet || c.Method == http.MethodHead {
		return nil
	}
	size := int64(maxBody)
	if rt.access == root {
		size = maxRestore
	}
	b, err := io.ReadAll(http.MaxBytesReader(c.w, c.Request.Body, size))
	if err != nil {
		return refuse("INVALID_REQUEST", "too-large")
	}
	if len(b) == 0 {
		b = []byte("{}")
	} else if kind, _, err := mime.ParseMediaType(c.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return refuse("INVALID_REQUEST", "content-type")
	}
	c.body = b
	return nil
}

// once runs a change at most one time per key. A repeated request, for example
// after a lost answer, gets the first answer again.
func (s *Server) once(c *call, rt route) {
	key := c.Header.Get(idemHeader)
	if !idemKey.MatchString(key) {
		s.fail(c.w, refuse("INVALID_REQUEST", "idempotency-key"))
		return
	}
	sum := sha256.New()
	for _, part := range []string{c.Method, c.URL.Path, c.Header.Get("If-Match"), string(c.body)} {
		sum.Write([]byte(strconv.Itoa(len(part)) + ":" + part))
	}
	status, saved, done, err := 0, []byte(nil), false, error(nil)
	err = s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) {
		status, saved, done, err = t.Claim(key, sum.Sum(nil))
		return err
	})
	if errors.Is(err, gatewaystore.ErrConflict) {
		err = refuse("CONFLICT", "idempotency-key")
	}
	if err != nil {
		s.fail(c.w, err)
		return
	}
	if done {
		c.w.Header().Set("Idempotent-Replay", "true")
		s.write(c.w, status, saved)
		return
	}
	// The answer is stored even when nobody waits for it any more.
	keep := context.WithoutCancel(c.Context())
	out, err := s.run(c, rt)
	if err != nil {
		// Nothing happened, or the domain already undid it. The same key may be
		// used for another try.
		_ = s.Store.Do(keep, func(t *gatewaystore.Tx) error { return t.Release(key) })
		s.fail(c.w, err)
		return
	}
	b, err := json.Marshal(out)
	if err != nil {
		s.fail(c.w, err)
		return
	}
	if err := s.Store.Do(keep, func(t *gatewaystore.Tx) error { return t.Answer(key, c.status, b) }); err != nil {
		s.Log.Error("an answer was not stored", "err", err)
	}
	s.write(c.w, c.status, b)
}

func (s *Server) answer(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.write(w, status, b)
}

func (s *Server) write(w http.ResponseWriter, status int, b []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// Problem is the error of the shared contract.
type Problem struct {
	SchemaVersion int            `json:"schemaVersion"`
	ReasonCode    string         `json:"reasonCode"`
	SafeParams    map[string]any `json:"safeParams"`
	Retryable     bool           `json:"retryable"`
	NextAction    *string        `json:"nextAction"`
}

var statusOf = map[string]int{
	"INVALID_REQUEST": 422, "PROFILE_UNSUPPORTED": 422, "UPDATE_REJECTED": 422, "PERMISSION_DENIED": 403, "NOT_FOUND": 404,
	"CONFLICT": 409, "STALE_REVISION": 409, "BUSY": 409, "RESTORE_CONFLICT": 409, "EXIT_MISMATCH": 409,
	"NO_SAFE_EXIT": 503, "DNS_UNAVAILABLE": 503, "VERIFIER_UNREACHABLE": 503, "AGENT_UNREACHABLE": 503, "STORAGE_FULL": 503, "TIMEOUT": 503,
	"NOT_IMPLEMENTED": 501, "SCHEMA_UNSUPPORTED": 503, "INTERNAL": 500,
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	code := nethelper.Code(err)
	switch {
	case errors.Is(err, gatewaystore.ErrFull):
		code = "STORAGE_FULL"
	case errors.Is(err, context.DeadlineExceeded):
		code = "TIMEOUT"
	}
	status, ok := statusOf[code]
	if !ok {
		code, status = "INTERNAL", http.StatusInternalServerError
	}
	if err == error(errSignIn) {
		status = http.StatusUnauthorized
	}
	if code == "BUSY" && strings.HasPrefix(nethelper.Detail(err), "too-many-") {
		status = http.StatusTooManyRequests
	}
	if status == 500 {
		s.Log.Error("request failed", "code", code, "detail", nethelper.Detail(err), "err", err)
	}
	s.failWith(w, status, nethelper.Refuse(code, nethelper.Detail(err)))
}

func (s *Server) failWith(w http.ResponseWriter, status int, err error) {
	p := Problem{SchemaVersion: 1, ReasonCode: nethelper.Code(err), SafeParams: map[string]any{}}
	d := nethelper.Detail(err)
	if d != "" {
		p.SafeParams["detail"] = d
	}
	next := map[string]string{"sign-in": "sign-in", "password-again": "give-password", "change-waiting": "finish-change", "same-connection": "try-again"}[d]
	switch p.ReasonCode {
	case "STALE_REVISION":
		next = "reload"
	case "AGENT_UNREACHABLE":
		next = "use-console"
	}
	if next != "" {
		p.NextAction = &next
	}
	p.Retryable = status == 503 || status == 429 || d == "same-connection"
	b, _ := json.Marshal(p)
	s.write(w, status, b)
}
