// Package enrollment lets devices join a gateway, change their key and leave.
//
// A device proves two things before it may use the network: the owner compared
// its key on the gateway, and the device answered from inside the tunnel after
// its user compared the gateway's code. Until both happened it can reach the
// confirmation address and nothing else.
package enrollment

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	// Life is how long an invitation waits.
	Life = 5 * time.Minute
	// maxStay is the longest time a guest may get at once.
	maxStay = 30 * 24 * time.Hour
)

// Helper is the part of the privileged helper that concerns devices.
type Helper interface {
	PutPeer(ctx context.Context, a nethelper.PeerArgs) error
	RevokePeer(ctx context.Context, id string) error
	RemovePeer(ctx context.Context, id string) error
	SyncPeers(ctx context.Context, p []netstate.Peer) error
	Peers(ctx context.Context) ([]netstate.Peer, error)
}

// Identity is what devices know about this gateway.
type Identity struct {
	GatewayID  string
	Label      string
	GatewayKey string
	ChannelKey string
}

// Code is the text both sides compare.
func (i Identity) Code() string {
	return invite.GatewayCode(i.GatewayID, i.GatewayKey, i.ChannelKey)
}

// Service carries out everything that concerns single devices.
type Service struct {
	Store  *gatewaystore.Store
	Helper Helper
	Host   netstate.Host
	Who    func() Identity
	Log    *slog.Logger
	// Changed is called after a device changed, so screens can refresh.
	Changed func()
}

func (s *Service) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}

func refuse(code, detail string) error { return nethelper.Refuse(code, detail) }

// translate turns storage errors into codes the API knows.
func translate(err error, conflict string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gatewaystore.ErrNotFound):
		return refuse("NOT_FOUND", "device")
	case errors.Is(err, gatewaystore.ErrConflict):
		return refuse("CONFLICT", conflict)
	case errors.Is(err, gatewaystore.ErrFull):
		return refuse("STORAGE_FULL", "")
	}
	return err
}

// PeerOf is a device the way the helper wants it.
func PeerOf(h netstate.Host, d gatewaystore.Device) (netstate.Peer, bool) {
	v4, v6, ok := h.Device(d.AddressIndex)
	p := netstate.Peer{ID: d.ID, PublicKey: d.PublicKey, Address4: v4.Addr(), Address6: v6.Addr(), GroupID: d.GroupID}
	switch d.Status {
	case gatewaystore.Active:
		p.State, p.ExpiresAt = netstate.PeerActive, d.AccessEndsAt
	case gatewaystore.Pending:
		p.State, p.ExpiresAt = netstate.PeerPending, d.ExpiresAt
		if d.AccessEndsAt != nil && d.AccessEndsAt.Before(*d.ExpiresAt) {
			p.ExpiresAt = d.AccessEndsAt
		}
	default:
		return p, false
	}
	return p, ok
}

// Wish says for whom an invitation is.
type Wish struct {
	Name    string `json:"name"`
	GroupID string `json:"groupId"`
	// StayMinutes makes the device a guest. Its access ends by itself so long
	// after the invitation.
	StayMinutes int `json:"stayMinutes"`
	// Replaces is a device that gets another key. It keeps its name, its group
	// and its end, so nothing else may be given.
	Replaces string `json:"replaces"`
}

