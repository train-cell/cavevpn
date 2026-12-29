//go:build !windows

package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
)

// The test binary plays the relay when it is started like the agent would be.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "dns-relay" {
		os.Exit(Main(os.Args[2:], os.Stdin, os.Stdout))
	}
	code := m.Run()
	if self != "" {
		os.RemoveAll(filepath.Dir(self))
	}
	os.Exit(code)
}

var self string

// program is this test binary at a place the unprivileged account can read.
func program(t testing.TB) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		return exe
	}
	if self == "" {
		b, err := os.ReadFile(exe)
		dir, err2 := os.MkdirTemp("", "relay")
		if err = errors.Join(err, err2, os.Chmod(dir, 0o755), os.WriteFile(filepath.Join(dir, "agent"), b, 0o755)); err != nil {
			t.Fatal(err)
		}
		self = filepath.Join(dir, "agent")
	}
	return self
}

func account(t testing.TB) *Account {
	if os.Geteuid() != 0 {
		return nil
	}
	a, err := FindAccount("cavevpn-dns", "nobody")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func index(rules ...string) *dns.Index {
	var b dns.Builder
	for _, r := range rules {
		n, below := strings.CutPrefix(r, "*.")
		b.Add(n, below)
	}
	return b.Build()
}

func name(s string) dnsmessage.Name { return dnsmessage.MustNewName(s) }

func question(id uint16, n string, typ dnsmessage.Type, edns, cd bool) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true, CheckingDisabled: cd, AuthenticData: true})
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{Name: name(n), Type: typ, Class: dnsmessage.ClassINET})
	if edns {
		_ = b.StartAdditionals()
		var h dnsmessage.ResourceHeader
		_ = h.SetEDNS0(4096, 0, true)
		_ = b.OPTResource(h, dnsmessage.OPTResource{Options: []dnsmessage.Option{{Code: 10, Data: []byte("cookie12")}}})
	}
	out, err := b.Finish()
	if err != nil {
		panic(err)
	}
	return out
}

// upstream is a resolver whose answers the test controls completely.
type upstream struct {
	addr netip.AddrPort
	seen atomic.Int64
	last atomic.Pointer[[]byte]
}

func wireName(s string) (b []byte) {
	for _, l := range strings.Split(strings.TrimSuffix(s, "."), ".") {
		if l != "" {
			b = append(append(b, byte(len(l))), l...)
		}
	}
	return append(b, 0)
}

func (u *upstream) answer(q []byte) []byte {
	u.seen.Add(1)
	c := append([]byte(nil), q...)
	u.last.Store(&c)
	var p dnsmessage.Parser
	h, _ := p.Start(q)
	qu, _ := p.Question()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, RecursionDesired: true, RecursionAvailable: true,
		CheckingDisabled: h.CheckingDisabled, AuthenticData: true, Truncated: strings.HasPrefix(qu.Name.String(), "big.")})
	_ = b.StartQuestions()
	_ = b.Question(qu)
	_ = b.StartAnswers()
	rh := dnsmessage.ResourceHeader{Name: qu.Name, Class: qu.Class, TTL: 60}
	raw := func(typ dnsmessage.Type, data []byte) {
		_ = b.UnknownResource(rh, dnsmessage.UnknownResource{Type: typ, Data: data})
	}
	switch first, _, _ := strings.Cut(strings.ToLower(qu.Name.String()), "."); first {
	case "cname":
		_ = b.CNAMEResource(rh, dnsmessage.CNAMEResource{CNAME: name("ok.example.")})
		_ = b.CNAMEResource(rh, dnsmessage.CNAMEResource{CNAME: name("X.Bad.example.")})
	case "dname":
		raw(typeDNAME, wireName("bad.example"))
	case "https":
		raw(typeHTTPS, append([]byte{0, 0}, wireName("bad.example")...))
	case "svcb":
		raw(typeSVCB, append(append([]byte{0, 1}, wireName("bad.example")...), 0, 3, 0, 2, 1, 187))
	case "self":
		raw(typeHTTPS, append([]byte{0, 1, 0}, 0, 3, 0, 2, 1, 187))
	case "broken":
		raw(typeHTTPS, []byte{0, 1, 63, 'x'})
	default:
		_ = b.AResource(rh, dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}})
		raw(46, []byte("signature")) // a type the relay knows nothing about
	}
	out, err := b.Finish()
	if err != nil {
		panic(err)
	}
	return out
}

