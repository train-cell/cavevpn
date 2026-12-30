package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/wgconf"
)

func pair(t *testing.T) (private, public wgconf.Key) {
	t.Helper()
	_, _ = rand.Read(private[:])
	b, err := curve25519.X25519(private[:], curve25519.Basepoint)
	if err != nil {
		t.Fatal(err)
	}
	copy(public[:], b)
	return private, public
}

// server is a real WireGuard peer on this computer that knows one client.
func server(t *testing.T, private, client wgconf.Key) netip.AddrPort {
	t.Helper()
	dev := device.NewDevice(&noTunnel{closed: make(chan struct{}), events: make(chan tun.Event)}, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(dev.Close)
	if err := dev.IpcSet("private_key=" + hex.EncodeToString(private[:]) + "\nlisten_port=0\npublic_key=" + hex.EncodeToString(client[:]) + "\nallowed_ip=10.0.0.2/32\n"); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	s, err := dev.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(s, "\n") {
		if p, ok := strings.CutPrefix(l, "listen_port="); ok {
			n, _ := strconv.Atoi(p)
			return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(n))
		}
	}
	t.Fatal("no port")
	return netip.AddrPort{}
}

func TestHandshake(t *testing.T) {
	mine, minePublic := pair(t)
	theirs, theirsPublic := pair(t)
	_, stranger := pair(t)
	at := server(t, theirs, minePublic)
	for range 3 {
		time.Sleep(50 * time.Millisecond) // a server drops handshakes that follow too closely
		// A busy machine may lose a datagram. The library asks again after a little more than 5 s.
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		d, err := Handshake(ctx, exits.Spec{PrivateKey: mine, PublicKey: theirsPublic}, at)
		cancel()
		if err != nil || d <= 0 || d > time.Second {
			t.Fatalf("%v %v", d, err)
		}
	}
	// A server with another key, one that does not know us, and nobody at all.
	silent, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	nobody, _ := pair(t)
	for name, c := range map[string]struct {
		s  exits.Spec
		at netip.AddrPort
	}{
		"other key":    {exits.Spec{PrivateKey: mine, PublicKey: stranger}, at},
		"unknown here": {exits.Spec{PrivateKey: nobody, PublicKey: theirsPublic}, at},
		"silent":       {exits.Spec{PrivateKey: mine, PublicKey: theirsPublic}, silent.LocalAddr().(*net.UDPAddr).AddrPort()},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		if d, err := Handshake(ctx, c.s, c.at); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %v %v", name, d, err)
		}
		cancel()
	}
}

// A forged answer has the right shape and the wrong content. It must not end
// the measurement.
func TestForgedAnswerIsNoHandshake(t *testing.T) {
	mine, _ := pair(t)
	_, theirsPublic := pair(t)
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			if n == device.MessageInitiationSize {
				r := make([]byte, device.MessageResponseSize)
				_, _ = rand.Read(r)
				copy(r, []byte{response, 0, 0, 0})
				copy(r[8:12], b[4:8]) // the index of the question
				_, _ = c.WriteTo(r, from)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if d, err := Handshake(ctx, exits.Spec{PrivateKey: mine, PublicKey: theirsPublic}, c.LocalAddr().(*net.UDPAddr).AddrPort()); err == nil {
		t.Errorf("measured %v", d)
	}
}

func TestProbe(t *testing.T) {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	codes := make(chan dnsmessage.RCode, 1)
	asked := make(chan string, 10)
	go func() {
		b := make([]byte, 2048)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil {
				continue
			}
			asked <- m.Questions[0].Name.String()
			m.Response, m.RCode = true, <-codes
			m.Additionals = nil
			r, _ := m.Pack()
			_, _ = c.WriteTo(r, from)
		}
	}()
	at := c.LocalAddr().(*net.UDPAddr).AddrPort()
	for code, works := range map[dnsmessage.RCode]bool{dnsmessage.RCodeSuccess: true, dnsmessage.RCodeNameError: true, dnsmessage.RCodeServerFailure: false, dnsmessage.RCodeRefused: false} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		codes <- code
		if err := probe(ctx, at); (err == nil) != works {
			t.Errorf("%v gives %v", code, err)
		}
		cancel()
	}
	var names []string
	for range len(asked) {
		names = append(names, <-asked)
	}
	slices.Sort(names)
	if len(slices.Compact(names)) != 4 {
		t.Errorf("the same name twice: %v", names)
	}
}

