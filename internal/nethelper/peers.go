package nethelper

import (
	"context"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Devices change at once, without a watchdog: adding one opens nothing for
// others, and a revocation must never be undone.

// PutPeer adds a device or updates it.
func (e *Engine) PutPeer(ctx context.Context, a PeerArgs) error {
	if err := e.take(); err != nil {
		return err
	}
	defer e.change.Unlock()
	if _, err := netstate.ParseKey(a.Peer.PublicKey); err != nil {
		return fail("INVALID_REQUEST", "device-key")
	}
	own, err := e.sys.TunnelKey()
	if err != nil {
		return wrap("INTERNAL", "key", err)
	}
	e.mu.RLock()
	_, gone := e.revoked[a.Peer.PublicKey]
	peers := slices.Clone(e.peers)
	e.mu.RUnlock()
	if gone || a.Peer.PublicKey == own {
		return fail("PERMISSION_DENIED", "key-revoked")
	}
	var old *netstate.Peer
	if i := slices.IndexFunc(peers, func(p netstate.Peer) bool { return p.ID == a.Peer.ID }); i >= 0 {
		o := peers[i]
		old = &o
		peers[i] = a.Peer
	} else {
		peers = append(peers, a.Peer)
	}
	if err := netstate.ValidatePeers(e.o.Host, peers); err != nil {
		return err
	}
	if old != nil && old.PublicKey != a.Peer.PublicKey && a.ReplacesKey != old.PublicKey {
		return fail("CONFLICT", "device-key")
	}
	ctx = context.WithoutCancel(ctx)
	if a.ReplacesKey != "" && old != nil && old.PublicKey == a.ReplacesKey && a.ReplacesKey != a.Peer.PublicKey {
		if err := e.bury(a.ReplacesKey); err != nil {
			return err
		}
	}
	if err := e.savePeers(peers); err != nil {
		return err
	}
	if old != nil && (old.PublicKey != a.Peer.PublicKey || old.Address4 != a.Peer.Address4) {
		if err := e.sys.DropPeer(ctx, *old); err != nil {
			return wrap("INTERNAL", "device", err)
		}
	}
	v := e.view()
	if err := e.sys.PutPeer(ctx, v, a.Peer); err != nil {
		return wrap("INTERNAL", "device", err)
	}
	return e.refreshRules(ctx, v, a.Peer, old)
}

// refreshRules reloads the ruleset only when a rule names the device's group.
// All other changes are a single map entry.
func (e *Engine) refreshRules(ctx context.Context, v netstate.View, peers ...any) error {
	groups := map[string]bool{}
	for _, x := range peers {
		switch p := x.(type) {
		case netstate.Peer:
			groups[v.Policy.GroupOf(p)] = true
		case *netstate.Peer:
			if p != nil {
				groups[v.Policy.GroupOf(*p)] = true
			}
		}
	}
	if !slices.ContainsFunc(v.Policy.Rules, func(r netstate.Rule) bool { return groups[r.GroupID] }) {
		e.schedule()
		return nil
	}
	if err := e.sys.Rules(ctx, v); err != nil {
		return wrap("INTERNAL", "rules", err)
	}
	e.schedule()
	return nil
}

// RevokePeer ends a device for good: its key is refused forever, the tunnel
// forgets it and its open connections end.
func (e *Engine) RevokePeer(ctx context.Context, id string) error { return e.dropPeer(ctx, id, true) }

// RemovePeer forgets a device that never became active, such as an invitation
// that ran out. Its key stays usable.
func (e *Engine) RemovePeer(ctx context.Context, id string) error { return e.dropPeer(ctx, id, false) }

func (e *Engine) dropPeer(ctx context.Context, id string, forever bool) error {
	if err := e.take(); err != nil {
		return err
	}
	defer e.change.Unlock()
	return e.dropPeerLocked(context.WithoutCancel(ctx), id, forever)
}

func (e *Engine) dropPeerLocked(ctx context.Context, id string, forever bool) error {
	e.mu.RLock()
	peers := slices.Clone(e.peers)
	e.mu.RUnlock()
	i := slices.IndexFunc(peers, func(p netstate.Peer) bool { return p.ID == id })
	if i < 0 {
		return nil // already gone, which is what the caller wants
	}
	p := peers[i]
	if forever {
		if err := e.bury(p.PublicKey); err != nil {
			return err
		}
	}
	if err := e.savePeers(slices.Delete(peers, i, i+1)); err != nil {
		return err
	}
	if err := e.sys.DropPeer(ctx, p); err != nil {
		// The decision is on disk. A rebuild carries it out as soon as possible,
		// because a revoked device must not wait for the next restart.
		e.setHealthy(false)
		e.poke()
		return wrap("INTERNAL", "device", err)
	}
	return e.refreshRules(ctx, e.view(), p)
}

// SyncPeers makes the helper agree with the daemon after a restart or a
// restored backup. Revoked keys stay out whatever the list says.
func (e *Engine) SyncPeers(ctx context.Context, list []netstate.Peer) error {
	if err := e.take(); err != nil {
		return err
	}
	defer e.change.Unlock()
	e.mu.RLock()
	keep := slices.DeleteFunc(slices.Clone(list), func(p netstate.Peer) bool { _, no := e.revoked[p.PublicKey]; return no })
	same := samePeers(keep, e.peers)
	e.mu.RUnlock()
	if same {
		return nil
	}
	for _, p := range keep {
		if _, err := netstate.ParseKey(p.PublicKey); err != nil {
			return fail("INVALID_REQUEST", "device-key")
		}
	}
	if err := netstate.ValidatePeers(e.o.Host, keep); err != nil {
		return err
	}
	if err := e.savePeers(keep); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	v := e.view()
	if err := e.sys.SyncPeers(ctx, v); err != nil {
		return wrap("INTERNAL", "devices", err)
	}
	if err := e.sys.Rules(ctx, v); err != nil {
		return wrap("INTERNAL", "rules", err)
	}
	e.schedule()
	return nil
}

func sameTime(a, b *time.Time) bool { return a == b || a != nil && b != nil && a.Equal(*b) }

func samePeers(a, b []netstate.Peer) bool {
	if len(a) != len(b) {
		return false
	}
	have := map[string]netstate.Peer{}
	for _, p := range b {
		have[p.ID] = p
	}
	for _, p := range a {
		o, ok := have[p.ID]
		if !ok || o.PublicKey != p.PublicKey || o.Address4 != p.Address4 || o.Address6 != p.Address6 || o.GroupID != p.GroupID || o.State != p.State || !sameTime(o.ExpiresAt, p.ExpiresAt) {
			return false
		}
	}
	return true
}

// Peers returns the devices the machine accepts.
func (e *Engine) Peers() []netstate.Peer {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.peers)
}

