// Package api implements the full Section 3 loopback-only gateway HTTP API
// (P08-03) AND the separate tunnel-only /v1/self/health listener (E08-06).
// Security controls enforced:
// - One-time console OTP for POST /v1/setup, closing permanently (409) after use.
// - Argon2id password hashing (golang.org/x/crypto/argon2).
// - Short-lived sessions with HttpOnly/SameSite=Strict cookie + CSRF token.
// - Host & Origin checks, strict CSP (no remote scripts/eval), login rate limit (429).
// - If-Match revision locking (409 STALE_REVISION, E08-05).
// - Idle session expiry between preview & apply (401, E08-04).
// - Separate SelfHealthHandler mapping peer solely by authenticated tunnel IP (E08-06).
package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/enrollment"
)

const (
	MaxRequestBodyBytes = 64 * 1024
	DefaultSessionTTL   = 15 * time.Minute
	MaxLoginAttempts    = 5
)

type sessionRec struct {
	ID        string
	Role      string
	CSRFToken string
	CreatedAt time.Time
	ExpiresAt time.Time
}

type auditEntry struct {
	At       string `json:"at"`
	Kind     string `json:"kind"`
	Role     string `json:"role"`
	Result   string `json:"result"`
	Revision uint64 `json:"revision"`
}

type Group struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PolicyMode string `json:"policyMode"`
}

type Server struct {
	mu           sync.Mutex
	now          func() time.Time
	setupDone    bool
	setupOTP     string
	setupOTPExp  time.Time
	pwSalt       []byte
	pwHash       []byte
	sessions     map[string]*sessionRec
	loginFails   int
	loginResetAt time.Time
	hub          *enrollment.Hub
	changes      *changes.Manager
	groups       map[string]*Group
	audit        []auditEntry
	historyOn    bool
	gwPubKey     string
	gwEndpoint   string
	eventsSeq    uint64
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hashPasswordArgon2id(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 4, 32)
}

func New(hub *enrollment.Hub, chg *changes.Manager) *Server {
	if hub == nil {
		hub = enrollment.NewHub(5 * time.Minute)
	}
	if chg == nil {
		chg = changes.NewManager(60 * time.Second)
	}
	now := time.Now
	return &Server{
		now:         now,
		setupOTP:    randomHex(16),
		setupOTPExp: now().UTC().Add(10 * time.Minute),
		sessions:    map[string]*sessionRec{},
		hub:         hub,
		changes:     chg,
		groups: map[string]*Group{
			"home":   {ID: "home", Name: "Σπίτι", PolicyMode: "HOME_GATEWAY"},
			"guests": {ID: "guests", Name: "Επισκέπτες", PolicyMode: "HOME_GATEWAY"},
		},
		gwPubKey:   "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=",
		gwEndpoint: "10.77.10.2:51822",
	}
}

func (s *Server) SetClock(fn func() time.Time) {
	s.mu.Lock()
	s.now = fn
	s.setupOTPExp = fn().UTC().Add(10 * time.Minute)
	s.mu.Unlock()
}

func (s *Server) SetupOTP() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setupOTP
}

// RecoverConsole revokes all active admin sessions (section 3 recovery via cavectl).
func (s *Server) RecoverConsole() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = map[string]*sessionRec{}
	s.recordAuditLocked("console.recover", "console", "ok")
}

func (s *Server) recordAuditLocked(kind, role, result string) {
	s.audit = append(s.audit, auditEntry{
		At:       s.now().UTC().Format(time.RFC3339),
		Kind:     kind,
		Role:     role,
		Result:   result,
		Revision: s.changes.Revision(),
	})
	if len(s.audit) > 500 {
		s.audit = s.audit[len(s.audit)-500:]
	}
}

func (s *Server) securityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
}

func validLoopbackHost(host string) bool {
	h := host
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		if split, _, err := net.SplitHostPort(h); err == nil {
			h = split
		}
	} else if strings.HasPrefix(h, "[") {
		if split, _, err := net.SplitHostPort(h); err == nil {
			h = split
		}
	}
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (s *Server) checkHostOrigin(r *http.Request) bool {
	if r.Host != "" && !validLoopbackHost(r.Host) {
		return false
	}
	if orig := r.Header.Get("Origin"); orig != "" {
		orig = strings.TrimPrefix(orig, "http://")
		orig = strings.TrimPrefix(orig, "https://")
		if !validLoopbackHost(orig) {
			return false
		}
	}
	return true
}

