package darwin

import (
	"bytes"
	"encoding/hex"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun/tuntest"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

// Two tunnels talk to each other inside this process, over ordinary sockets on
// the loopback card. No link, route or setting of the computer is involved.
func TestTunnelCarriesPackets(t *testing.T) {
	lo, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Skip(err)
	}
	keyA, _ := wgtypes.GeneratePrivateKey()
	keyB, _ := wgtypes.GeneratePrivateKey()
	psk, _ := wgtypes.GenerateKey()
	pubA, pubB := keyA.PublicKey(), keyB.PublicKey()
	tunA, tunB := tuntest.NewChannelTUN(), tuntest.NewChannelTUN()
	a, b := newUserspace(tunA.TUN(), 1), newUserspace(tunB.TUN(), 2)
	defer a.close()
	defer b.close()

	ipA, ipB := netip.MustParseAddr("10.9.0.1"), netip.MustParseAddr("10.9.0.2")
	plan := func(priv, pub []byte, peer netip.Addr, port int) *platform.Tunnel {
		return &platform.Tunnel{PrivateKey: priv, PublicKey: pub, PresharedKey: psk[:], Keepalive: time.Second,
			Endpoint:   netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)),
			AllowedIPs: []netip.Prefix{netip.PrefixFrom(peer, 32)}}
	}
	if err := b.configure(plan(keyB[:], pubA[:], ipA, 9), lo.Index); err != nil {
		t.Fatal(err)
	}
	port := b.bind.v4.LocalAddr().(*net.UDPAddr).Port
	toB := plan(keyA[:], pubB[:], ipB, port)
	if err := a.configure(toB, lo.Index); err != nil {
		t.Fatal(err)
	}

	send := func(when string) {
		t.Helper()
		ping := tuntest.Ping(ipB, ipA)
		tunA.Outbound <- ping
		select {
		case got := <-tunB.Inbound:
			if !bytes.Equal(got, ping) {
				t.Fatalf("%s: another packet arrived", when)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: nothing arrived", when)
		}
	}
	send("first")
	s, err := a.stats()
	if err != nil || s.handshake.IsZero() || s.tx == 0 || s.endpoint != toB.Endpoint || !local.SameTunnel(toB, s.own, s.peers...) {
		t.Fatalf("%+v %v", s, err)
	}
	if err := a.configure(toB, lo.Index); err != nil {
		t.Fatal(err)
	}
	if again, _ := a.stats(); !again.handshake.Equal(s.handshake) {
		t.Error("the same settings started a new session")
	}
	if err := a.moveTo(0); err != nil { // another card
		t.Fatal(err)
	}
	send("after the card changed")
	if err := a.dropStaged(); err != nil {
		t.Fatal(err)
	}
	if again, _ := a.stats(); !again.handshake.Equal(s.handshake) {
		t.Error("a running session was dropped")
	}
	// Another key of our own ends the session, so its handshake proves nothing.
	keyC, _ := wgtypes.GeneratePrivateKey()
	toB.PrivateKey = keyC[:]
	if err := a.configure(toB, lo.Index); err != nil {
		t.Fatal(err)
	}
	if after, _ := a.stats(); !after.handshake.IsZero() {
		t.Error("the handshake of the old key still counts")
	}
}

// An exit that somebody put beside ours is seen, and the same settings remove it.
func TestASecondExitIsRemoved(t *testing.T) {
	lo, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Skip(err)
	}
	own, _ := wgtypes.GeneratePrivateKey()
	exit, _ := wgtypes.GeneratePrivateKey()
	pub := exit.PublicKey()
	u := newUserspace(tuntest.NewChannelTUN().TUN(), 1)
	defer u.close()
	plan := &platform.Tunnel{PrivateKey: own[:], PublicKey: pub[:], Endpoint: netip.MustParseAddrPort("127.0.0.1:9")}
	same := func() bool {
		t.Helper()
		if err := u.configure(plan, lo.Index); err != nil {
			t.Fatal(err)
		}
		s, err := u.stats()
		return err == nil && local.SameTunnel(plan, s.own, s.peers...)
	}
	if !same() {
		t.Fatal("the tunnel is not as planned")
	}
	for range 20 { // the library lists them in any order
		other, _ := wgtypes.GeneratePrivateKey()
		earlier := other.PublicKey()
		if err := u.dev.IpcSet("public_key=" + hex.EncodeToString(earlier[:]) + "\n"); err != nil {
			t.Fatal(err)
		}
		if s, _ := u.stats(); local.SameTunnel(plan, s.own, s.peers...) {
			t.Fatal("two exits passed as one")
		}
		if !same() {
			t.Fatal("the other exit is still there")
		}
	}
}

// What an application sent to a silent exit must not leave with the first
// handshake of a held tunnel.
func TestDropStaged(t *testing.T) {
	lo, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Skip(err)
	}
	silent, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	keyA, _ := wgtypes.GeneratePrivateKey()
	keyB, _ := wgtypes.GeneratePrivateKey()
	pubA, pubB := keyA.PublicKey(), keyB.PublicKey()
	tunA, tunB := tuntest.NewChannelTUN(), tuntest.NewChannelTUN()
	a, b := newUserspace(tunA.TUN(), 1), newUserspace(tunB.TUN(), 2)
	defer a.close()
	defer b.close()
	ipA, ipB := netip.MustParseAddr("10.9.0.1"), netip.MustParseAddr("10.9.0.2")
	mk := func(priv, pub []byte, peer netip.Addr, port int) *platform.Tunnel {
		return &platform.Tunnel{PrivateKey: priv, PublicKey: pub, Keepalive: time.Second,
			Endpoint: netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)), AllowedIPs: []netip.Prefix{netip.PrefixFrom(peer, 32)}}
	}
	port := silent.LocalAddr().(*net.UDPAddr).Port
	if err := a.configure(mk(keyA[:], pubB[:], ipB, port), lo.Index); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		tunA.Outbound <- tuntest.Ping(ipB, ipA)
	}
	time.Sleep(100 * time.Millisecond)
	if err := a.dropStaged(); err != nil {
		t.Fatal(err)
	}
	// The exit answers from now on.
	if err := b.configure(mk(keyB[:], pubA[:], ipA, 9), lo.Index); err != nil {
		t.Fatal(err)
	}
	if err := a.configure(mk(keyA[:], pubB[:], ipB, b.bind.v4.LocalAddr().(*net.UDPAddr).Port), lo.Index); err != nil {
		t.Fatal(err)
	}
	select {
	case <-tunB.Inbound:
		t.Fatal("an old packet left with the first handshake")
	case <-time.After(7 * time.Second): // longer than WireGuard waits to try again
	}
	if s, _ := a.stats(); s.handshake.IsZero() {
		t.Error("no handshake, so this proved nothing")
	}
}