func (e *Engine) savePeers(peers []netstate.Peer) error {
	if err := e.files.write(filePeers, peers); err != nil {
		return storage(err)
	}
	e.mu.Lock()
	e.peers = peers
	e.gen++
	e.mu.Unlock()
	return nil
}

// bury writes the revocation before anything else happens, so a power cut in
// the middle still ends with a revoked device.
func (e *Engine) bury(key string) error {
	e.mu.RLock()
	list := make([]revokedKey, 0, len(e.revoked)+1)
	_, known := e.revoked[key]
	for k, at := range e.revoked {
		list = append(list, revokedKey{k, at})
	}
	e.mu.RUnlock()
	if known {
		return nil
	}
	now := e.now()
	list = append(list, revokedKey{key, now})
	slices.SortFunc(list, func(a, b revokedKey) int { return a.At.Compare(b.At) })
	if err := e.files.write(fileRevoked, list); err != nil {
		return storage(err)
	}
	e.mu.Lock()
	e.revoked[key] = now
	e.mu.Unlock()
	return nil
}

// dropExpired forgets invitations that nobody confirmed in time, and ends the
// access of guests also when nobody else is there to do it. The key of a guest
// never comes back.
func (e *Engine) dropExpired(ctx context.Context) {
	if e.take() != nil {
		return
	}
	defer e.change.Unlock()
	now := e.now()
	for _, p := range e.Peers() {
		if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
			if err := e.dropPeerLocked(ctx, p.ID, p.State == netstate.PeerActive); err != nil {
				e.log.Error("a device whose time is over is still there", "cause", cause(err))
				e.after("peers", 5*time.Second, func() { e.dropExpired(ctx) })
				return
			}
		}
	}
	e.schedule()
}
