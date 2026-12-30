// Package gatewayclient lets this computer join a home gateway and manage it.
//
// It serves gateway.* and gatewayAdmin.*, and it tells the engine how to reach
// a joined gateway. The private key never leaves the secret store, the
// invitation is public, and nothing is trusted that a person did not compare.
package gatewayclient

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	stateFile    = "gateway.json"
	inviteFormat = "gateway-invite"
	keyKind      = "gateway-key"
	recordKind   = "gateway-record"
)

// Module implements agentapi.Module and agentapi.TunnelSource.
type Module struct {
	secrets agentapi.SecretStore
	host    agentapi.Host

	busy sync.Mutex // one change of the membership at a time
	mu   sync.Mutex
	b    *binding

	up        bool // the system's tunnel to the gateway stands
	following bool
	heard     time.Duration // when the gateway last answered, on the monotonic clock
	wake      chan struct{}

	admin channels
	run   context.Context
	stop  context.CancelFunc
	jobs  sync.WaitGroup

	// Tests replace these.
	patience time.Duration
	knock    func(ctx context.Context, private []byte, i invite.Invite, first int, code string) (invite.Answer, int, error)
	through  func(ctx context.Context, i invite.Invite) (invite.Answer, error)
}

var (
	_ agentapi.Module       = (*Module)(nil)
	_ agentapi.TunnelSource = (*Module)(nil)
	_ agentapi.Observer     = (*Module)(nil)
)

// New prepares the module. It needs no network and no gateway.
func New(secrets agentapi.SecretStore) *Module {
	m := &Module{secrets: secrets, knock: knock, through: through, wake: make(chan struct{}, 1), heard: never, patience: patience}
	m.admin.dial = dialGateway
	return m
}

// binding is what is stored on disk about the gateway. It names no address of
// the house and holds no key: those are in the secret store.
type binding struct {
	SchemaVersion int       `json:"schemaVersion"`
	GatewayID     string    `json:"gatewayId"`
	Enrollment    string    `json:"enrollmentId"`
	Label         string    `json:"label"`
	Code          string    `json:"code"`
	Status        string    `json:"status"`
	PublicKey     string    `json:"publicKey"`
	Addresses     []string  `json:"addresses"`
	ExpiresAt     time.Time `json:"expiresAt,omitzero"`    // of the invitation
	AccessEndsAt  time.Time `json:"accessEndsAt,omitzero"` // when this computer is a guest
	Group         string    `json:"group"`
	Mode          string    `json:"mode"` // the path the gateway gives this computer
	Endpoint      int       `json:"endpoint"`
	KeyRef        string    `json:"keyRef"`
	RecordRef     string    `json:"recordRef"`
}

// record is the private rest.
type record struct {
	Invite   invite.Invite `json:"invite"`
	Expected []netip.Addr  `json:"expected"`
}

const (
	pending = "pending"
	active  = "active"
	revoked = "revoked"
	expired = "expired"
)

func because(code, reason string) *agentapi.Error {
	return &agentapi.Error{Code: code, Params: map[string]any{"reason": reason}}
}

func again(e *agentapi.Error) *agentapi.Error { e.Retryable = true; return e }

// Name is also the name of the module's folder.
func (m *Module) Name() string { return "gateway" }

// Handlers lists the commands of this module.
func (m *Module) Handlers() map[string]agentapi.Handler {
	return map[string]agentapi.Handler{
		"gateway.inspect": m.inspect, "gateway.enroll": m.enroll, "gateway.confirm": m.confirm, "gateway.leave": m.leave,
		"gatewayAdmin.open": m.openChannel, "gatewayAdmin.close": m.closeChannel, "gatewayAdmin.request": m.request, "gatewayAdmin.read": m.readGateway,
	}
}

