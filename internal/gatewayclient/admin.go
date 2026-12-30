package gatewayclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	channelLife = 30 * time.Minute
	maxChannels = 4
	maxAnswer   = 1 << 20
	gatewayName = "gateway.cavevpn.internal" // never looked up, the key is what counts
)

// channel is one pinned way to the management interface of the gateway. It
// belongs to one user of this computer. The session cookie and the request
// token stay in here and end with it.
type channel struct {
	owner string
	c     *http.Client
	timer *time.Timer

	mu     sync.Mutex
	cookie *http.Cookie
	csrf   string
	conns  map[net.Conn]bool
	over   bool
}

// held is a connection that the channel closes when it ends.
type held struct {
	net.Conn
	c *channel
}

func (h held) Close() error {
	h.c.mu.Lock()
	delete(h.c.conns, h.Conn)
	h.c.mu.Unlock()
	return h.Conn.Close()
}

func (c *channel) hold(n net.Conn) (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.over {
		_ = n.Close()
		return nil, net.ErrClosed
	}
	c.conns[n] = true
	return held{n, c}, nil
}

type channels struct {
	mu   sync.Mutex
	open map[string]*channel
	work map[string]*work
	dial func(ctx context.Context, target, uid string) (net.Conn, error)
}

func (a *channels) take(id, owner string) *channel {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.open[id]; c != nil && c.owner == owner {
		return c
	}
	return nil
}

func (a *channels) close(id string) {
	a.mu.Lock()
	c := a.open[id]
	delete(a.open, id)
	for name := range a.work {
		if strings.HasPrefix(name, id+" ") {
			delete(a.work, name)
		}
	}
	a.mu.Unlock()
	if c != nil {
		c.end()
	}
}

func (a *channels) closeAll() {
	a.mu.Lock()
	all := a.open
	a.open, a.work = nil, nil
	a.mu.Unlock()
	for _, c := range all {
		c.end()
	}
}

func (c *channel) end() {
	if c.timer != nil {
		c.timer.Stop()
	}
	c.mu.Lock()
	all := c.conns
	c.cookie, c.csrf, c.conns, c.over = nil, "", nil, true
	c.mu.Unlock()
	for n := range all {
		_ = n.Close()
	}
}

var errOtherKey = errors.New("the gateway shows another key")

// pinned accepts exactly one public key. Names, dates and issuers of the
// certificate mean nothing here: the person compared the key.
func pinned(key string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: gatewayName, NextProtos: []string{"http/1.1"}, SessionTicketsDisabled: true,
		InsecureSkipVerify: true, // VerifyConnection below is stricter, and runs for every connection
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || invite.ChannelKey(s.PeerCertificates[0].RawSubjectPublicKeyInfo) != key {
				return errOtherKey
			}
			return nil
		},
	}
}

func (m *Module) openChannel(ctx context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		GatewayID   string  `json:"gatewayId"`
		Fingerprint string  `json:"fingerprint"`
		SSHTarget   *string `json:"sshTarget"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	target := ""
	if q.SSHTarget != nil {
		target = strings.TrimSpace(*q.SSHTarget)
	}
	if target != "" && !validTarget(target) {
		return nil, because("INVALID_REQUEST", "SSH_TARGET")
	}
	b := m.current()
	if b == nil || b.GatewayID != q.GatewayID {
		return nil, agentapi.Fail("NOT_FOUND")
	}
	if !netstate.SameCode(b.Code, q.Fingerprint) {
		return nil, because("PERMISSION_DENIED", "GATEWAY_CODE_DIFFERS")
	}
	owner := c.Caller.UID
	return m.share(ctx, "open "+owner+" "+b.GatewayID+" "+target, 0, func(ctx context.Context) (any, *agentapi.Error) {
		return m.reach(ctx, b, target, owner)
	})
}

// reach opens the channel and makes sure that it ends at the right gateway.
func (m *Module) reach(ctx context.Context, b *binding, target, owner string) (any, *agentapi.Error) {
	key, r, ferr := m.load(ctx, b)
	if ferr != nil {
		return nil, ferr
	}
	clear(key)

	secure := pinned(r.Invite.ChannelKey)
	ch := &channel{owner: owner, conns: map[net.Conn]bool{}}
	t := &http.Transport{
		MaxConnsPerHost: 3, MaxIdleConns: 2, MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second, DisableCompression: true,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			raw, err := m.admin.dial(ctx, target, owner)
			if err != nil {
				return nil, err
			}
			s := tls.Client(raw, secure)
			if err := s.HandshakeContext(ctx); err != nil {
				_ = raw.Close()
				return nil, err
			}
			return ch.hold(s)
		},
	}
	ch.c = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	status, body, err := ch.do(ctx, "GET", "/v1/identity", nil, nil)
	if err != nil {
		ch.end()
		return nil, unreachable(err)
	}
	// The key already proves who answers. This catches a gateway that was set up
	// again with the same key, whose devices are not the ones the person knows.
	if id, _ := body["gatewayId"].(string); status != http.StatusOK || id != b.GatewayID {
		ch.end()
		return nil, because("EXIT_MISMATCH", "GATEWAY_KEY_DIFFERS")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, agentapi.Fail("INTERNAL")
	}
	id := "adm-" + hex.EncodeToString(raw[:])
	m.admin.mu.Lock()
	defer m.admin.mu.Unlock()
	if len(m.admin.open) >= maxChannels {
		ch.end()
		return nil, because("BUSY", "ADMIN_SESSIONS")
	}
	if m.admin.open == nil {
		m.admin.open = map[string]*channel{}
	}
	ch.timer = time.AfterFunc(channelLife, func() { m.admin.close(id) })
	m.admin.open[id] = ch
	return struct {
		SessionID string `json:"sessionId"`
		ExpiresAt string `json:"expiresAt"`
	}{id, m.host.Now().Add(channelLife).UTC().Format(time.RFC3339)}, nil
}

func (m *Module) closeChannel(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		SessionID string `json:"sessionId"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	if m.admin.take(q.SessionID, c.Caller.UID) != nil {
		m.admin.close(q.SessionID)
	}
	return struct{}{}, nil // closing twice is no mistake
}