func startUpstream(t testing.TB) *upstream {
	t.Helper()
	u := &upstream{}
	var c *net.UDPConn
	var ln net.Listener
	// A port that is free for UDP can be taken for TCP.
	for try := 1; ln == nil; try++ {
		var err error
		if c, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}); err != nil {
			t.Fatal(err)
		}
		u.addr = c.LocalAddr().(*net.UDPAddr).AddrPort()
		if ln, err = net.Listen("tcp", u.addr.String()); err != nil {
			c.Close()
			if try == 20 {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() { c.Close(); ln.Close() })
	go func() {
		b := make([]byte, 4096)
		for {
			n, from, err := c.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			_, _ = c.WriteToUDPAddrPort(u.answer(b[:n]), from)
		}
	}()
	go func() {
		for {
			tc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer tc.Close()
				for {
					q, err := frame(tc)
					if err != nil {
						return
					}
					a := u.answer(q)
					_, _ = tc.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(a))), a...))
				}
			}()
		}
	}()
	return u
}

// The system knows which ports are free for UDP and not whether TCP may have
// them too. With many of them taken, some choices are wrong.
func TestAnyFreePortIsFreeForBoth(t *testing.T) {
	for range 200 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
	}
	for i := range 1000 {
		s, err := Bind(0, netip.MustParseAddr("127.0.0.1"))
		if err != nil {
			t.Fatalf("try %d: %v", i, err)
		}
		s.Close()
	}
}