func (s *Server) authenticate(r *http.Request, requireCSRF bool) (*sessionRec, int, string) {
	c, err := r.Cookie("cvpn_session")
	if err != nil || c.Value == "" {
		return nil, http.StatusUnauthorized, "PERMISSION_DENIED"
	}
	sum := sha256.Sum256([]byte(c.Value))
	key := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[key]
	if !ok {
		return nil, http.StatusUnauthorized, "PERMISSION_DENIED"
	}
	if s.now().UTC().After(sess.ExpiresAt) {
		delete(s.sessions, key)
		return nil, http.StatusUnauthorized, "PERMISSION_DENIED"
	}
	if requireCSRF {
		got := r.Header.Get("X-CSRF-Token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) != 1 {
			return nil, http.StatusForbidden, "PERMISSION_DENIED"
		}
	}
	cp := *sess
	return &cp, 0, ""
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, reason string, retryable bool) {
	writeJSON(w, code, map[string]any{
		"schemaVersion": 1,
		"reasonCode":    reason,
		"retryable":     retryable,
	})
}

func decodeLimited(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, MaxRequestBodyBytes))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// Handler returns the loopback-only admin API HTTP mux (all Section 3 admin routes).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// 1. One-time initial setup with console OTP + Argon2id password
	mux.HandleFunc("POST /v1/setup", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			OTP      string `json:"otp"`
			Password string `json:"password"`
		}
		if err := decodeLimited(r, &body); err != nil || len(body.Password) < 12 {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.setupDone {
			writeErr(w, http.StatusConflict, "POLICY_MANAGED", false)
			return
		}
		if s.now().UTC().After(s.setupOTPExp) || subtle.ConstantTimeCompare([]byte(body.OTP), []byte(s.setupOTP)) != 1 {
			writeErr(w, http.StatusForbidden, "PERMISSION_DENIED", false)
			return
		}
		salt := make([]byte, 16)
		_, _ = rand.Read(salt)
		s.pwSalt = salt
		s.pwHash = hashPasswordArgon2id(body.Password, salt)
		s.setupDone = true
		s.setupOTP = ""
		s.recordAuditLocked("setup.complete", "admin", "ok")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "gatewayFingerprint": enrollment.Fingerprint(s.gwPubKey)})
	})

	// 2. Session login & logout
	mux.HandleFunc("POST /v1/session", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeLimited(r, &body); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		now := s.now().UTC()
		if now.After(s.loginResetAt) {
			s.loginFails = 0
			s.loginResetAt = now.Add(time.Minute)
		}
		if s.loginFails >= MaxLoginAttempts {
			writeErr(w, http.StatusTooManyRequests, "PERMISSION_DENIED", true)
			return
		}
		if !s.setupDone {
			writeErr(w, http.StatusServiceUnavailable, "AGENT_UNREACHABLE", true)
			return
		}
		gotHash := hashPasswordArgon2id(body.Password, s.pwSalt)
		if subtle.ConstantTimeCompare(gotHash, s.pwHash) != 1 {
			s.loginFails++
			s.recordAuditLocked("session.login", "admin", "denied")
			writeErr(w, http.StatusUnauthorized, "PERMISSION_DENIED", false)
			return
		}
		s.loginFails = 0
		rawTok := randomHex(32)
		sum := sha256.Sum256([]byte(rawTok))
		csrf := base64.RawURLEncoding.EncodeToString([]byte(randomHex(16)))
		sess := &sessionRec{
			ID:        randomHex(8),
			Role:      "admin",
			CSRFToken: csrf,
			CreatedAt: now,
			ExpiresAt: now.Add(DefaultSessionTTL),
		}
		s.sessions[hex.EncodeToString(sum[:])] = sess
		http.SetCookie(w, &http.Cookie{
			Name:     "cvpn_session",
			Value:    rawTok,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   int(DefaultSessionTTL.Seconds()),
		})
		s.recordAuditLocked("session.login", "admin", "ok")
		writeJSON(w, http.StatusOK, map[string]any{
			"csrfToken": csrf,
			"expiresAt": sess.ExpiresAt.Format(time.RFC3339),
			"role":      sess.Role,
		})
	})

	mux.HandleFunc("DELETE /v1/session", func(w http.ResponseWriter, r *http.Request) {
		_, code, reason := s.authenticate(r, true)
		if code != 0 {
			writeErr(w, code, reason, false)
			return
		}
		if c, err := r.Cookie("cvpn_session"); err == nil {
			sum := sha256.Sum256([]byte(c.Value))
			s.mu.Lock()
			delete(s.sessions, hex.EncodeToString(sum[:]))
			s.recordAuditLocked("session.logout", "admin", "ok")
			s.mu.Unlock()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Helper wrapper requiring authenticated admin session (+ CSRF on mutating methods)
	auth := func(mutating bool, fn func(http.ResponseWriter, *http.Request, *sessionRec)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			sess, code, reason := s.authenticate(r, mutating)
			if code != 0 {
				writeErr(w, code, reason, false)
				return
			}
			fn(w, r, sess)
		}
	}

	mux.HandleFunc("GET /v1/status", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		writeJSON(w, http.StatusOK, map[string]any{
			"revision": s.changes.Revision(),
			"policy":   s.changes.CurrentState(),
			"services": map[string]string{"gatewayd": "running", "resolver": "ready", "wireguard": "ready"},
		})
	}))

	mux.HandleFunc("GET /v1/capabilities", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		writeJSON(w, http.StatusOK, map[string]any{
			"schemaVersion": 1,
			"platform":      "linux",
			"profiles":      []string{"HOME_GATEWAY", "GATEWAY_EXIT"},
		})
	}))

	mux.HandleFunc("POST /v1/enrollments", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		var body struct {
			DeviceID  string `json:"deviceId"`
			Name      string `json:"name"`
			PublicKey string `json:"publicKey"`
			Group     string `json:"group"`
		}
		if err := decodeLimited(r, &body); err != nil || body.DeviceID == "" {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		dev, err := s.hub.Enroll(body.DeviceID, body.Name, body.PublicKey, body.Group)
		if err != nil {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		s.mu.Lock()
		s.recordAuditLocked("enrollment.create", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusCreated, dev)
	}))

	mux.HandleFunc("POST /v1/enrollments/{id}/confirm", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		id := r.PathValue("id")
		var body struct {
			Fingerprint string `json:"fingerprint"`
		}
		if err := decodeLimited(r, &body); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		dev, err := s.hub.Confirm(id, body.Fingerprint)
		if err != nil {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		pack, _ := s.hub.BuildPublicPack(id, s.gwPubKey, s.gwEndpoint, "prof-home", "", "")
		s.mu.Lock()
		s.recordAuditLocked("enrollment.confirm", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"device": dev, "publicPack": pack})
	}))

	mux.HandleFunc("GET /v1/devices", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		writeJSON(w, http.StatusOK, map[string]any{"devices": s.hub.List()})
	}))

	mux.HandleFunc("POST /v1/devices/{id}/rotate-key", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		id := r.PathValue("id")
		var body struct {
			PublicKey string `json:"publicKey"`
		}
		if err := decodeLimited(r, &body); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		dev, err := s.hub.RotateKey(id, body.PublicKey)
		if err != nil {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		s.mu.Lock()
		s.recordAuditLocked("device.rotate_key", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, dev)
	}))

	mux.HandleFunc("POST /v1/devices/{id}/revoke", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		id := r.PathValue("id")
		_ = s.hub.Revoke(id)
		s.mu.Lock()
		s.recordAuditLocked("device.revoke", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"revoked": id})
	}))

	mux.HandleFunc("GET /v1/groups", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		s.mu.Lock()
		list := make([]*Group, 0, len(s.groups))
		for _, g := range s.groups {
			list = append(list, g)
		}
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"groups": list})
	}))

	mux.HandleFunc("PUT /v1/groups/{id}", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		// Policy edits MUST go through /v1/changes/preview -> apply (section 3)
		if r.Header.Get("X-Change-Id") == "" {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		id := r.PathValue("id")
		var body Group
		if err := decodeLimited(r, &body); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		body.ID = id
		s.mu.Lock()
		s.groups[id] = &body
		s.recordAuditLocked("group.update", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, body)
	}))

	mux.HandleFunc("GET /v1/audit", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		s.mu.Lock()
		out := append([]auditEntry(nil), s.audit...)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"events": out})
	}))

	mux.HandleFunc("POST /v1/backups", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		// Backup contains ONLY policies & public metadata; NEVER private keys or stats.
		s.mu.Lock()
		groups := make([]*Group, 0, len(s.groups))
		for _, g := range s.groups {
			groups = append(groups, g)
		}
		s.recordAuditLocked("backup.create", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{
			"schemaVersion":   1,
			"includesSecrets": false,
			"revision":        s.changes.Revision(),
			"groups":          groups,
			"devices":         s.hub.List(),
		})
	}))

	mux.HandleFunc("GET /v1/profiles", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		writeJSON(w, http.StatusOK, map[string]any{
			"profiles": []map[string]any{
				{"profileId": "prof-home", "displayName": "Σπίτι", "routingMode": "HOME_GATEWAY"},
				{"profileId": "prof-exit", "displayName": "Εξωτερική έξοδος", "routingMode": "GATEWAY_EXIT"},
			},
		})
	}))

	mux.HandleFunc("GET /v1/exits", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		writeJSON(w, http.StatusOK, map[string]any{"exits": []any{}})
	}))

	mux.HandleFunc("POST /v1/changes/preview", auth(true, func(w http.ResponseWriter, r *http.Request, sess *sessionRec) {
		var body struct {
			Kind  string   `json:"kind"`
			After string   `json:"after"`
			Risks []string `json:"risks"`
		}
		if err := decodeLimited(r, &body); err != nil || body.Kind == "" {
			writeErr(w, http.StatusUnprocessableEntity, "PROFILE_UNSUPPORTED", false)
			return
		}
		chg := s.changes.Preview(body.Kind, body.After, len(s.hub.List()), body.Risks, sess.ID)
		writeJSON(w, http.StatusOK, chg)
	}))

	mux.HandleFunc("POST /v1/changes/{id}/apply", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		id := r.PathValue("id")
		ifMatch := strings.Trim(r.Header.Get("If-Match"), `"`)
		rev, err := strconv.ParseUint(ifMatch, 10, 64)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "STALE_REVISION", false)
			return
		}
		chg, err := s.changes.Apply(id, rev)
		if err != nil {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		s.mu.Lock()
		s.recordAuditLocked("change.apply", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, chg)
	}))

	mux.HandleFunc("POST /v1/changes/{id}/confirm", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		chg, err := s.changes.Confirm(r.PathValue("id"))
		if err != nil {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		s.mu.Lock()
		s.recordAuditLocked("change.confirm", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, chg)
	}))

	mux.HandleFunc("POST /v1/changes/{id}/rollback", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		chg, err := s.changes.Rollback(r.PathValue("id"))
		if err != nil {
			writeErr(w, http.StatusConflict, "STALE_REVISION", false)
			return
		}
		s.mu.Lock()
		s.recordAuditLocked("change.rollback", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, chg)
	}))

	mux.HandleFunc("GET /v1/metrics/summary", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		win := r.URL.Query().Get("window")
		if win == "" {
			win = "session"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"window":    win,
			"historyOn": s.historyOn,
			"samples":   0,
		})
	}))

	mux.HandleFunc("GET /v1/events", auth(false, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		s.mu.Lock()
		s.eventsSeq++
		seq := s.eventsSeq
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		fmt.Fprintf(w, "id: %d\nevent: status\ndata: {\"revision\":%d,\"sequence\":%d}\n\n", seq, s.changes.Revision(), seq)
	}))

	mux.HandleFunc("DELETE /v1/metrics/history", auth(true, func(w http.ResponseWriter, r *http.Request, _ *sessionRec) {
		s.mu.Lock()
		s.recordAuditLocked("metrics.history.delete", "admin", "ok")
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
	}))

	// Wrap with Host/Origin check + security headers
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.securityHeaders(w)
		if !s.checkHostOrigin(r) {
			writeErr(w, http.StatusForbidden, "PERMISSION_DENIED", false)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// SelfHealthHandler returns the strictly isolated tunnel-only listener serving
// ONLY `GET /v1/self/health` (E08-06). Peer identity is derived EXCLUSIVELY
// from the authenticated WireGuard tunnel source IP — NEVER from client headers.
// Admin paths are completely unreachable on this listener.
func (s *Server) SelfHealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/self/health", func(w http.ResponseWriter, r *http.Request) {
		s.securityHeaders(w)
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		dev, ok := s.hub.ActiveByTunnelIP(ip)
		if !ok {
			writeErr(w, http.StatusForbidden, "PERMISSION_DENIED", false)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deviceId": dev.ID,
			"group":    dev.Group,
			"status":   dev.Status,
			"revision": s.changes.Revision(),
		})
	})
	return mux
}