// calls is everything the app may ask of a gateway. Setting up, recovery,
// restore and backups belong to the machine itself or to its own panel.
var calls = func() map[string][]*regexp.Regexp {
	out := map[string][]*regexp.Regexp{}
	for _, l := range strings.Split(strings.TrimSpace(`
GET identity
GET session
POST session
DELETE session
POST session/password
PUT session/password
GET status
GET capabilities
GET events/next
GET devices
PUT devices/ID
DELETE devices/ID
POST devices/ID/rotate-key
POST devices/ID/revoke
POST enrollments
GET enrollments/ID
POST enrollments/ID/confirm
DELETE enrollments/ID
GET groups
PUT groups/ID
POST groups/ID/reopen
GET profiles
POST profiles/ID/check
GET exits
GET policy
GET filters
POST filters/explain
GET resolvers
POST changes/preview
GET changes/current
GET changes/ID
POST changes/ID/apply
POST changes/ID/confirm
POST changes/ID/rollback
GET metrics/summary
DELETE metrics/history
GET audit
DELETE audit
GET settings
PUT settings`), "\n") {
		method, path, _ := strings.Cut(l, " ")
		out[method] = append(out[method], regexp.MustCompile(`^/v1/`+strings.ReplaceAll(path, "ID", `[a-z0-9-]{1,64}`)+`$`))
	}
	return out
}()

func allowed(method, path string) bool {
	for _, r := range calls[method] {
		if r.MatchString(path) {
			return true
		}
	}
	return false
}

var wishKey = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// answer is what a gateway said, whatever it was.
type answer struct {
	Status int            `json:"status"`
	Body   map[string]any `json:"body"`
}