func startRelay(t testing.TB) (*Process, *Sockets) {
	t.Helper()
	s, err := Bind(0, netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	p, err := Start(Options{Command: []string{program(t), "dns-relay"}, Sockets: s, Account: account(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p, s
}

func apply(t testing.TB, p *Process, s Setup) {
	t.Helper()
	if err := p.Apply(context.Background(), s); err != nil {
		t.Fatal(err)
	}
}

func ask(t testing.TB, network string, to netip.AddrPort, q []byte, wait time.Duration) []byte {
	t.Helper()
	c, err := net.Dial(network, to.String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(wait))
	if network == "tcp" {
		_, _ = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...))
		b, err := frame(c)
		if err != nil {
			return nil
		}
		return b
	}
	_, _ = c.Write(q)
	b := make([]byte, 65535)
	n, err := c.Read(b)
	if err != nil {
		return nil
	}
	return b[:n]
}

func isBlocked(t testing.TB, b []byte) bool {
	t.Helper()
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil {
		t.Fatalf("unreadable answer: %v", err)
	}
	return m.RCode == dnsmessage.RCodeNameError
}

func TestRelay(t *testing.T) {
	up := startUpstream(t)
	p, s := startRelay(t)
	apply(t, p, Setup{Backend: up.addr, Lists: map[string]*dns.Index{dns.Ads: index("*.bad.example"), dns.Personal: index("mine.example")},
		Exceptions: []dns.Exception{{Domain: "cname.shop.example", Categories: []string{dns.Ads}, Until: time.Now().Add(time.Minute)}}})
	for _, network := range []string{"udp", "tcp"} {
		for _, to := range s.Addrs {
			for _, tc := range []struct {
				name    string
				typ     dnsmessage.Type
				blocked bool
			}{
				{"fine.example.", 1, false}, {"BAD.example.", 1, true}, {"a.b.bad.Example.", 28, true}, {"notbad.example.", 1, false},
				{"mine.example.", 16, true}, {"below.mine.example.", 1, false},
				{"cname.other.example.", 1, true}, {"dname.other.example.", 1, true}, {"https.other.example.", 65, true}, {"svcb.other.example.", 64, true},
				{"self.other.example.", 65, false}, {"cname.shop.example.", 1, false},
				{dns.CheckBlocked + ".", 1, true}, {dns.CheckAllowed + ".", 1, false},
			} {
				q := question(4242, tc.name, tc.typ, true, true)
				a := ask(t, network, to, q, 3*time.Second)
				if a == nil {
					t.Fatalf("%s %s: no answer", network, tc.name)
				}
				if got := isBlocked(t, a); got != tc.blocked {
					t.Errorf("%s %v %s: blocked=%v, want %v", network, to.Addr(), tc.name, got, tc.blocked)
				}
				if binary.BigEndian.Uint16(a) != 4242 {
					t.Errorf("%s: wrong ID", tc.name)
				}
				if !tc.blocked && !bytes.Equal(a[2:], up.answer(q)[2:]) {
					t.Errorf("%s %s: the answer was changed on the way", network, tc.name)
				}
				if !tc.blocked && !bytes.Equal((*up.last.Load())[2:], q[2:]) {
					t.Errorf("%s %s: the question was changed on the way", network, tc.name)
				}
			}
		}
	}
	tot, err := p.Totals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Per network and address: 12 names of people, of which 6 lead to ads and
	// one is personal. The two built-in checks are not counted.
	n := uint64(2 * len(s.Addrs))
	if tot.Queries != 12*n || tot.Blocked[dns.Ads] != 6*n || tot.Blocked[dns.Personal] != n || tot.Blocked[dns.Malware] != 0 || tot.Dropped != 0 {
		t.Errorf("totals %+v for %d rounds", tot, n)
	}
}

func TestBlockedAnswerIsComplete(t *testing.T) {
	q := dnsmessage.Question{Name: name("Ad.Example."), Type: 1, Class: 1}
	for _, edns := range []bool{true, false} {
		b, err := blockedAnswer(nil, dnsmessage.Header{ID: 7, RecursionDesired: true, CheckingDisabled: true}, q, edns, false)
		var m dnsmessage.Message
		if err != nil || m.Unpack(b) != nil {
			t.Fatal("not a message")
		}
		if m.ID != 7 || !m.Response || !m.RecursionAvailable || m.AuthenticData || !m.CheckingDisabled || m.RCode != dnsmessage.RCodeNameError || m.Questions[0] != q {
			t.Fatalf("header %+v", m.Header)
		}
		if len(m.Authorities) != 1 || m.Authorities[0].Header.TTL != blockedTTL || (len(m.Additionals) == 1) != edns {
			t.Fatalf("sections %+v", m)
		}
		if edns {
			o := m.Additionals[0].Body.(*dnsmessage.OPTResource).Options
			if len(o) != 1 || o[0].Code != 15 || !bytes.Equal(o[0].Data, []byte{0, 15}) {
				t.Fatalf("extended error %+v", o)
			}
		}
	}
}

// What the relay cannot check it does not pass on, and it does not make up an
// answer either.
func TestUncheckableMessagesGetNoAnswer(t *testing.T) {
	up := startUpstream(t)
	p, s := startRelay(t)
	apply(t, p, Setup{Backend: up.addr, Lists: map[string]*dns.Index{dns.Ads: index("*.bad.example")}})
	good := question(1, "fine.example.", 1, false, false)
	two := append(append([]byte(nil), good...), wireName("bad.example")...)
	two = append(two, 0, 1, 0, 1)
	two[5] = 2
	notify := append([]byte(nil), good...)
	notify[2] |= 4 << 3
	response := append([]byte(nil), good...)
	response[2] |= 0x80
	for what, b := range map[string][]byte{"two questions": two, "another opcode": notify, "a response": response, "cut off": good[:20], "no header": good[:5]} {
		before := up.seen.Load()
		if a := ask(t, "udp", s.Addrs[0], b, 150*time.Millisecond); a != nil {
			t.Errorf("%s got an answer", what)
		}
		if up.seen.Load() != before {
			t.Errorf("%s reached the resolver", what)
		}
	}
	if a := ask(t, "udp", s.Addrs[0], question(1, "broken.example.", 65, false, false), 150*time.Millisecond); a != nil {
		t.Error("an answer that could not be checked was delivered")
	}
}

func TestNoResolverMeansNoAnswer(t *testing.T) {
	p, s := startRelay(t)
	q := question(1, "fine.example.", 1, false, false)
	if a := ask(t, "udp", s.Addrs[0], q, 150*time.Millisecond); a != nil {
		t.Fatal("answered before it had rules")
	}
	up := startUpstream(t)
	apply(t, p, Setup{Backend: up.addr})
	if a := ask(t, "udp", s.Addrs[0], q, 3*time.Second); a == nil {
		t.Fatal("no answer with a resolver")
	}
	apply(t, p, Setup{})
	if a := ask(t, "udp", s.Addrs[0], q, 150*time.Millisecond); a != nil {
		t.Fatal("answered without a resolver")
	}
	if err := p.Apply(context.Background(), Setup{Backend: netip.MustParseAddrPort("192.0.2.1:53")}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a resolver on the network was accepted: %v", err)
	}
}

func TestBadRulesKeepTheGoodOnes(t *testing.T) {
	up := startUpstream(t)
	p, s := startRelay(t)
	apply(t, p, Setup{Backend: up.addr, Lists: map[string]*dns.Index{dns.Malware: index("*.bad.example")}})
	damaged := append([]byte(nil), index("*.other.example").Bytes()...)
	damaged[len(damaged)-1] ^= 1
	if _, err := p.call(context.Background(), frameList, damaged); !errors.Is(err, ErrRefused) {
		t.Fatalf("damaged list: %v", err)
	}
	if _, err := p.call(context.Background(), frameSetup, []byte(`{"lists":{"malware":"nobody-has-this"}}`)); !errors.Is(err, ErrRefused) {
		t.Fatalf("unknown list: %v", err)
	}
	if a := ask(t, "udp", s.Addrs[0], question(1, "bad.example.", 1, false, false), 3*time.Second); a == nil || !isBlocked(t, a) {
		t.Fatal("the good list was lost")
	}
}

func TestExceptionEndsByItself(t *testing.T) {
	up := startUpstream(t)
	p, s := startRelay(t)
	apply(t, p, Setup{Backend: up.addr, Lists: map[string]*dns.Index{dns.Ads: index("*.bad.example")},
		Exceptions: []dns.Exception{{Domain: "bad.example", Categories: []string{dns.Ads}, Until: time.Now().Add(700 * time.Millisecond)}}})
	q := question(1, "bad.example.", 1, false, false)
	if a := ask(t, "udp", s.Addrs[0], q, 3*time.Second); a == nil || isBlocked(t, a) {
		t.Fatal("the exception does not work")
	}
	time.Sleep(800 * time.Millisecond)
	if a := ask(t, "udp", s.Addrs[0], q, 3*time.Second); a == nil || !isBlocked(t, a) {
		t.Fatal("the exception did not end")
	}
}

// The agent keeps the sockets, so the port is never free for another program
// and a new relay continues where the old one died.
func TestPortSurvivesTheRelay(t *testing.T) {
	up := startUpstream(t)
	p, s := startRelay(t)
	set := Setup{Backend: up.addr, Lists: map[string]*dns.Index{dns.Ads: index("*.bad.example")}}
	apply(t, p, set)
	_ = p.cmd.Process.Kill()
	select {
	case <-p.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("nobody noticed that the relay died")
	}
	if err := p.Apply(context.Background(), set); !errors.Is(err, ErrGone) {
		t.Fatalf("apply after death: %v", err)
	}
	if _, err := Bind(s.Addrs[0].Port(), s.Addrs[0].Addr()); !errors.Is(err, ErrPortInUse) {
		t.Fatalf("the port was free: %v", err)
	}
	p, err := Start(Options{Command: []string{program(t), "dns-relay"}, Sockets: s, Account: account(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	apply(t, p, set)
	if a := ask(t, "udp", s.Addrs[0], question(1, "bad.example.", 1, false, false), 3*time.Second); a == nil || !isBlocked(t, a) {
		t.Fatal("the new relay does not filter")
	}
}

// Another DNS program on the second address keeps it, and we do not claim it. On
// the first address nothing can work, so nothing is taken at all.
func TestAddressOfAnotherProgram(t *testing.T) {
	v4, v6 := netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()
	for name, c := range map[string]struct {
		network string
		taken   netip.Addr
		want    []netip.Addr
	}{
		"second, udp": {"udp", v6, []netip.Addr{v4}},
		"second, tcp": {"tcp", v6, []netip.Addr{v4}},
		"first, udp":  {"udp", v4, nil},
		"first, tcp":  {"tcp", v4, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var port uint16
			if c.network == "udp" {
				o, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(c.taken, 0)))
				if err != nil {
					t.Skip("no such address here")
				}
				defer o.Close()
				port = o.LocalAddr().(*net.UDPAddr).AddrPort().Port()
			} else {
				o, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(netip.AddrPortFrom(c.taken, 0)))
				if err != nil {
					t.Skip("no such address here")
				}
				defer o.Close()
				port = o.Addr().(*net.TCPAddr).AddrPort().Port()
			}
			s, err := Bind(port, v4, v6)
			if c.want == nil {
				if !errors.Is(err, ErrPortInUse) {
					t.Fatalf("got %v", err)
				}
				if s, err := Bind(port, v6); err != nil || len(s.Addrs) != 1 {
					t.Fatalf("the other address is not free: %v", err)
				} else {
					s.Close()
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var got []netip.Addr
			for _, a := range s.Addrs {
				got = append(got, a.Addr())
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("we claim %v", got)
			}
			// Half an address would be worse than none.
			other := map[string]string{"udp": "tcp", "tcp": "udp"}[c.network]
			at := netip.AddrPortFrom(c.taken, port).String()
			if other == "udp" {
				p, err := net.ListenPacket("udp", at)
				if err != nil {
					t.Fatalf("a socket stayed behind: %v", err)
				}
				p.Close()
			} else if l, err := net.Listen("tcp", at); err != nil {
				t.Fatalf("a socket stayed behind: %v", err)
			} else {
				l.Close()
			}
		})
	}
}

func TestRelayHasNoPrivileges(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root, which only the test container has")
	}
	cmd := exec.Command(program(t), "dns-relay")
	in, _ := cmd.StdinPipe()
	defer in.Close()
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("a relay with root rights kept running: %v", err)
	}
	p, _ := startRelay(t)
	apply(t, p, Setup{})
	b, err := os.ReadFile("/proc/" + strconv.Itoa(p.PID()) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	status := string(b)
	for _, want := range []string{"NoNewPrivs:\t1", "CapEff:\t0000000000000000", "CapPrm:\t0000000000000000", "CapInh:\t0000000000000000", "Groups:\t \n"} {
		if !strings.Contains(status, want) {
			t.Errorf("status lacks %q", want)
		}
	}
	if strings.Contains(status, "Uid:\t0") {
		t.Error("the relay runs as root")
	}
	limits, _ := os.ReadFile("/proc/" + strconv.Itoa(p.PID()) + "/limits")
	if !strings.Contains(string(limits), "Max core file size        0                    0") {
		t.Error("core dumps are possible")
	}
	env, err := os.ReadFile("/proc/" + strconv.Itoa(p.PID()) + "/environ")
	if errors.Is(err, os.ErrPermission) {
		t.Skip("looking into the relay needs SYS_PTRACE, which a container has only with --cap-add SYS_PTRACE")
	}
	if s := string(env); s != "GOTRACEBACK=none\x00" {
		t.Errorf("the relay got an environment of %d bytes", len(s))
	}
	fds, _ := os.ReadDir("/proc/" + strconv.Itoa(p.PID()) + "/fd")
	for _, f := range fds {
		if to, _ := os.Readlink("/proc/" + strconv.Itoa(p.PID()) + "/fd/" + f.Name()); !strings.HasPrefix(to, "socket:") && !strings.HasPrefix(to, "pipe:") && !strings.HasPrefix(to, "anon_inode:") && to != "/dev/null" &&
			!strings.HasPrefix(to, "/sys/fs/cgroup/") { // the Go runtime reads its own CPU limit there
			t.Errorf("the relay inherited %s", to)
		}
	}
}

func FuzzMessages(f *testing.F) {
	f.Add(question(1, "a.example.", 1, true, true))
	up := &upstream{}
	for _, n := range []string{"cname.x.", "dname.x.", "svcb.x.", "https.x.", "a.x."} {
		f.Add(up.answer(question(1, n, 1, true, false)))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		buf := make([]byte, 0, 256)
		if q, err := readQuery(b, buf); err == nil {
			a, err := blockedAnswer(nil, q.header, q.question, q.edns, false)
			if err != nil || !answersQuestion(a, q.question.Name, q.question.Type) {
				t.Fatalf("no block answer for an accepted question: %v", err)
			}
		}
		_ = redirects(b, buf, func(key []byte) bool {
			if len(key) == 0 || len(key) > 255 {
				t.Fatalf("key of %d bytes", len(key))
			}
			return true
		})
	})
}

func FuzzControl(f *testing.F) {
	f.Add([]byte(`{"backend":"127.0.0.1:1","lists":{},"exceptions":[{"domain":"a.b","left":5}]}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		s := newServer()
		s.apply(b, map[string]*dns.Index{})
		if st := s.state.Load(); st != nil && st.backend != nil {
			if !st.backend.addr.Addr().IsLoopback() {
				t.Fatal("a resolver outside this computer")
			}
			st.backend.close()
		}
		_, _, _ = readFrame(io.LimitReader(bytes.NewReader(b), 64))
	})
}
