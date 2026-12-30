package engine

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/curve25519"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/fingerprint"
	"github.com/train-cell/cavevpn/internal/storage"
	"github.com/train-cell/cavevpn/internal/wgconf"
)

// Everything the engine puts into the secret store starts with this mark and a
// letter for its kind. It lets the engine clean up after itself without
// touching what a module keeps there.
const (
	sealMark    = "CVE1"
	sealExit    = 'x'
	sealAddress = 'a'
	sealKey     = 'k'
)

func seal(kind byte, b []byte) []byte { return append(append([]byte(sealMark), kind), b...) }

func unseal(kind byte, b []byte) ([]byte, bool) {
	if len(b) <= len(sealMark) || string(b[:len(sealMark)]) != sealMark || b[len(sealMark)] != kind {
		return nil, false
	}
	return b[len(sealMark)+1:], true
}

var kindNames = map[byte]string{sealExit: "exit", sealAddress: "address", sealKey: "device-key"}

// putSecret stores a value and returns only a reference.
func (e *Engine) putSecret(ctx context.Context, kind byte, b []byte) (string, *agentapi.Error) {
	sealed := seal(kind, b)
	defer clear(sealed)
	ref, err := e.o.Secrets.Put(ctx, kindNames[kind], sealed)
	if err != nil {
		return "", e.secretError(err)
	}
	return ref, nil
}

// secretError tells a locked store from a broken one. Nothing is written
// anywhere else instead, and nobody is asked again and again.
func (e *Engine) secretError(err error) *agentapi.Error {
	var ae *agentapi.Error
	if errors.As(err, &ae) {
		return ae
	}
	if s := e.o.Secrets.State(); s != "ready" {
		return &agentapi.Error{Code: "PERMISSION_DENIED", Params: map[string]any{"reason": "SECRET_STORE_LOCKED"}, Retryable: true, Cause: err}
	}
	return &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": "SECRET_NOT_SAVED"}, Cause: err}
}

// dropSecret removes a value nobody refers to any more. If that fails now, the
// next start finds it.
func (e *Engine) dropSecret(ref string) {
	if ref == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.ctx), 5*time.Second)
	defer cancel()
	_ = e.o.Secrets.Delete(ctx, ref)
}

func (e *Engine) spec(ctx context.Context, ref string) (exits.Spec, *failure) {
	b, err := e.o.Secrets.Get(ctx, ref)
	if err != nil {
		return exits.Spec{}, e.secretFailure(ctx)
	}
	defer clear(b)
	raw, ok := unseal(sealExit, b)
	if !ok {
		return exits.Spec{}, &failure{reason: "SECRET_MISSING"}
	}
	s, err := exits.Decode(raw)
	if err != nil {
		return exits.Spec{}, &failure{reason: "SECRET_MISSING"}
	}
	return s, nil
}

// sweepSecrets deletes secrets of ours without an owner. They are what a crash
// between "secret stored" and "exit stored" leaves behind.
func (e *Engine) sweepSecrets() {
	lister, ok := e.o.Secrets.(agentapi.SecretLister)
	if !ok || e.db == nil || e.o.Secrets.State() != "ready" {
		return
	}
	e.writeMu.Lock() // no exit is being saved meanwhile
	defer e.writeMu.Unlock()
	refs, err := lister.List(e.ctx)
	if err != nil {
		return
	}
	used := map[string]bool{}
	e.mu.Lock()
	for _, x := range e.m.exits {
		used[x.SecretRef], used[x.AddressRef] = true, true
	}
	for _, l := range e.m.leases {
		if k, ok := readKey(l); ok {
			used[k.Ref] = true
		}
	}
	e.mu.Unlock()
	for _, ref := range refs {
		if used[ref] {
			continue
		}
		b, err := e.o.Secrets.Get(e.ctx, ref)
		if err == nil && bytes.HasPrefix(b, []byte(sealMark)) {
			e.dropSecret(ref)
		}
		clear(b)
	}
}