// readGateway answers gatewayAdmin.read. It is a read for everybody else as well, so
// it never waits for a change of this computer and no change waits for it.
func (m *Module) readGateway(ctx context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		SessionID string          `json:"sessionId"`
		Path      string          `json:"path"`
		Query     json.RawMessage `json:"query"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	return m.see(ctx, q.SessionID, c.Caller.UID, q.Path, q.Query)
}

const news = "/v1/events/next"

func (m *Module) see(ctx context.Context, session, uid, path string, values json.RawMessage) (any, *agentapi.Error) {
	if !allowed(http.MethodGet, path) {
		return nil, because("PERMISSION_DENIED", "ADMIN_CALL")
	}
	v, ok := query(values)
	if !ok {
		return nil, agentapi.Fail("INVALID_REQUEST")
	}
	ch := m.admin.take(session, uid)
	if ch == nil {
		return nil, because("NOT_FOUND", "ADMIN_SESSION_OVER")
	}
	full := path
	if len(v) > 0 {
		full += "?" + v.Encode()
	}
	out, err := m.share(ctx, session+" "+full, 0, func(ctx context.Context) (any, *agentapi.Error) {
		status, body, err := ch.do(ctx, http.MethodGet, full, nil, nil)
		if err != nil {
			return nil, unreachable(err)
		}
		return answer{status, body}, nil
	})
	// The gateway keeps this question open until it has news. To the window that
	// is no delay: nothing has happened yet, and its next question goes on.
	if err == working && path == news {
		return answer{http.StatusOK, map[string]any{"events": []any{}, "last": v.Get("after")}}, nil
	}
	return out, err
}

func (m *Module) request(ctx context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		SessionID string          `json:"sessionId"`
		Method    string          `json:"method"`
		Path      string          `json:"path"`
		Body      json.RawMessage `json:"body"`
		IfMatch   *uint64         `json:"ifMatch"`
		Key       *string         `json:"idempotencyKey"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	defer clear(q.Body) // it may hold a password
	defer clear(c.Payload)
	if q.Method == http.MethodGet {
		return m.see(ctx, q.SessionID, c.Caller.UID, q.Path, q.Body)
	}
	if !allowed(q.Method, q.Path) {
		return nil, because("PERMISSION_DENIED", "ADMIN_CALL")
	}
	if q.Key == nil || !wishKey.MatchString(*q.Key) {
		return nil, because("INVALID_REQUEST", "WISH_KEY_MISSING")
	}
	h := http.Header{"Idempotency-Key": {*q.Key}}
	if q.IfMatch != nil {
		h.Set("If-Match", strconv.FormatUint(*q.IfMatch, 10))
	}
	ch := m.admin.take(q.SessionID, c.Caller.UID)
	if ch == nil {
		return nil, because("NOT_FOUND", "ADMIN_SESSION_OVER")
	}
	body := bytes.Clone(q.Body)
	return m.share(ctx, q.SessionID+" "+*q.Key, mark(body, q.Method, q.Path, h.Get("If-Match")), func(ctx context.Context) (any, *agentapi.Error) {
		defer clear(body)
		status, said, err := ch.do(ctx, q.Method, q.Path, body, h)
		if err != nil {
			return nil, unreachable(err)
		}
		if status == http.StatusOK && q.Method == http.MethodPost {
			m.ownRevoked(q.Path)
		}
		return answer{status, said}, nil
	})
}

// ownRevoked notices that this computer just ended its own access. A gateway
// says nothing to a revoked key, so nobody else could tell later.
func (m *Module) ownRevoked(path string) {
	b := m.current()
	if b == nil || b.Status != active || path != "/v1/devices/"+b.Enrollment+"/revoke" || !m.busy.TryLock() {
		return
	}
	defer m.busy.Unlock()
	b.Status = revoked
	if m.save(b) == nil {
		m.changed()
	}
}

// query turns the body of a read into the part after the question mark.
func query(body json.RawMessage) (url.Values, bool) {
	v := url.Values{}
	if len(body) == 0 {
		return v, true
	}
	var in map[string]any
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if d.Decode(&in) != nil || len(in) > 8 {
		return nil, false
	}
	for k, x := range in {
		switch x := x.(type) {
		case string:
			v.Set(k, x)
		case json.Number:
			v.Set(k, x.String())
		case bool:
			v.Set(k, map[bool]string{true: "1", false: "0"}[x])
		default:
			return nil, false
		}
	}
	return v, true
}

func (c *channel) do(ctx context.Context, method, path string, body []byte, h http.Header) (int, map[string]any, error) {
	r, err := http.NewRequestWithContext(ctx, method, "https://"+gatewayName+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range h {
		r.Header[k] = v
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	c.mu.Lock()
	if c.cookie != nil {
		r.AddCookie(c.cookie)
		r.Header.Set("X-CSRF-Token", c.csrf)
	}
	c.mu.Unlock()
	res, err := c.c.Do(r)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil || len(raw) > maxAnswer {
		return 0, nil, errors.New("the answer is not complete")
	}
	out := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&out) != nil {
			return 0, nil, errors.New("the answer is not readable")
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range res.Cookies() {
		if k.MaxAge < 0 || k.Value == "" {
			c.cookie, c.csrf = nil, ""
		} else {
			c.cookie = &http.Cookie{Name: k.Name, Value: k.Value}
		}
	}
	if s, ok := out["csrfToken"].(string); ok {
		c.csrf = s
		delete(out, "csrfToken")
	}
	return res.StatusCode, out, nil
}

func unreachable(err error) *agentapi.Error {
	var s sshError
	switch {
	case errors.Is(err, errOtherKey):
		return because("EXIT_MISMATCH", "GATEWAY_KEY_DIFFERS")
	case errors.As(err, &s):
		e := because(s.code, s.reason)
		e.Cause = err
		return e
	case errors.Is(err, context.DeadlineExceeded):
		return &agentapi.Error{Code: "TIMEOUT", Params: map[string]any{"reason": "GATEWAY_UNREACHABLE"}, Retryable: true, Cause: err}
	}
	return &agentapi.Error{Code: "AGENT_UNREACHABLE", Params: map[string]any{"reason": "GATEWAY_UNREACHABLE"}, Retryable: true, Cause: err}
}
