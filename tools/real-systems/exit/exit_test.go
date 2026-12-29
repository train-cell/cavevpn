package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
)

func TestOnlyRunsOnAHostedMachine(t *testing.T) {
	for _, env := range []map[string]string{{}, {"GITHUB_ACTIONS": "true"}, {"RUNNER_ENVIRONMENT": "github-hosted"},
		{"GITHUB_ACTIONS": "true", "RUNNER_ENVIRONMENT": "self-hosted"}, {"GITHUB_ACTIONS": "1", "RUNNER_ENVIRONMENT": "github-hosted"}} {
		if err := refuse(func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), "GITHUB_ACTIONS") {
			t.Errorf("%v: %v", env, err)
		}
	}
	if err := refuse(func(k string) string {
		return map[string]string{"GITHUB_ACTIONS": "true", "RUNNER_ENVIRONMENT": "github-hosted"}[k]
	}); err != nil {
		t.Error(err)
	}
}

func TestTheSinkCountsAndIsSilent(t *testing.T) {
	r, w := io.Pipe()
	ctx, stop := context.WithCancel(t.Context())
	l, err := net.Listen("tcp4", "127.0.0.1:0") // a port that is free
	if err != nil {
		t.Fatal(err)
	}
	at := l.Addr().String()
	l.Close()
	ended := make(chan error, 1)
	go func() { ended <- serveSink(ctx, at, w); w.Close() }()
	lines := json.NewDecoder(r)
	got := taken{Connections: -1} // nothing was read yet, so the first wait is one
	until := func(want taken) {
		t.Helper()
		for got != want {
			if err := lines.Decode(&got); err != nil {
				t.Fatalf("%v, the last line was %+v, want %+v", err, got, want)
			}
		}
	}
	until(taken{})
	var open []net.Conn
	for range 3 {
		c, err := net.Dial("tcp4", at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("12345")); err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
	}
	until(taken{Connections: 3, Open: 3, Bytes: 15})
	_ = open[0].SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if n, err := open[0].Read(make([]byte, 10)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("it says something: %d bytes, %v", n, err)
	}
	u, err := net.Dial("udp4", at)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if _, err := u.Write([]byte("?")); err != nil {
		t.Fatal(err)
	}
	for _, c := range open {
		c.Close()
	}
	until(taken{Connections: 3, Bytes: 15, Datagrams: 1})
	stop()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

// cable joins two cards inside this process.
type cable struct{ in, out chan []byte }

func newCable() (a, b cable) {
	x, y := make(chan []byte, 1024), make(chan []byte, 1024)
	return cable{x, y}, cable{y, x}
}

func (c cable) Read() ([]byte, error) { return <-c.in, nil }
func (c cable) Write(f []byte) error {
	select {
	case c.out <- append([]byte(nil), f...):
		return nil
	default:
		return errors.New("full")
	}
}

func get(t *testing.T, dial func(context.Context, string, string) (net.Conn, error), url string) string {
	t.Helper()
	c := http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}, Timeout: 10 * time.Second}
	r, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// A computer made of a second IP stack joins the network, first without and then
// with a tunnel. No card, route or socket of this computer is involved.
// The address in the loop cannot be reached here, so this only shows that it goes on
// and that it calls nobody else.
func TestCallsOnlyWhereNobodyIs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	for _, to := range []string{"192.0.2.1:9", "8.8.8.8:53", "localhost:9", "198.51.100.10"} {
		if err := callOut(ctx, to, time.Millisecond); err == nil {
			t.Errorf("it calls %s", to)
		}
	}
}