// Start reads the stored membership.
func (m *Module) Start(ctx context.Context, h agentapi.Host) error {
	m.host = h
	m.run, m.stop = context.WithCancel(ctx)
	b, err := os.ReadFile(m.path())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("the stored gateway cannot be read")
	}
	var s binding
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&s) != nil || s.SchemaVersion != 1 || s.GatewayID == "" {
		return errors.New("the stored gateway is damaged")
	}
	m.b = &s
	return nil
}

// Stop ends every admin channel.
func (m *Module) Stop() error {
	if m.stop != nil {
		m.stop()
	}
	m.admin.closeAll()
	m.jobs.Wait()
	return nil
}

func (m *Module) path() string { return filepath.Join(m.host.DataDir(), stateFile) }

// save writes the membership in one step. Half a file never replaces a whole
// one, and a power cut leaves the old or the new version.
func (m *Module) save(b *binding) error {
	if b == nil {
		err := os.Remove(m.path())
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err == nil {
			m.set(nil)
		}
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(m.host.DataDir(), stateFile+".*") // readable by its owner only
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(f.Name(), m.path())
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	m.set(b)
	return nil
}

func (m *Module) set(b *binding) {
	m.mu.Lock()
	m.b = b
	m.mu.Unlock()
}

// current returns a copy. An invitation and a guest whose time ran out ended by
// themselves.
func (m *Module) current() *binding {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.b == nil {
		return nil
	}
	b := *m.b
	now := m.host.Now()
	if b.Status == pending && !now.Before(b.ExpiresAt) || b.Status == active && !b.AccessEndsAt.IsZero() && !now.Before(b.AccessEndsAt) {
		b.Status = expired
	}
	return &b
}

func (b *binding) view() contracts.GatewayBinding {
	v := contracts.GatewayBinding{
		GatewayID: b.GatewayID, Label: b.Label, Status: b.Status, GatewayFingerprint: b.Code,
		DevicePublicKey: b.PublicKey, DeviceFingerprint: netstate.KeyCode(b.PublicKey), PeerAddresses: b.Addresses,
	}
	end := b.AccessEndsAt
	if end.IsZero() && (b.Status == pending || b.Status == expired) {
		end = b.ExpiresAt
	}
	if !end.IsZero() {
		s := end.UTC().Format(time.RFC3339)
		v.ExpiresAt = &s
	}
	if b.Group != "" {
		v.Group = &b.Group
	}
	return v
}

func read(c agentapi.Call, into any) *agentapi.Error {
	d := json.NewDecoder(bytes.NewReader(c.Payload))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil {
		return agentapi.Fail("INVALID_REQUEST")
	}
	return nil
}

// invitation reads pasted text or a file the app opened before.
func (m *Module) invitation(text string, consume bool) (invite.Invite, *agentapi.Error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "cavevpn-invite:") {
		if len(text) > 128 || strings.ContainsAny(text, " \t\r\n") {
			return invite.Invite{}, because("INVALID_REQUEST", "INVITE_UNREADABLE")
		}
		b, err := m.host.Draft(text, inviteFormat, consume)
		if err != nil {
			return invite.Invite{}, err
		}
		text = string(b)
	}
	i, err := invite.Parse(text)
	if err != nil {
		return i, because("INVALID_REQUEST", "INVITE_UNREADABLE")
	}
	if !m.host.Now().Before(i.ExpiresAt) {
		return i, because("CONFLICT", "INVITE_EXPIRED")
	}
	return i, nil
}

type offer struct {
	GatewayID          string `json:"gatewayId"`
	Label              string `json:"label"`
	GatewayFingerprint string `json:"gatewayFingerprint"`
	ExpiresAt          string `json:"expiresAt"`
}

type inspected struct {
	Binding *contracts.GatewayBinding `json:"binding"`
	Offer   *offer                    `json:"offer"`
}

