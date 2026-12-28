package darwin

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun/tuntest"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"

	"github.com/train-cell/cavevpn/internal/platform"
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
	if err != nil || s.handshake.IsZero() || s.tx == 0 || s.endpoint != toB.Endpoint {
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
