package enrollment_test

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/enrollment"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

var bg = context.Background()

type rig struct {
	*enrollment.Service
	h   *nettest.Helper
	t   *testing.T
	mu  sync.Mutex
	now time.Time
}

func (r *rig) clock() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
func (r *rig) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

func setup(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, h: nettest.StartFor(t), now: time.Now()}
	r.Service = service(t, t.TempDir(), r.h, r.clock)
	return r
}

func service(t *testing.T, dir string, h *nettest.Helper, now func() time.Time) *enrollment.Service {
	t.Helper()
	s, err := gatewaystore.Open(bg, dir, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	hello, err := h.Hello(bg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Do(bg, func(tx *gatewaystore.Tx) error {
		return errors.Join(tx.SavePolicy(hello.Policy), tx.PutGroup("home", "Σπίτι"))
	}); err != nil {
		t.Fatal(err)
	}
	return &enrollment.Service{Store: s, Helper: h, Host: nettest.Host(), Who: func() enrollment.Identity {
		return enrollment.Identity{GatewayID: "gw-1", Label: "Σπίτι", GatewayKey: hello.PublicKey, ChannelKey: invite.ChannelKey([]byte("tls"))}
	}}
}

func code(t *testing.T, err error, want, detail string) {
	t.Helper()
	if err == nil || nethelper.Code(err) != want || nethelper.Detail(err) != detail {
		t.Fatalf("got %v, want %s %s", err, want, detail)
	}
}

// join brings one device in the way a person does.
func (r *rig) join(name string, key string) (gatewaystore.Device, netip.Addr) {
	r.t.Helper()
	d, text, err := r.Invite(bg, enrollment.Wish{Name: name, GroupID: "home"})
	if err != nil {
		r.t.Fatal(err)
	}
	i, err := invite.Parse(text)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.Confirm(bg, d.ID, key, netstate.KeyCode(key)); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err != nil {
		r.t.Fatal(err)
	}
	return d, i.Addresses[0]
}

func TestJoiningNeedsBothSides(t *testing.T) {
	r := setup(t)
	key := nettest.Key(10)
	d, text, err := r.Invite(bg, enrollment.Wish{Name: "Laptop", GroupID: "home"})
	if err != nil {
		t.Fatal(err)
	}
	i, err := invite.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if r.h.Kernel.Has(d.ID) {
		t.Fatal("an invitation alone opened the tunnel")
	}
	_, err = r.Confirm(bg, d.ID, key, netstate.KeyCode(nettest.Key(11)))
	code(t, err, "INVALID_REQUEST", "code-differs")
	if _, err := r.Confirm(bg, d.ID, key, netstate.KeyCode(key)); err != nil {
		t.Fatal(err)
	}
	if got := r.h.Kernel.Path(d.ID); !r.h.Kernel.Has(d.ID) || got != "none" {
		t.Fatalf("before the device answers it uses %s", got)
	}
	_, err = r.Arrived(bg, i.Addresses[0], invite.GatewayCode("gw-other", "x", "y"))
	code(t, err, "PERMISSION_DENIED", "code-differs")
	if got := r.h.Kernel.Path(d.ID); got != "none" {
		t.Fatalf("a device that trusts another gateway uses %s", got)
	}
	_, err = r.Arrived(bg, netip.MustParseAddr("10.83.100.99"), i.Code())
	code(t, err, "NOT_FOUND", "device")
	if _, err := r.Arrived(bg, i.Addresses[1], i.Code()); err != nil { // its IPv6 address is as good
		t.Fatal(err)
	}
	if got := r.h.Kernel.Path(d.ID); got != "HOME_GATEWAY" {
		t.Fatalf("after both confirmed it uses %s", got)
	}
}

func TestSecondUseOfAKeyIsRefused(t *testing.T) {
	r := setup(t)
	a, _ := r.join("A", nettest.Key(10))
	b, _, err := r.Invite(bg, enrollment.Wish{Name: "B", GroupID: "home"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Confirm(bg, b.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10)))
	code(t, err, "CONFLICT", "key-used")
	own, err := r.h.Kernel.TunnelKey()
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Confirm(bg, b.ID, own, netstate.KeyCode(own))
	code(t, err, "INVALID_REQUEST", "device-key")
	if r.h.Kernel.Path(a.ID) != "HOME_GATEWAY" {
		t.Fatal("the first device was disturbed")
	}
}

// Everybody knows the private half of the key that the picture for phones holds
// in the place of a real one.
func TestTheKeyOfThePictureIsRefused(t *testing.T) {
	r := setup(t)
	zeros, err := ecdh.X25519().NewPrivateKey(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	known := base64.StdEncoding.EncodeToString(zeros.PublicKey().Bytes())
	d, _, _ := r.Invite(bg, enrollment.Wish{Name: "Phone", GroupID: "home"})
	_, err = r.Confirm(bg, d.ID, known, netstate.KeyCode(known))
	code(t, err, "INVALID_REQUEST", "key-of-the-picture")
	if _, err := r.Confirm(bg, d.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10))); err != nil {
		t.Fatal("the invitation ended with the mistake:", err)
	}
}

func TestExpiredInvitationLeavesNothing(t *testing.T) {
	r := setup(t)
	key := nettest.Key(10)
	d, text, _ := r.Invite(bg, enrollment.Wish{Name: "Late", GroupID: "home"})
	if _, err := r.Confirm(bg, d.ID, key, netstate.KeyCode(key)); err != nil {
		t.Fatal(err)
	}
	r.advance(enrollment.Life)
	i, _ := invite.Parse(text)
	_, err := r.Arrived(bg, i.Addresses[0], i.Code())
	code(t, err, "CONFLICT", "enrollment-over")
	if err := r.Expire(bg); err != nil {
		t.Fatal(err)
	}
	if r.h.Kernel.Has(d.ID) {
		t.Fatal("the key is still accepted")
	}
	r.join("Again", key) // nothing was burnt
}

func TestAGuestLeavesWhenTheTimeIsOver(t *testing.T) {
	r := setup(t)
	for _, minutes := range []int{-1, 30*24*60 + 1} {
		_, _, err := r.Invite(bg, enrollment.Wish{Name: "Guest", GroupID: "home", StayMinutes: minutes})
		code(t, err, "INVALID_REQUEST", "minutes")
	}
	stays, _ := r.join("Laptop", nettest.Key(11))
	d, text, err := r.Invite(bg, enrollment.Wish{Name: "Guest", GroupID: "home", StayMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	i, _ := invite.Parse(text)
	if _, err := r.Confirm(bg, d.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10))); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err != nil {
		t.Fatal(err)
	}
	there, _ := r.h.Peers(bg)
	n := slices.IndexFunc(there, func(p netstate.Peer) bool { return p.ID == d.ID })
	if there[n].ExpiresAt == nil || there[n].ExpiresAt.UnixMilli() != d.AccessEndsAt.UnixMilli() {
		t.Fatal("the part that holds the tunnel does not know the end")
	}
	r.advance(time.Hour)
	if err := r.Expire(bg); err != nil {
		t.Fatal(err)
	}
	if r.h.Kernel.Has(d.ID) || !r.h.Kernel.Has(stays.ID) {
		t.Fatal("the wrong device is out")
	}
	back, _, _ := r.Invite(bg, enrollment.Wish{Name: "Again", GroupID: "home"})
	_, err = r.Confirm(bg, back.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10)))
	code(t, err, "CONFLICT", "key-used")
}