// Invite reserves an address and returns the public package for the device.
func (s *Service) Invite(ctx context.Context, w Wish) (d gatewaystore.Device, text string, err error) {
	if w.Replaces != "" {
		return s.renew(ctx, w)
	}
	if !invite.ValidName(w.Name) {
		return d, "", refuse("INVALID_REQUEST", "name")
	}
	if w.StayMinutes < 0 || w.StayMinutes > int(maxStay/time.Minute) {
		return d, "", refuse("INVALID_REQUEST", "minutes")
	}
	var groupName string
	err = s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		groups, err := t.Groups()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(groups, func(g gatewaystore.Group) bool { return g.ID == w.GroupID })
		if i < 0 {
			if _, err := t.ActivePolicy(); errors.Is(err, gatewaystore.ErrNoPolicy) {
				return refuse("AGENT_UNREACHABLE", "helper") // no group is known yet
			}
			return refuse("NOT_FOUND", "group")
		}
		groupName = groups[i].Name
		d, err = t.Invite(w.Name, w.GroupID, s.Host.DeviceSlots(), Life, time.Duration(w.StayMinutes)*time.Minute)
		return err
	})
	if err != nil {
		if errors.Is(err, gatewaystore.ErrFull) {
			return d, "", refuse("CONFLICT", "no-free-address")
		}
		return d, "", translate(err, "device")
	}
	s.changed()
	text, err = s.text(d, groupName)
	return d, text, err
}

// renew invites a device to come back with another key. The old key works until
// the new one has proved itself, so nobody is locked out by a mistake.
func (s *Service) renew(ctx context.Context, w Wish) (d gatewaystore.Device, text string, err error) {
	if w != (Wish{Replaces: w.Replaces}) {
		return d, "", refuse("INVALID_REQUEST", "body")
	}
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if _, err := t.Successor(w.Replaces); err == nil {
			return refuse("CONFLICT", "key-change-open")
		} else if !errors.Is(err, gatewaystore.ErrNotFound) {
			return err
		}
		d, err = t.InviteAgain(w.Replaces, s.Host.DeviceSlots(), Life)
		return err
	}); err != nil {
		if errors.Is(err, gatewaystore.ErrFull) {
			return d, "", refuse("CONFLICT", "no-free-address")
		}
		return d, "", translate(err, "device-not-active")
	}
	s.changed()
	text, err = s.Text(ctx, d.ID)
	return d, text, err
}

func (s *Service) text(d gatewaystore.Device, group string) (string, error) {
	v4, v6, _ := s.Host.Device(d.AddressIndex)
	who := s.Who()
	i := invite.Invite{
		EnrollmentID: d.ID, GatewayID: who.GatewayID, Label: who.Label, GatewayKey: who.GatewayKey, ChannelKey: who.ChannelKey,
		Addresses: []netip.Addr{v4.Addr(), v6.Addr()}, DNS: []netip.Addr{s.Host.Gateway4(), s.Host.Gateway6()},
		Confirm: netip.AddrPortFrom(s.Host.Gateway4(), netstate.SelfPort), MTU: s.Host.MTU, Group: group, ExpiresAt: *d.ExpiresAt,
	}
	if i.MTU == 0 {
		i.MTU = 1420
	}
	for _, a := range s.Host.Endpoints {
		i.Endpoints = append(i.Endpoints, netip.AddrPortFrom(a, s.Host.ListenPort))
	}
	return i.Encode()
}

// Text writes the package of an open invitation again.
func (s *Service) Text(ctx context.Context, id string) (string, error) {
	var d gatewaystore.Device
	group := ""
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if d, err = t.Device(id); err != nil {
			return err
		}
		groups, err := t.Groups()
		for _, g := range groups {
			if g.ID == d.GroupID {
				group = g.Name
			}
		}
		return err
	}); err != nil {
		return "", translate(err, "device")
	}
	if d.ExpiresAt == nil {
		return "", refuse("NOT_FOUND", "enrollment")
	}
	return s.text(d, group)
}

// Confirm accepts the key of a device after the owner compared its code. The
// device may now connect, but only to confirm itself.
func (s *Service) Confirm(ctx context.Context, id, key, code string) (gatewaystore.Device, error) {
	var d gatewaystore.Device
	if err := s.checkKey(key, code); err != nil {
		return d, err
	}
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if err := t.BindKey(id, key); err != nil {
			return err
		}
		d, err = t.Device(id)
		return err
	}); err != nil {
		return d, s.why(ctx, id, key, err)
	}
	p, _ := PeerOf(s.Host, d)
	if err := s.Helper.PutPeer(ctx, nethelper.PeerArgs{Peer: p}); err != nil {
		// Without the tunnel the invitation leads nowhere, so it ends here.
		_ = s.Store.Do(context.WithoutCancel(ctx), func(t *gatewaystore.Tx) error { return t.Cancel(id) })
		s.changed()
		return d, err
	}
	s.changed()
	return d, nil
}