func (m *Module) inspect(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		Invite *string `json:"invite"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	var out inspected
	if b := m.current(); b != nil {
		v := b.view()
		out.Binding = &v
	}
	if q.Invite != nil {
		i, err := m.invitation(*q.Invite, false)
		if err != nil {
			return nil, err
		}
		out.Offer = &offer{i.GatewayID, i.Label, i.Code(), i.ExpiresAt.UTC().Format(time.RFC3339)}
	}
	return out, nil
}

func (m *Module) one() (func(), *agentapi.Error) {
	if !m.busy.TryLock() {
		return nil, again(because("BUSY", "GATEWAY_BUSY"))
	}
	return m.busy.Unlock, nil
}

func (m *Module) secretError(err error) *agentapi.Error {
	if m.secrets.State() != "ready" {
		return &agentapi.Error{Code: "PERMISSION_DENIED", Params: map[string]any{"reason": "SECRET_STORE_LOCKED"}, Retryable: true, Cause: err}
	}
	return &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": "SECRET_NOT_SAVED"}, Cause: err}
}

// forget removes secrets nobody refers to any more.
func (m *Module) forget(refs ...string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(m.run), 5*time.Second)
	defer cancel()
	for _, r := range refs {
		if r != "" {
			_ = m.secrets.Delete(ctx, r)
		}
	}
}

func (m *Module) putRecord(ctx context.Context, r record) (string, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return m.secrets.Put(ctx, recordKind, raw)
}

func (m *Module) enroll(ctx context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		Invite string `json:"invite"`
		Label  string `json:"label"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	q.Label = strings.TrimSpace(q.Label)
	if !invite.ValidName(q.Label) {
		return nil, &agentapi.Error{Code: "INVALID_REQUEST", Params: map[string]any{"field": "label"}}
	}
	done, busy := m.one()
	if busy != nil {
		return nil, busy
	}
	defer done()
	i, ferr := m.invitation(q.Invite, false)
	if ferr != nil {
		return nil, ferr
	}
	old := m.current()
	if old != nil && old.Status == active {
		return nil, because("CONFLICT", "GATEWAY_JOINED")
	}
	if old != nil && old.Status == pending && old.Enrollment == i.EnrollmentID {
		return old.view(), nil // asked twice, for example after a lost answer
	}

	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, agentapi.Fail("INTERNAL")
	}
	private := k.Bytes()
	defer clear(private)
	b := &binding{
		SchemaVersion: 1, GatewayID: i.GatewayID, Enrollment: i.EnrollmentID, Label: q.Label, Code: i.Code(), Status: pending,
		PublicKey: base64.StdEncoding.EncodeToString(k.PublicKey().Bytes()), ExpiresAt: i.ExpiresAt, Group: i.Group,
	}
	for _, a := range i.Addresses {
		b.Addresses = append(b.Addresses, a.String())
	}
	if b.KeyRef, err = m.secrets.Put(ctx, keyKind, private); err != nil {
		return nil, m.secretError(err)
	}
	if b.RecordRef, err = m.putRecord(ctx, record{Invite: i}); err != nil {
		m.forget(b.KeyRef)
		return nil, m.secretError(err)
	}
	if err := m.save(b); err != nil {
		m.forget(b.KeyRef, b.RecordRef)
		return nil, &agentapi.Error{Code: "INTERNAL", Cause: err}
	}
	if old != nil {
		m.forget(old.KeyRef, old.RecordRef)
	}
	_, _ = m.invitation(q.Invite, true) // the file has done its work
	m.changed()
	return b.view(), nil
}

// changed tells every window that what they show about the gateway is old.
func (m *Module) changed() { m.host.Publish("exits.changed", struct{}{}) }

// load reads the private part of the membership.
func (m *Module) load(ctx context.Context, b *binding) (key []byte, r record, e *agentapi.Error) {
	raw, err := m.secrets.Get(ctx, b.RecordRef)
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	if err == nil {
		key, err = m.secrets.Get(ctx, b.KeyRef)
	}
	if err == nil && (len(key) != 32 || r.Invite.Code() != b.Code) {
		err = errors.New("the stored secrets do not belong together")
	}
	if err != nil {
		if m.secrets.State() != "ready" {
			return nil, r, m.secretError(err)
		}
		return nil, r, because("INTERNAL", "SECRET_MISSING")
	}
	return key, r, nil
}