func TestRevocationHitsOneDeviceForEver(t *testing.T) {
	r := setup(t)
	lost, addr := r.join("Lost", nettest.Key(10))
	kept, _ := r.join("Kept", nettest.Key(11))
	if err := r.Revoke(bg, lost.ID); err != nil {
		t.Fatal(err)
	}
	if r.h.Kernel.Has(lost.ID) || r.h.Kernel.Path(kept.ID) != "HOME_GATEWAY" {
		t.Fatal("wrong device")
	}
	if _, err := r.At(bg, addr); err == nil {
		t.Fatal("the address still belongs to it")
	}
	n, _, _ := r.Invite(bg, enrollment.Wish{Name: "Back", GroupID: "home"})
	_, err := r.Confirm(bg, n.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10)))
	code(t, err, "CONFLICT", "key-used")
}

func TestRevocationWhileTheHelperIsAway(t *testing.T) {
	r := setup(t)
	d, _ := r.join("Lost", nettest.Key(10))
	r.h.Kernel.Fail("drop", true)
	if r.Revoke(bg, d.ID) == nil {
		t.Fatal("reported as done although the kernel still has it")
	}
	r.h.Kernel.Fail("drop", false)
	for end := time.Now().Add(30 * time.Second); r.h.Kernel.Has(d.ID); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never carried out")
		}
	}
	if err := r.Reconcile(bg, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOldDatabaseCannotReviveADevice(t *testing.T) {
	r := setup(t)
	d, _ := r.join("Lost", nettest.Key(10))
	if err := r.Revoke(bg, d.ID); err != nil {
		t.Fatal(err)
	}
	// Somebody puts an older database back, in which the device is active.
	old := service(t, t.TempDir(), r.h, r.clock)
	if err := old.Store.Do(bg, func(tx *gatewaystore.Tx) error {
		x, err := tx.Invite("Lost", "home", 100, time.Minute, 0)
		return errors.Join(err, tx.BindKey(x.ID, nettest.Key(10)), tx.Activate(x.ID))
	}); err != nil {
		t.Fatal(err)
	}
	hello, err := r.h.Hello(bg)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Reconcile(bg, hello.Revoked); err != nil {
		t.Fatal(err)
	}
	peers, _ := r.h.Peers(bg)
	if len(peers) != 0 {
		t.Fatalf("%v", peers)
	}
	if err := old.Store.Do(bg, func(tx *gatewaystore.Tx) error {
		list, err := tx.Devices()
		if list[0].Status != gatewaystore.Revoked {
			t.Errorf("shown as %s", list[0].Status)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// renew takes a device to the point where only its own answer is missing.
func (r *rig) renew(id, key string) (gatewaystore.Device, invite.Invite) {
	r.t.Helper()
	d, text, err := r.Invite(bg, enrollment.Wish{Replaces: id})
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.Confirm(bg, d.ID, key, netstate.KeyCode(key)); err != nil {
		r.t.Fatal(err)
	}
	i, err := invite.Parse(text)
	if err != nil {
		r.t.Fatal(err)
	}
	return d, i
}

func (r *rig) devices() []gatewaystore.Device {
	r.t.Helper()
	var list []gatewaystore.Device
	if err := r.Store.Do(bg, func(tx *gatewaystore.Tx) (err error) { list, err = tx.Devices(); return err }); err != nil {
		r.t.Fatal(err)
	}
	return list
}

func TestTheOldKeyWorksUntilTheNewOneHasAnswered(t *testing.T) {
	r := setup(t)
	old, _ := r.join("Laptop", nettest.Key(10))
	next, i := r.renew(old.ID, nettest.Key(11))
	if r.h.Kernel.Path(old.ID) != "HOME_GATEWAY" || r.h.Kernel.Path(next.ID) != "none" {
		t.Fatalf("before the answer the old key uses %s and the new one %s", r.h.Kernel.Path(old.ID), r.h.Kernel.Path(next.ID))
	}
	// What the owner changes in between counts.
	if err := r.Store.Do(bg, func(tx *gatewaystore.Tx) error { return tx.Rename(old.ID, "Work laptop") }); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the first answer may get lost
		if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err != nil {
			t.Fatal(err)
		}
	}
	if r.h.Kernel.Has(old.ID) || r.h.Kernel.Path(next.ID) != "HOME_GATEWAY" {
		t.Fatal("the new key did not take over")
	}
	list := r.devices()
	if len(list) != 1 || list[0].Name != "Work laptop" || list[0].PublicKey != nettest.Key(11) || list[0].Status != gatewaystore.Active {
		t.Fatalf("%+v", list)
	}
	d, _, _ := r.Invite(bg, enrollment.Wish{Name: "Back", GroupID: "home"})
	_, err := r.Confirm(bg, d.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10)))
	code(t, err, "CONFLICT", "key-used")
}

func TestAKeyChangeThatFailsCostsNothing(t *testing.T) {
	r := setup(t)
	old, _ := r.join("Laptop", nettest.Key(10))
	_, i := r.renew(old.ID, nettest.Key(11))
	_, _, err := r.Invite(bg, enrollment.Wish{Replaces: old.ID})
	code(t, err, "CONFLICT", "key-change-open")
	r.advance(enrollment.Life)
	if err := r.Expire(bg); err != nil {
		t.Fatal(err)
	}
	_, err = r.Arrived(bg, i.Addresses[0], i.Code())
	code(t, err, "NOT_FOUND", "device")
	if r.h.Kernel.Path(old.ID) != "HOME_GATEWAY" {
		t.Fatal("the device lost its access")
	}
	// It can be tried again, also with the same new key.
	next, i := r.renew(old.ID, nettest.Key(11))
	if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err != nil {
		t.Fatal(err)
	}
	if !r.h.Kernel.Has(next.ID) {
		t.Fatal("the second try did not work")
	}
}

func TestRevocationEndsAlsoTheWayBack(t *testing.T) {
	r := setup(t)
	old, _ := r.join("Lost", nettest.Key(10))
	next, i := r.renew(old.ID, nettest.Key(11))
	if err := r.Revoke(bg, old.ID); err != nil {
		t.Fatal(err)
	}
	if r.h.Kernel.Has(old.ID) || r.h.Kernel.Has(next.ID) {
		t.Fatal("somebody can still get in")
	}
	if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err == nil {
		t.Fatal("a revoked device came back with its new key")
	}
	for _, w := range []enrollment.Wish{{Replaces: old.ID}, {Replaces: next.ID}} {
		_, _, err := r.Invite(bg, w)
		code(t, err, "CONFLICT", "device-not-active")
	}
	_, _, err := r.Invite(bg, enrollment.Wish{Replaces: "dev-none"})
	code(t, err, "NOT_FOUND", "device")
	kept, _ := r.join("Kept", nettest.Key(12))
	_, _, err = r.Invite(bg, enrollment.Wish{Replaces: kept.ID, Name: "Else"})
	code(t, err, "INVALID_REQUEST", "body")
}

// A guest does not win time with another key.
func TestANewKeyKeepsTheEndOfAGuest(t *testing.T) {
	r := setup(t)
	d, text, err := r.Invite(bg, enrollment.Wish{Name: "Guest", GroupID: "home", StayMinutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	i, _ := invite.Parse(text)
	if _, err := r.Confirm(bg, d.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10))); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err != nil {
		t.Fatal(err)
	}
	r.advance(58 * time.Minute)
	next, i := r.renew(d.ID, nettest.Key(11))
	if _, err := r.Arrived(bg, i.Addresses[0], i.Code()); err != nil {
		t.Fatal(err)
	}
	r.advance(2 * time.Minute)
	if err := r.Expire(bg); err != nil {
		t.Fatal(err)
	}
	if r.h.Kernel.Has(next.ID) {
		t.Fatal("the guest is still there")
	}
}

func TestNewKeyStartsFromTheBeginning(t *testing.T) {
	r := setup(t)
	d, addr := r.join("Laptop", nettest.Key(10))
	next := nettest.Key(12)
	if _, err := r.Rotate(bg, d.ID, next, netstate.KeyCode(next)); err != nil {
		t.Fatal(err)
	}
	if got := r.h.Kernel.Path(d.ID); got != "none" {
		t.Fatalf("unconfirmed key uses %s", got)
	}
	if _, err := r.Arrived(bg, addr, r.Who().Code()); err != nil {
		t.Fatal(err)
	}
	if got := r.h.Kernel.Path(d.ID); got != "HOME_GATEWAY" {
		t.Fatal(got)
	}
	_, err := r.Rotate(bg, d.ID, nettest.Key(10), netstate.KeyCode(nettest.Key(10)))
	code(t, err, "CONFLICT", "key-used")
}

func TestConfirmationThatCannotBeAppliedEnds(t *testing.T) {
	r := setup(t)
	d, _, _ := r.Invite(bg, enrollment.Wish{Name: "Laptop", GroupID: "home"})
	r.h.Kernel.Fail("put", true)
	key := nettest.Key(10)
	if _, err := r.Confirm(bg, d.ID, key, netstate.KeyCode(key)); err == nil {
		t.Fatal("success without a tunnel")
	}
	r.h.Kernel.Fail("put", false)
	if _, err := r.Text(bg, d.ID); err == nil {
		t.Fatal("the invitation is still open")
	}
}