// zeroKey belongs to a private key of 32 zeros. The picture for phones holds
// that one, because their app reads none without a key. Whoever knows it could
// speak as the device.
var zeroKey = func() string {
	k, err := ecdh.X25519().NewPrivateKey(make([]byte, 32))
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(k.PublicKey().Bytes())
}()

func (s *Service) checkKey(key, code string) error {
	if _, err := netstate.ParseKey(key); err != nil {
		return refuse("INVALID_REQUEST", "device-key")
	}
	if key == s.Who().GatewayKey {
		return refuse("INVALID_REQUEST", "device-key")
	}
	if key == zeroKey {
		return refuse("INVALID_REQUEST", "key-of-the-picture")
	}
	if !netstate.SameCode(netstate.KeyCode(key), code) {
		return refuse("INVALID_REQUEST", "code-differs")
	}
	return nil
}

// why finds the reason behind a conflict, because "no" alone does not help.
func (s *Service) why(ctx context.Context, id, key string, err error) error {
	if !errors.Is(err, gatewaystore.ErrConflict) {
		return translate(err, "")
	}
	detail := "enrollment-over"
	_ = s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		if used, err := t.KeyUsed(key); err == nil && used {
			detail = "key-used"
		}
		return nil
	})
	return refuse("CONFLICT", detail)
}

// Cancel ends an open invitation.
func (s *Service) Cancel(ctx context.Context, id string) error {
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) error { return t.Cancel(id) }); err != nil {
		return translate(err, "enrollment-over")
	}
	s.changed()
	return s.Helper.RemovePeer(ctx, id)
}

// At finds the device behind an address of the tunnel. WireGuard only lets a
// device send from its own address, so the address is proof enough.
func (s *Service) At(ctx context.Context, from netip.Addr) (gatewaystore.Device, error) {
	var d gatewaystore.Device
	index, ok := s.Host.DeviceIndex(from.Unmap())
	if !ok {
		return d, refuse("PERMISSION_DENIED", "")
	}
	err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) { d, err = t.DeviceAt(index); return err })
	return d, translate(err, "device")
}

// Arrived is the device's own confirmation from inside the tunnel. It carries
// the code its user compared, so a device that was led to another gateway
// stops here.
func (s *Service) Arrived(ctx context.Context, from netip.Addr, code string) (gatewaystore.Device, error) {
	d, err := s.At(ctx, from)
	if err != nil {
		return d, err
	}
	if !netstate.SameCode(s.Who().Code(), code) {
		return d, refuse("PERMISSION_DENIED", "code-differs")
	}
	if d.Status == gatewaystore.Pending {
		if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
			if err := t.Activate(d.ID); err != nil {
				return err
			}
			kind := "device.joined"
			if d.Replaces != "" {
				kind = "device.key"
			}
			if err := t.Audit(gatewaystore.Event{Type: kind, Role: "device", Result: "ok"}); err != nil {
				return err
			}
			d, err = t.Device(d.ID)
			return err
		}); err != nil {
			return d, translate(err, "enrollment-over")
		}
	}
	// Also when it was active already: the answer to the first try may have
	// been lost before the rules changed.
	p, _ := PeerOf(s.Host, d)
	if err := s.Helper.PutPeer(ctx, nethelper.PeerArgs{Peer: p}); err != nil {
		return d, err
	}
	if d.Replaces != "" {
		if err := s.Helper.RevokePeer(ctx, d.Replaces); err != nil {
			return d, err
		}
	}
	s.changed()
	return d, nil
}