const confirmTime = 12 * time.Second

func (m *Module) confirm(ctx context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		GatewayID          string `json:"gatewayId"`
		GatewayFingerprint string `json:"gatewayFingerprint"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	done, busy := m.one()
	if busy != nil {
		return nil, busy
	}
	defer done()
	b := m.current()
	switch {
	case b == nil || b.GatewayID != q.GatewayID:
		return nil, agentapi.Fail("NOT_FOUND")
	case !netstate.SameCode(b.Code, q.GatewayFingerprint):
		return nil, because("PERMISSION_DENIED", "GATEWAY_CODE_DIFFERS")
	case b.Status == active:
		return b.view(), nil
	case b.Status != pending:
		return nil, because("CONFLICT", "INVITE_EXPIRED")
	}
	// The question leaves outside any tunnel of the system. A strict guard would
	// swallow it, and it gets no hole for this. Between two connections nobody
	// knows yet which guard comes next.
	switch s := m.host.Snapshot(); s.State {
	case "CONNECTING", "CHECKING", "DISCONNECTING", "RECOVERING":
		return nil, again(because("CONFLICT", "GATEWAY_GUARD_ACTIVE"))
	default:
		if guarded(s) {
			return nil, again(because("CONFLICT", "GATEWAY_GUARD_ACTIVE"))
		}
	}
	key, r, ferr := m.load(ctx, b)
	if ferr != nil {
		return nil, ferr
	}
	defer clear(key)
	ctx, cancel := context.WithTimeout(ctx, confirmTime)
	defer cancel()
	a, at, err := m.knock(ctx, key, r.Invite, b.Endpoint, b.Code)
	if err != nil {
		return nil, &agentapi.Error{Code: "TIMEOUT", Params: map[string]any{"reason": "GATEWAY_SILENT"}, Retryable: true, Cause: err}
	}
	if a.ReasonCode != "" {
		if a.Detail == "code-differs" {
			return nil, because("PERMISSION_DENIED", "GATEWAY_CODE_DIFFERS")
		}
		return nil, because("CONFLICT", "GATEWAY_REFUSED")
	}
	if a.Status != active {
		return nil, again(because("CONFLICT", "GATEWAY_REFUSED"))
	}
	b.Endpoint = at
	if err := m.learn(ctx, b, r, a); err != nil {
		return nil, err
	}
	m.changed()
	return b.view(), nil
}

// learn stores what the gateway said about this computer.
func (m *Module) learn(ctx context.Context, b *binding, r record, a invite.Answer) *agentapi.Error {
	n := *b
	n.Status, n.Group, n.Mode, n.AccessEndsAt = a.Status, a.Group, string(a.Mode), accessEnd(a)
	stale := ""
	if !same(r.Expected, a.Expected) {
		r.Expected = a.Expected
		ref, err := m.putRecord(ctx, r)
		if err != nil {
			return m.secretError(err)
		}
		stale, n.RecordRef = b.RecordRef, ref
	}
	if err := m.save(&n); err != nil {
		if stale != "" {
			m.forget(n.RecordRef)
		}
		return &agentapi.Error{Code: "INTERNAL", Cause: err}
	}
	m.forget(stale)
	*b = n
	return nil
}

// accessEnd is when the gateway stops to serve this computer, or never.
func accessEnd(a invite.Answer) time.Time {
	if a.Status != active || a.ExpiresAt == nil {
		return time.Time{}
	}
	return a.ExpiresAt.UTC()
}

func same(a, b []netip.Addr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func gatewayRoute(mode string) bool {
	return mode == string(netstate.ModeHome) || mode == string(netstate.ModeExit)
}

func (m *Module) leave(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q struct {
		GatewayID string `json:"gatewayId"`
	}
	if err := read(c, &q); err != nil {
		return nil, err
	}
	done, busy := m.one()
	if busy != nil {
		return nil, busy
	}
	defer done()
	b := m.current()
	if b == nil || b.GatewayID != q.GatewayID {
		return nil, agentapi.Fail("NOT_FOUND")
	}
	s := m.host.Snapshot()
	if gatewayRoute(s.Desired) {
		return nil, because("CONFLICT", "GATEWAY_IN_USE") // disconnect first, so nothing changes path by surprise
	}
	if err := m.save(nil); err != nil {
		return nil, &agentapi.Error{Code: "INTERNAL", Cause: err}
	}
	m.admin.closeAll()
	m.forget(b.KeyRef, b.RecordRef)
	m.changed()
	return struct {
		Revision int64 `json:"revision"`
	}{s.Revision}, nil
}

const (
	deviceMTU = 1420
	keepalive = 25 * time.Second
	refresh   = 1500 * time.Millisecond
	every     = 20 * time.Second // how long a change of path may stay unnoticed
	never     = -time.Hour
)

// Tunnel tells the engine how to reach the gateway for one route.
func (m *Module) Tunnel(ctx context.Context, gatewayID, mode string) (agentapi.TunnelSpec, *agentapi.Error) {
	none := agentapi.TunnelSpec{}
	b := m.current()
	switch {
	case !gatewayRoute(mode):
		return none, agentapi.Fail("INVALID_REQUEST")
	case b == nil || b.GatewayID != gatewayID:
		return none, agentapi.Fail("NOT_FOUND")
	case b.Status == pending:
		return none, because("PROFILE_UNSUPPORTED", "GATEWAY_PENDING")
	case b.Status != active:
		return none, because("PROFILE_UNSUPPORTED", "GATEWAY_ENDED")
	}
	key, r, err := m.load(ctx, b)
	if err != nil {
		return none, err
	}
	defer clear(key)
	if b.Mode != mode && m.busy.TryLock() {
		// The owner of the gateway may have moved this computer since. Asking is
		// better than refusing for an old reason, unless the answer is new.
		m.refresh(ctx, b, r, key)
		m.busy.Unlock()
		if _, n, err := m.load(ctx, b); err == nil {
			r = n
		}
	}
	if b.Mode != mode {
		// Nobody is told that traffic leaves through the exit while the gateway
		// sends it out at home, or the other way round.
		return none, because("PROFILE_UNSUPPORTED", "GATEWAY_OTHER_ROUTE")
	}
	server, derr := base64.StdEncoding.DecodeString(r.Invite.GatewayKey)
	if derr != nil {
		return none, agentapi.Fail("INTERNAL")
	}
	s := agentapi.TunnelSpec{
		PrivateKeyRef: b.KeyRef, PublicKey: server, Endpoint: r.Invite.Endpoints[min(b.Endpoint, len(r.Invite.Endpoints)-1)].String(),
		AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")},
		DNS:        r.Invite.DNS, MTU: r.Invite.MTU, Keepalive: keepalive,
	}
	if s.MTU == 0 {
		s.MTU = deviceMTU
	}
	for _, a := range r.Invite.Addresses {
		s.Addresses = append(s.Addresses, netip.PrefixFrom(a, a.BitLen()))
	}
	if exitMode(mode) {
		for _, a := range r.Expected {
			if a.Is4() {
				s.ExpectedV4 = a
			} else {
				s.ExpectedV6 = a
			}
		}
	}
	return s, nil
}

// refresh asks the gateway before a connection. A tunnel that still stands is
// used first: a second one with the same key would take the session from it.
func (m *Module) refresh(ctx context.Context, b *binding, r record, key []byte) {
	m.mu.Lock()
	up, age := m.up, m.host.Mono()-m.heard
	m.mu.Unlock()
	if age < every {
		return
	}
	if up {
		c, cancel := context.WithTimeout(ctx, refresh)
		_, heard := m.ask(c, b, r, func(ctx context.Context) (invite.Answer, int, error) {
			a, err := m.through(ctx, r.Invite)
			return a, b.Endpoint, err
		})
		cancel()
		if heard {
			return
		}
	}
	if guarded(m.host.Snapshot()) {
		return
	}
	c, cancel := context.WithTimeout(ctx, refresh)
	defer cancel()
	m.ask(c, b, r, func(ctx context.Context) (invite.Answer, int, error) {
		return m.knock(ctx, key, r.Invite, b.Endpoint, "")
	})
}

// ask reads what the gateway says now, and stores it when it is news. It
// reports whether the tunnel itself is another one than before.
func (m *Module) ask(ctx context.Context, b *binding, r record, how func(context.Context) (invite.Answer, int, error)) (moved, heard bool) {
	a, at, err := how(ctx)
	if err != nil || a.ReasonCode != "" || a.Status != active {
		return false, false
	}
	m.mu.Lock()
	m.heard = m.host.Mono()
	m.mu.Unlock()
	moved = string(a.Mode) != b.Mode || !same(a.Expected, r.Expected)
	if !moved && a.Group == b.Group && at == b.Endpoint && accessEnd(a).Equal(b.AccessEndsAt) {
		return false, true
	}
	b.Endpoint = at
	if m.learn(ctx, b, r, a) != nil {
		return false, false
	}
	m.changed()
	return moved, true
}

// follow keeps an eye on the gateway while this computer is connected through
// it. Its owner may move the computer to another path at any time, and the app
// must not keep calling the old one active.
func (m *Module) follow() {
	defer m.jobs.Done()
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-m.run.Done():
			return
		case <-m.wake:
		case <-t.C:
		}
		t.Reset(every)
		m.mu.Lock()
		if !m.up {
			m.following = false
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()
		m.look()
	}
}

func (m *Module) look() {
	s := m.host.Snapshot()
	b := m.current()
	if b == nil || b.Status != active || !running(s) || !m.busy.TryLock() {
		return
	}
	ctx, cancel := context.WithTimeout(m.run, 3*time.Second)
	defer cancel()
	key, r, ferr := m.load(ctx, b)
	clear(key)
	moved := false
	if ferr == nil {
		moved, _ = m.ask(ctx, b, r, func(ctx context.Context) (invite.Answer, int, error) {
			a, err := m.through(ctx, r.Invite)
			return a, b.Endpoint, err
		})
	}
	m.busy.Unlock()
	if !moved && b.Mode == s.Desired {
		return
	}
	if h, ok := m.host.(agentapi.Rechecker); ok {
		h.Recheck()
	}
}

// running tells whether the system's own tunnel to the gateway is open.
func running(s contracts.Snapshot) bool {
	return gatewayRoute(s.Desired) && (s.State == "HOME_ACTIVE" || s.State == "EXIT_ACTIVE" || s.State == "DEGRADED")
}

// guarded tells whether the system refuses everything outside the tunnel now.
func guarded(s contracts.Snapshot) bool { return s.State == "BLOCKED" || s.Checks.Block == "pass" }

// Observe starts to follow the gateway with each new connection through it.
func (m *Module) Observe(event string, data any) {
	s, ok := data.(contracts.Snapshot)
	if event != "connection.state" || !ok {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.up
	switch {
	case running(s):
		m.up = true
	case s.State != "CONNECTING" && s.State != "CHECKING" && s.State != "DISCONNECTING" && s.State != "RECOVERING":
		m.up = false // on the way to another connection the old tunnel may still stand
	}
	if m.up == was || m.run.Err() != nil {
		return
	}
	if m.up && !m.following {
		m.following = true
		m.jobs.Add(1)
		go m.follow()
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// ObserveProbe is part of agentapi.Observer.
func (m *Module) ObserveProbe(agentapi.Probe) {}