const (
	draftTime = 10 * time.Minute
	maxDrafts = 16
)

// drafts are inspected files that wait for a decision. They live in memory, for
// a short time, and work once.
type drafts struct {
	mu   sync.Mutex
	open map[string]*draft
}

type draft struct {
	exits.Candidate
	uid   string
	until time.Duration
}

func (d *drafts) add(handle string, x *draft, now time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open == nil {
		d.open = map[string]*draft{}
	}
	oldest, first := "", forever
	for h, o := range d.open {
		if now >= o.until {
			d.drop(h)
		} else if o.until < first {
			oldest, first = h, o.until
		}
	}
	if len(d.open) >= maxDrafts {
		d.drop(oldest)
	}
	d.open[handle] = x
}

func (d *drafts) drop(handle string) {
	if x := d.open[handle]; x != nil {
		clear(x.Raw)
		x.Spec = exits.Spec{}
		delete(d.open, handle)
	}
}

// find returns a draft of the person who opened it.
func (d *drafts) find(handle, uid string, now time.Duration) *draft {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.open[handle]
	if x == nil || now >= x.until || x.uid != uid {
		return nil
	}
	return x
}

func (d *drafts) use(handle string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drop(handle)
}

// file hands the content of a file to the module that understands it.
func (d *drafts) file(handle, format string, consume bool, now time.Duration) ([]byte, *agentapi.Error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	x := d.open[handle]
	if x == nil || now >= x.until || x.Format != format || x.Raw == nil {
		return nil, refuse("NOT_FOUND")
	}
	b := bytes.Clone(x.Raw)
	if consume {
		d.drop(handle)
	}
	return b, nil
}

func (e *Engine) exitsInspect(c *call) (*change, *agentapi.Error) {
	var req contracts.ExitsInspectRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	content := []byte(req.Content)
	defer clear(content)
	old, aerr := e.ownExit(c, val(req.ReplaceExitID))
	if req.ReplaceExitID != nil && aerr != nil {
		return nil, aerr
	}
	cand := exits.Inspect(req.Format, content, val(req.FileName), e.now(), func(pub wgconf.Key) (wgconf.Key, bool) {
		return e.deviceKey(c.ctx, c.who.UID, pub)
	})
	handle := randomID("draft")
	until := e.mono() + draftTime
	var twin *string
	if cand.Usable() && cand.Format != exits.GatewayInvite {
		tag := cand.Spec.Tag(e.hashKey)
		e.mu.Lock()
		for _, x := range e.m.exits {
			if x.SameTag == tag && x.Owner == c.who.UID {
				twin = ptr(x.ExitID)
			}
		}
		e.mu.Unlock()
	}
	out := cand.Draft(handle, e.now().Add(draftTime), twin)
	if old != nil && cand.Usable() && cand.Format != exits.GatewayInvite {
		// Without the old one there is no comparison, and the app says so.
		if s, f := e.spec(c.ctx, old.SecretRef); f == nil {
			out.Changes = compare(s, cand.Spec)
		}
	}
	if cand.Usable() {
		e.drafts.add(handle, &draft{Candidate: cand, uid: c.who.UID, until: until}, e.mono())
	}
	return &change{result: out}, nil
}