func TestTheOtherComputer(t *testing.T) {
	here, there := newCable()
	at := netip.AddrPortFrom(exitV4, 51820)
	dir := t.TempDir()
	k, err := keysIn(dir, at)
	if err != nil {
		t.Fatal(err)
	}
	o, err := newOutside(there, at)
	if err != nil {
		t.Fatal(err)
	}
	seen := newRecord()
	dev, err := startExit(o.bind(), k, at.Port(), seen)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { dev.Close() }()

	pc, err := newStack(here, "\x02\x00\x00\x00\x77\x02", netip.MustParsePrefix("172.31.77.2/24"), netip.MustParsePrefix("fd77::2/64"))
	if err != nil {
		t.Fatal(err)
	}
	lan4, _ := tcpip.NewSubnet(tcpip.AddrFrom4([4]byte{172, 31, 77, 0}), tcpip.MaskFromBytes([]byte{255, 255, 255, 0}))
	lan6, _ := tcpip.NewSubnet(tcpip.AddrFromSlice(netip.MustParseAddr("fd77::").AsSlice()), tcpip.MaskFromBytes(net.CIDRMask(64, 128)))
	pc.SetRouteTable([]tcpip.Route{{Destination: lan4, NIC: 1}, {Destination: lan6, NIC: 1},
		{Destination: header.IPv4EmptySubnet, NIC: 1, Gateway: tcpip.AddrFromSlice(routerV4.AsSlice())},
		{Destination: header.IPv6EmptySubnet, NIC: 1, Gateway: tcpip.AddrFromSlice(routerV6.AsSlice())}})
	open := func(ctx context.Context, _, a string) (net.Conn, error) {
		return dialOn(ctx, pc, netip.MustParseAddrPort(a))
	}
	for url, want := range map[string]string{
		"http://203.0.113.1/":         "outside 172.31.77.2",
		"http://198.51.100.10/":       "outside 172.31.77.2",
		"http://[2001:db8:100::10]/x": "outside fd77::2",
	} {
		if got := get(t, open, url); got != want {
			t.Errorf("%s: %q", url, got)
		}
	}

	for _, a := range []netip.Addr{webV4, webV6} {
		proto, host := ipv4.ProtocolNumber, tcpip.AddrFromSlice(a.AsSlice())
		if a.Is6() {
			proto = ipv6.ProtocolNumber
		}
		c, err := gonet.DialUDP(pc, nil, &tcpip.FullAddress{NIC: 1, Addr: host, Port: echoPort}, proto)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		b := make([]byte, 100)
		if _, err := c.Write([]byte("?")); err != nil {
			t.Fatal(err)
		}
		if n, err := c.Read(b); err != nil || string(b[:n]) != "outside" {
			t.Errorf("%s: %q %v", a, b[:n], err)
		}
		_ = c.Close()
	}

	client := func() (*device.Device, *netstack.Net) {
		tn, n, err := netstack.CreateNetTUN([]netip.Addr{clientV4.Addr(), clientV6.Addr()}, nil, tunnelMTU)
		if err != nil {
			t.Fatal(err)
		}
		d := device.NewDevice(tn, &stackBind{s: pc, local: netip.MustParseAddr("172.31.77.2")}, device.NewLogger(device.LogLevelSilent, ""))
		if err := d.IpcSet("private_key=" + hex.EncodeToString(k.Client) + "\npublic_key=" + hex.EncodeToString(public(k.Server)) +
			"\npreshared_key=" + hex.EncodeToString(k.Shared) + "\nendpoint=" + at.String() + "\nallowed_ip=0.0.0.0/0\nallowed_ip=::/0\n"); err != nil {
			t.Fatal(err)
		}
		if err := d.Up(); err != nil {
			t.Fatal(err)
		}
		return d, n
	}
	d, n := client()
	for url, want := range map[string]string{
		"http://198.51.100.10/":      "inside 10.77.201.2",
		"http://[2001:db8:100::10]/": "inside fd77:0:201::2",
	} {
		if got := get(t, n.DialContext, url); got != want {
			t.Errorf("%s: %q", url, got)
		}
	}
	if got := get(t, n.DialContext, "http://198.51.100.10/bytes/300000"); len(got) != 300000 {
		t.Errorf("%d of 300000 bytes", len(got))
	}
	for _, server := range []netip.Addr{insideV4, insideV6} {
		c, err := n.DialUDPAddrPort(netip.AddrPort{}, netip.AddrPortFrom(server, 53))
		if err != nil {
			t.Fatal(err)
		}
		if got := lookup(t, c, "n1.where.test.", dnsmessage.TypeA); !strings.Contains(got, "198 51 100 10") {
			t.Errorf("%s says %s", server, got)
		}
		if got := lookup(t, c, "cavevpn-1.example.com.", dnsmessage.TypeA); !strings.Contains(got, "NameError") {
			t.Errorf("%s says %s", server, got)
		}
		_ = c.Close()
	}
	w := httptest.NewRecorder()
	seen.ServeHTTP(w, nil)
	var r struct{ Packets, Names map[string]int }
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Packets["tcp 10.77.201.2 > 198.51.100.10:80"] == 0 || r.Packets["udp fd77:0:201::2 > [fd77:0:201::1]:53"] == 0 || r.Names["n1.where.test."] != 2 {
		t.Errorf("seen: %v", r)
	}

	// The exit restarts with the same keys, and the client finds it again.
	dev.Close()
	again, err := keysIn(dir, at)
	if err != nil || string(again.Server) != string(k.Server) {
		t.Fatalf("other keys after the restart: %v", err)
	}
	if dev, err = startExit(o.bind(), again, at.Port(), seen); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, n = client()
	defer d.Close()
	if got := get(t, n.DialContext, "http://198.51.100.10/"); got != "inside 10.77.201.2" {
		t.Errorf("after the restart: %q", got)
	}
}