func TestUsers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agent")
	if u, err := Users(dir); err != nil || len(u) != 0 {
		t.Errorf("before the installation: %v %v", u, err)
	}
	for _, id := range []string{"1000", "1001", "1000", "S-1-5-21-1-2-3-1001"} {
		if err := Allow(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"", "ann", "-1", "1000\n0", "../x", "S-1-5-21 1"} {
		if err := Allow(dir, id); !errors.Is(err, ErrUser) {
			t.Errorf("%q gives %v", id, err)
		}
	}
	if u, err := Users(dir); err != nil || !slices.Equal(u, []string{"1000", "1001", "S-1-5-21-1-2-3-1001"}) {
		t.Errorf("%v %v", u, err)
	}
	// Windows keeps rights in another place, and Go answers 0777 there.
	if st, err := os.Stat(dir); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
		t.Errorf("the folder is open: %v %v", st, err)
	}
}

func TestClocks(t *testing.T) {
	a, err := bootID()
	if b, err2 := bootID(); err != nil || err2 != nil || a == "" || a != b {
		t.Errorf("%q %q %v %v", a, b, err, err2)
	}
	before := sinceBoot()
	time.Sleep(20 * time.Millisecond)
	if d := sinceBoot() - before; before <= 0 || d < 15*time.Millisecond || d > 5*time.Second {
		t.Errorf("%v later is %v", 20*time.Millisecond, d)
	}
}

func TestManagedProfileOfTheAdministrator(t *testing.T) {
	dir, file := filepath.Join(t.TempDir(), "agent"), filepath.Join(t.TempDir(), "office.json")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := Managed(dir); p != nil || err != nil {
		t.Fatalf("without one: %v, %v", p, err)
	}
	write(`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"tunnel","failureMode":"strict"}`)
	if err := Manage(dir, file); err != nil {
		t.Fatal(err)
	}
	p, err := Managed(dir)
	if err != nil || p == nil || p.DisplayName != "Office" || p.FailureMode != "strict" {
		t.Fatalf("%+v, %v", p, err)
	}
	// A wrong file leaves the one that works.
	write(`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"tunnel","failureMode":"off"}`)
	var wrong *engine.ManagedError
	if err := Manage(dir, file); !errors.As(err, &wrong) || wrong.Field != "failureMode" {
		t.Errorf("%v", err)
	}
	if err := Manage(dir, file+".missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%v", err)
	}
	if p, err := Managed(dir); err != nil || p == nil {
		t.Fatalf("gone: %v", err)
	}
	// A damaged one must not count as none.
	if err := os.WriteFile(filepath.Join(dir, managedFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := Managed(dir); p != nil || !errors.Is(err, ErrManaged) {
		t.Errorf("damaged: %v, %v", p, err)
	}
	if err := errors.Join(Unmanage(dir), Unmanage(dir)); err != nil {
		t.Fatal(err)
	}
	if p, err := Managed(dir); p != nil || err != nil {
		t.Errorf("after taking it away: %v, %v", p, err)
	}
}

// While applications wait, an exit given by name is looked up at the servers of
// the held tunnel, for both kinds of address. The system is not asked instead.
func TestLookupAtTheServersOfTheTunnel(t *testing.T) {
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	v4, v6 := netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("2001:db8::2")
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil {
				continue
			}
			m.Response, m.Additionals = true, nil
			q := m.Questions[0]
			h := dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 60}
			switch {
			case q.Name.String() != "exit.example.":
				m.RCode = dnsmessage.RCodeNameError
			case q.Type == dnsmessage.TypeA:
				m.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AResource{A: v4.As4()}}}
			default:
				m.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AAAAResource{AAAA: v6.As16()}}}
			}
			r, _ := m.Pack()
			_, _ = c.WriteTo(r, from)
		}
	}()
	at := []netip.AddrPort{c.LocalAddr().(*net.UDPAddr).AddrPort()}
	found, err := lookupAt(t.Context(), "exit.example", at)
	if err != nil || !slices.Equal(found, []netip.Addr{v4, v6}) {
		t.Errorf("%v %v", found, err)
	}
	// The system knows this name. The server of the tunnel does not.
	if found, err := lookupAt(t.Context(), "localhost", at); err == nil {
		t.Errorf("the system was asked: %v", found)
	}
}