// compare says field by field whether two versions of an exit are the same. It
// never says what is in them.
func compare(old, n exits.Spec) []contracts.ExitDraftChangesItem {
	key := func(a, b *wgconf.Key) bool {
		return a == b || a != nil && b != nil && subtle.ConstantTimeCompare(a[:], b[:]) == 1
	}
	networks := func(a, b []netip.Prefix) bool {
		return slices.Equal(slices.SortedFunc(slices.Values(a), netip.Prefix.Compare), slices.SortedFunc(slices.Values(b), netip.Prefix.Compare))
	}
	return []contracts.ExitDraftChangesItem{
		{Field: "server", Same: strings.EqualFold(old.Endpoint, n.Endpoint)},
		{Field: "serverKey", Same: old.PublicKey == n.PublicKey},
		{Field: "ownKey", Same: key(&old.PrivateKey, &n.PrivateKey)},
		{Field: "presharedKey", Same: key(old.PresharedKey, n.PresharedKey)},
		{Field: "addresses", Same: networks(old.Addresses, n.Addresses)},
		{Field: "dns", Same: slices.Equal(old.DNS, n.DNS)},
		{Field: "networks", Same: networks(old.AllowedIPs, n.AllowedIPs)},
		{Field: "mtu", Same: old.MTU == n.MTU},
		{Field: "keepalive", Same: old.Keepalive == n.Keepalive},
		{Field: "expectedIp", Same: old.ExpectedV4 == n.ExpectedV4 && old.ExpectedV6 == n.ExpectedV6},
	}
}

// A key this computer made for a server that does not know it yet. It is a
// lease, so an unused one ends by itself.
type keyLease struct {
	Text string `json:"publicKey"`
	Ref  string `json:"ref"`
}

const (
	leaseKey = "device-key"
	keyTime  = 7 * 24 * time.Hour
)

func (e *Engine) deviceKey(ctx context.Context, uid string, pub wgconf.Key) (wgconf.Key, bool) {
	var k wgconf.Key
	l, ok := e.keyLease(uid, exits.Text(pub))
	if !ok {
		return k, false
	}
	b, err := e.o.Secrets.Get(ctx, l.Ref)
	if err != nil {
		return k, false
	}
	defer clear(b)
	raw, ok := unseal(sealKey, b)
	return k, ok && copy(k[:], raw) == len(k)
}

// keyLease finds a waiting key of a person; an empty text means any.
func (e *Engine) keyLease(uid, text string) (keyLease, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range e.m.leases {
		if k, ok := readKey(l); ok && l.Owner == uid && (text == "" || k.Text == text) && leaseLeft(l, e.now(), e.mono()) > time.Hour {
			return k, true
		}
	}
	return keyLease{}, false
}

func (e *Engine) exitsDeviceKey(c *call) (*change, *agentapi.Error) {
	answer := func(k keyLease, until time.Time) (*change, *agentapi.Error) {
		pub, ok := wgconf.ParseKey(k.Text)
		if !ok {
			return nil, refuse("INTERNAL")
		}
		return &change{result: contracts.ExitsDeviceKeyResponse{Handle: "key-" + fingerprint.Key(pub[:]), PublicKey: k.Text, Fingerprint: fingerprint.Key(pub[:]), ExpiresAt: stamp(until)}}, nil
	}
	// Asking twice must not leave the server with one key and us with another.
	if k, ok := e.keyLease(c.who.UID, ""); ok {
		return answer(k, e.leaseEnd(k.Ref))
	}
	private := randomKey()
	defer clear(private)
	pub, err := curve25519.X25519(private, curve25519.Basepoint)
	if err != nil {
		return nil, refuse("INTERNAL")
	}
	ref, aerr := e.putSecret(c.ctx, sealKey, private)
	if aerr != nil {
		return nil, aerr
	}
	k := keyLease{Text: exits.Text(wgconf.Key(pub)), Ref: ref}
	l := e.newLease(leaseKey, c.who.UID, k, keyTime)
	ch, aerr := answer(k, l.ExpiresAt)
	if aerr != nil {
		return nil, aerr
	}
	ch.db = func(tx *storage.Tx) { tx.PutLease(l) }
	ch.apply = func(m *model) { m.leases[l.ID] = l }
	ch.undo = func() { e.dropSecret(ref) }
	return ch, nil
}

func (e *Engine) leaseEnd(ref string) time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range e.m.leases {
		if k, ok := readKey(l); ok && k.Ref == ref {
			return l.ExpiresAt
		}
	}
	return e.now()
}