// Rotate gives a device a new key. The old one stops at once and for good, and
// the device has to answer with the new one like at the beginning. A device
// that nobody waits for is better served by Wish.Replaces.
func (s *Service) Rotate(ctx context.Context, id, key, code string) (gatewaystore.Device, error) {
	var d gatewaystore.Device
	if err := s.checkKey(key, code); err != nil {
		return d, err
	}
	var old string
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if d, err = t.Device(id); err != nil {
			return err
		}
		old = d.PublicKey
		if err := t.ReplaceKey(id, key, Life); err != nil {
			return err
		}
		d, err = t.Device(id)
		return err
	}); err != nil {
		if errors.Is(err, gatewaystore.ErrConflict) {
			if d.Status != gatewaystore.Active {
				return d, refuse("CONFLICT", "device-not-active")
			}
			return d, s.why(ctx, id, key, err)
		}
		return d, translate(err, "device")
	}
	s.changed()
	p, _ := PeerOf(s.Host, d)
	return d, s.Helper.PutPeer(ctx, nethelper.PeerArgs{Peer: p, ReplacesKey: old})
}

// Revoke ends a device. The decision is stored first. When the helper cannot
// be reached the caller learns that it is not in force yet, and it is carried
// out as soon as the helper is back.
func (s *Service) Revoke(ctx context.Context, id string) error {
	var next gatewaystore.Device // the same device, on the way to another key
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if next, err = t.Successor(id); err != nil && !errors.Is(err, gatewaystore.ErrNotFound) {
			return err
		}
		return t.Revoke(id)
	}); err != nil {
		return translate(err, "device")
	}
	s.changed()
	ctx = context.WithoutCancel(ctx)
	err := s.Helper.RevokePeer(ctx, id)
	if next.ID != "" {
		err = errors.Join(err, s.Helper.RemovePeer(ctx, next.ID))
	}
	return err
}

// Expire ends invitations and guests whose time is over.
func (s *Service) Expire(ctx context.Context) error {
	var ended []gatewaystore.Device
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) { ended, err = t.Expire(); return err }); err != nil {
		return err
	}
	var errs []error
	for _, d := range ended {
		if d.Status == gatewaystore.Active {
			errs = append(errs, s.Helper.RevokePeer(ctx, d.ID))
		} else {
			errs = append(errs, s.Helper.RemovePeer(ctx, d.ID))
		}
	}
	if len(ended) > 0 {
		s.changed()
	}
	return errors.Join(errs...)
}

// Reconcile makes the helper and the database agree after either of them was
// away. Revocations from both sides win.
func (s *Service) Reconcile(ctx context.Context, retiredThere []string) error {
	there, err := s.Helper.Peers(ctx)
	if err != nil {
		return err
	}
	var want []netstate.Peer
	var retired []string
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		// The helper may know a revocation an older database does not.
		for _, k := range retiredThere {
			if err := t.RetireKey(k); err != nil {
				return err
			}
		}
		if _, err := t.Expire(); err != nil {
			return err
		}
		list, err := t.Devices()
		if err != nil {
			return err
		}
		if retired, err = t.RetiredKeys(); err != nil {
			return err
		}
		for _, d := range list {
			if (d.Status == gatewaystore.Active || d.Status == gatewaystore.Pending) && slices.Contains(retired, d.PublicKey) {
				if err := t.Revoke(d.ID); err != nil {
					return err
				}
			}
		}
		if list, err = t.Devices(); err != nil { // one that ends may take an invitation with it
			return err
		}
		for _, d := range list {
			if p, ok := PeerOf(s.Host, d); ok {
				want = append(want, p)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, p := range there {
		if slices.Contains(retired, p.PublicKey) {
			if err := s.Helper.RevokePeer(ctx, p.ID); err != nil {
				return err
			}
		}
	}
	s.changed()
	return s.Helper.SyncPeers(ctx, want)
}