func dialOn(ctx context.Context, s *stack.Stack, to netip.AddrPort) (net.Conn, error) {
	proto := ipv4.ProtocolNumber
	if to.Addr().Is6() {
		proto = ipv6.ProtocolNumber
	}
	return gonet.DialContextTCP(ctx, s, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFromSlice(to.Addr().AsSlice()), Port: to.Port()}, proto)
}

func lookup(t *testing.T, c net.Conn, name string, kind dnsmessage.Type) string {
	t.Helper()
	b, err := (&dnsmessage.Message{Header: dnsmessage.Header{ID: 7}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: kind, Class: dnsmessage.ClassINET}}}).Pack()
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write(b); err != nil {
		t.Fatal(err)
	}
	b = make([]byte, 1500)
	n, err := c.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	var m dnsmessage.Message
	if err := m.Unpack(b[:n]); err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("[", " ", "]", " ", ",", " ", "  ", " ").Replace(m.GoString()) + aRecord(m)
}

func aRecord(m dnsmessage.Message) string {
	for _, a := range m.Answers {
		if r, ok := a.Body.(*dnsmessage.AResource); ok {
			b, _ := json.Marshal(r.A)
			return strings.NewReplacer("[", "", "]", "", ",", " ").Replace(string(b))
		}
	}
	return ""
}

func TestTheClientGetsAWholeFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	if _, err := keysIn(dir, netip.MustParseAddrPort("203.0.113.1:51820")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "client.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`PrivateKey = \S{44}`, `PublicKey = \S{44}`, `PresharedKey = \S{44}`, `Endpoint = 203\.0\.113\.1:51820`, `Address = 10\.77\.201\.2/32, fd77:0:201::2/128`, `DNS = 10\.77\.201\.1, fd77:0:201::1`} {
		if !regexp.MustCompile(`(?m)^` + line + `$`).Match(b) {
			t.Errorf("no line like %s", line)
		}
	}
}

func TestDescribe(t *testing.T) {
	udp := make([]byte, 28)
	udp[0], udp[9] = 0x45, 17
	copy(udp[12:], []byte{10, 77, 201, 2, 198, 51, 100, 10})
	binary.BigEndian.PutUint16(udp[22:], 9999)
	for _, c := range []struct {
		p    []byte
		want string
	}{{udp, "udp 10.77.201.2 > 198.51.100.10:9999"}, {udp[:20], "udp 10.77.201.2 > 198.51.100.10"}, {nil, ""}, {make([]byte, 40), ""}, {udp[:3], ""}} {
		if got := describe(c.p); got != c.want {
			t.Errorf("%x: %q", c.p, got)
		}
	}
}