func (e *Engine) exitsSave(c *call) (*change, *agentapi.Error) {
	var req contracts.ExitsSaveRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	replace := val(req.ReplaceExitID)
	old, aerr := e.ownExit(c, replace)
	if replace != "" && aerr != nil {
		return nil, aerr
	}
	if old != nil && e.onTrial(replace) {
		return nil, e.waits(c.who)
	}
	if req.Handle == nil && replace == "" {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "handle"})
	}
	label := exits.CleanLabel(req.Label)
	if label == "" {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "label"})
	}
	x := storage.Exit{Owner: c.who.UID, CreatedAt: e.now()}
	if old != nil {
		x = old.Exit
	} else {
		x.ExitID, x.Enabled, x.Transport = randomID("exit"), true, "wireguard"
	}
	e.mu.Lock()
	x.Label = exits.UniqueLabel(label, func(s string) bool {
		for id, o := range e.m.exits {
			if id != x.ExitID && o.Owner == x.Owner && o.Label == s {
				return true
			}
		}
		return false
	})
	e.mu.Unlock()
	x.LocationID, x.LocationKind, x.CostNote, x.AddressKind = req.LocationID, req.LocationKind, req.CostNote, req.AddressKind
	if req.Handle == nil {
		return e.putExit(x, "", "", nil), nil
	}

	d := e.drafts.find(*req.Handle, c.who.UID, e.mono())
	var through *target // the connection that uses the exit now
	switch {
	case d == nil:
		return nil, because("NOT_FOUND", "DRAFT_EXPIRED")
	case d.Format == exits.GatewayInvite:
		return nil, &agentapi.Error{Code: "INVALID_REQUEST", Params: map[string]any{"reason": "GATEWAY_INVITE"}, NextAction: "gateway.enroll"}
	case old != nil && e.inUse(old.ExitID):
		t, aerr := e.canTry(c.who, old.ExitID, d.Spec)
		if aerr != nil {
			return nil, aerr
		}
		through = &t
	}
	x.Kind, x.Families, x.ProvidesDNS = d.Kind, d.Spec.Families(), len(d.Spec.DNS) > 0
	x.ExitIPStatus, x.ValidUntil, x.SameTag = ipNotConfigured, nil, d.Spec.Tag(e.hashKey)
	if d.Spec.ExpectedV4.IsValid() || d.Spec.ExpectedV6.IsValid() {
		x.ExitIPStatus = ipStale // known, and not confirmed yet
	}
	if d.ValidUntil != nil {
		x.ValidUntil = ptr(stamp(*d.ValidUntil))
	}
	enc := d.Spec.Encode()
	defer clear(enc)
	ref, aerr := e.putSecret(c.ctx, sealExit, enc)
	if aerr != nil {
		return nil, aerr
	}
	oldRef, oldAddress := x.SecretRef, x.AddressRef
	x.SecretRef, x.AddressRef = ref, ""
	var used *storage.Lease
	if k, ok := e.keyLease(c.who.UID, exits.Text(d.DeviceKey)); ok && d.DeviceKey != (wgconf.Key{}) {
		used = e.leaseOf(k.Ref)
	}
	var ch *change
	if through != nil {
		if ch, aerr = e.exchange(c, x, *through, used); aerr != nil {
			e.dropSecret(ref)
			return nil, aerr
		}
	} else {
		ch = e.putExit(x, oldRef, oldAddress, used)
	}
	after := ch.after
	ch.after = func() { e.drafts.use(*req.Handle); after() }
	ch.undo = func() { e.dropSecret(ref) }
	return ch, nil
}

// canTry gives the connection that a new version of its exit can be tried with.
// It has to be up. Otherwise there is nothing to return to.
func (e *Engine) canTry(who agentapi.Caller, id string, s exits.Spec) (target, *agentapi.Error) {
	if err := e.control(who); err != nil {
		return target{}, err
	}
	t, busy, on := e.active()
	e.mu.Lock()
	waiting, frozen := e.m.confirm != nil, e.m.frozen
	e.mu.Unlock()
	switch {
	case !on || busy || t.exit != id:
		return t, because("CONFLICT", "EXIT_IN_USE")
	case waiting:
		return t, e.waits(who)
	case frozen:
		return t, &agentapi.Error{Code: "RESTORE_CONFLICT", NextAction: "recovery.inspect"}
	}
	need := needOf(&storage.Profile{Profile: t.profile})
	if missing := need.Fits(exits.Option{ID: id, Enabled: true, HasDNS: len(s.DNS) > 0, ExpectedIP: s.ExpectedV4.IsValid() || s.ExpectedV6.IsValid()}); len(missing) > 0 {
		return t, refuseWith("NO_SAFE_EXIT", map[string]any{"missing": missing})
	}
	t.skipIP = false // that was said about the server from before
	t.by = e.owner() // new details make it nobody else's connection
	return t, nil
}

// exchange tries a new version of the exit that is in use. It is a change like
// that of a profile: the guard stays, a person says that it works, and without
// that word the version from before comes back. Its secrets stay until then.
func (e *Engine) exchange(c *call, x storage.Exit, t target, key *storage.Lease) (*change, *agentapi.Error) {
	ch, back, aerr := e.enact(edit{Exit: &x})
	if aerr != nil {
		return nil, aerr
	}
	op := e.newOp("policy-apply")
	s := stored{Kind: "exit", Change: edit{Exit: &x}, Reverse: back, Exit: x.ExitID, By: c.who.UID, Op: op.OperationID}
	if key != nil {
		s.Key = key.ID // the server knows it, so it is still needed when this goes back
	}
	doc, _ := json.Marshal(s)
	rev := storage.PolicyRevision{ID: randomID("change"), State: policyPending, Doc: doc, CreatedAt: e.now()}
	e.mu.Lock()
	rev.Parent = e.m.policy.ID
	e.mu.Unlock()
	db, apply := ch.db, ch.apply
	ch.result = e.showExit(&exit{Exit: x, health: unknown}, nil, e.usedBy(x.ExitID))
	ch.op, ch.audit = &op, "exit-saved"
	ch.db = func(tx *storage.Tx) { db(tx); tx.PutPolicy(rev) }
	ch.apply = func(m *model) {
		apply(m)
		m.policy, m.op = rev, op.OperationID
	}
	run := e.reconnect(op.OperationID, t, &hooks{
		ok:     func() <-chan struct{} { e.watch(rev.ID); return nil },
		failed: func() <-chan struct{} { return e.revertPolicy(rev, back, nil) },
	})
	began := false // only the coordinator asks
	ch.job = &job{op: op.OperationID, gen: uint64(op.Generation), run: func() {
		began = true
		delete(e.co.known, x.ExitID)
		run()
	}}
	ch.after = func() {
		e.later(func() {
			if !began { // something newer took its place, so nobody has tried it
				e.unconfirmed(rev.ID)
			}
		})
	}
	return ch, nil
}

// onTrial reports whether a new version of an exit waits for its confirmation.
func (e *Engine) onTrial(id string) bool {
	rev, d, ok := e.lastPolicy()
	return ok && rev.State == policyPending && d.Change.Exit != nil && d.Exit == id
}

// returnExit puts the version from before into the model, because the way back
// needs it before it is stored, and names the secrets of the one that goes.
// Where it is there already, old follows what was changed about it since. It
// refuses when a person has confirmed the new one, because then the key of the
// old one is gone.
func (e *Engine) returnExit(change string, old *storage.Exit) (gone []string, ok bool) {
	if old == nil {
		return nil, true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.m.exits[old.ExitID]
	switch {
	case now == nil:
		return nil, true
	case now.SecretRef == old.SecretRef:
		*old = now.Exit
		return nil, true
	case e.m.policy.ID == change && e.m.policy.State == policyConfirmed:
		return nil, false
	}
	old.Favorite = now.Favorite
	e.m.put(*old)
	return []string{now.SecretRef, now.AddressRef}, true
}

// put stores an exit in the model. What was found out about it stays for as long
// as it is the same server.
func (m *model) put(x storage.Exit) {
	n := &exit{Exit: x, health: unknown, ip: ipNotConfigured}
	if o := m.exits[x.ExitID]; o != nil && o.SecretRef == x.SecretRef {
		n.health, n.checkedAt, n.samples, n.ip = o.health, o.checkedAt, o.samples, o.ip
	}
	m.exits[x.ExitID] = n
}

// putExit stores an exit. Secrets that are not needed any more go away after
// the new state is safe, never before.
func (e *Engine) putExit(x storage.Exit, oldRef, oldAddress string, used *storage.Lease) *change {
	return &change{
		result: e.showExit(&exit{Exit: x, health: unknown}, nil, e.usedBy(x.ExitID)),
		bump:   true, events: []string{"exits.changed"}, audit: "exit-saved",
		db: func(tx *storage.Tx) {
			tx.PutExit(x)
			if used != nil {
				tx.DeleteLease(used.ID)
			}
		},
		apply: func(m *model) {
			m.put(x)
			if used != nil {
				delete(m.leases, used.ID)
			}
		},
		after: func() {
			e.dropSecret(oldRef)
			e.dropSecret(oldAddress)
			if oldRef != "" { // the address of the server from before says nothing about this one
				e.later(func() { delete(e.co.known, x.ExitID) })
			}
			if used != nil {
				if k, ok := readKey(*used); ok {
					e.dropSecret(k.Ref) // the exit has its own copy now
				}
			}
		},
	}
}

func (e *Engine) usedBy(exitID string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.usedBy(exitID)
}

func (e *Engine) leaseOf(ref string) *storage.Lease {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range e.m.leases {
		if k, ok := readKey(l); ok && k.Ref == ref {
			return &l
		}
	}
	return nil
}

func (e *Engine) exitsRemove(c *call) (*change, *agentapi.Error) {
	var req contracts.ExitsRemoveRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	x, aerr := e.ownExit(c, req.ExitID)
	if aerr != nil {
		return nil, aerr
	}
	e.mu.Lock()
	affected := e.m.usedBy(req.ExitID)
	var edited []storage.Profile
	for _, id := range affected {
		p := *e.m.profiles[id]
		p.AllowedExitIDs = without(p.AllowedExitIDs, req.ExitID)
		if val(p.PreferredExitID) == req.ExitID {
			p.PreferredExitID = nil
		}
		p.Revision++
		edited = append(edited, p)
	}
	e.mu.Unlock()
	if req.DryRun != nil && *req.DryRun {
		return &change{result: contracts.ExitsRemoveResponse{Removed: false, AffectedProfileIDs: affected}}, nil
	}
	if e.inUse(req.ExitID) {
		return nil, because("CONFLICT", "EXIT_IN_USE")
	}
	if e.awaited(req.ExitID) {
		return nil, e.waits(c.who)
	}
	return &change{
		erases: true,
		result: contracts.ExitsRemoveResponse{Removed: true, AffectedProfileIDs: affected},
		bump:   true, events: []string{"exits.changed", "profiles.changed"}, audit: "exit-removed",
		db: func(tx *storage.Tx) {
			for _, p := range edited {
				tx.PutProfile(p)
			}
			tx.DeleteExit(req.ExitID)
		},
		apply: func(m *model) {
			for _, p := range edited {
				m.profiles[p.ProfileID] = &p
			}
			delete(m.exits, req.ExitID)
		},
		after: func() {
			e.dropSecret(x.SecretRef)
			e.dropSecret(x.AddressRef)
		},
	}, nil
}

func without(ids []string, id string) []string {
	out := []string{}
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

// exitsConfirmIP makes the address the agent saw itself the expected one. The
// person confirms it; the app never sends an address.
func (e *Engine) exitsConfirmIP(c *call) (*change, *agentapi.Error) {
	var req contracts.ExitsConfirmIPRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	x, aerr := e.ownExit(c, req.ExitID)
	if aerr != nil {
		return nil, aerr
	}
	if e.onTrial(req.ExitID) {
		return nil, e.waits(c.who)
	}
	s, f := e.spec(c.ctx, x.SecretRef)
	if f != nil {
		return nil, because("INTERNAL", f.reason)
	}
	seen, ok := e.seenAddress(req.ExitID, s)
	if !ok {
		return nil, &agentapi.Error{Code: "CONFLICT", Params: map[string]any{"reason": "NO_ADDRESS_SEEN"}, NextAction: "health.run"}
	}
	if seen.v4.IsValid() {
		s.ExpectedV4 = seen.v4
	}
	if seen.v6.IsValid() {
		s.ExpectedV6 = seen.v6
	}
	enc := s.Encode()
	defer clear(enc)
	ref, aerr := e.putSecret(c.ctx, sealExit, enc)
	if aerr != nil {
		return nil, aerr
	}
	// Each family that has an address to expect is confirmed by an answer of its own.
	status, declared := ipVerified, addresses{v4: s.ExpectedV4, v6: s.ExpectedV6}
	if slices.ContainsFunc(s.Families(), func(family string) bool { return declared.of(family).IsValid() && !seen.of(family).IsValid() }) {
		status = ipObserved
	}
	n := x.Exit
	n.SecretRef, n.ExitIPStatus = ref, ipStale
	ch := e.putExit(n, x.SecretRef, "", nil)
	// Somebody may measure it at this moment, so what is known about it is taken
	// from the entry in use, when it is exchanged.
	accepted := func(m *model) *exit {
		out := &exit{Exit: n, health: unknown, ip: status}
		if o := m.exits[n.ExitID]; o != nil {
			out.health, out.checkedAt, out.samples = o.health, o.checkedAt, o.samples
		}
		return out
	}
	e.mu.Lock()
	ch.result = e.showExit(accepted(&e.m), nil, e.m.usedBy(n.ExitID))
	e.mu.Unlock()
	ch.audit = "exit-address-confirmed"
	ch.apply = func(m *model) {
		m.exits[n.ExitID] = accepted(m)
		if m.activeExit != n.ExitID {
			return
		}
		if m.f.exitIP == ipObserved && status == ipVerified {
			m.f.exitIP = ipVerified
			p := m.f.proofs[CheckExitIP]
			p.status, p.detail = pass, ""
			m.f.set(CheckExitIP, p)
		}
	}
	e.mu.Lock()
	wrong := e.m.f.exitIP == ipMismatch
	e.mu.Unlock()
	after := ch.after
	ch.after = func() {
		after()
		// What was seen is the right answer now, also to a question that had a wrong
		// one before: the person may have accepted two addresses in turn.
		for family, want := range map[string]netip.Addr{"ipv4": seen.v4, "ipv6": seen.v6} {
			if q := e.questionOf(n.ExitID, s.PublicKey[:], family, want); q != "" && e.jn() != nil {
				_ = e.jn().SetRight(q)
			}
		}
		e.later(func() {
			for _, l := range []*link{e.co.cur, e.co.back, e.co.last} {
				if l != nil && l.exit == n.ExitID {
					l.expect = addresses{v4: s.ExpectedV4, v6: s.ExpectedV6}
				}
			}
			// Another address is right now, so it is worth asking at once.
			switch c := &e.co; {
			case c.cur != nil && c.cur.exit == n.ExitID && wrong:
				c.nextAddress = e.mono() + 1
			case c.cur == nil && c.want != nil && c.want.exit == n.ExitID:
				c.nextCheck = e.mono() + 1
			}
		})
	}
	ch.undo = func() { e.dropSecret(ref) }
	return ch, nil
}
