package windows

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/tailscale/wf"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"

	"github.com/train-cell/cavevpn/internal/platform"
)

// These tests put the real filters into the real Windows Filtering Platform and
// close the network of the computer they run on. tools/real-systems/windows.py
// starts them on a hosted machine of GitHub that is thrown away afterwards, and
// counts the packets on the network card meanwhile. An ordinary "go test" skips
// them.
func onlyOnAHostedMachine(t *testing.T) {
	t.Helper()
	if os.Getenv("CAVEVPN_REAL_SYSTEM") != "1" {
		t.Skip("changes the firewall of this computer, so only tools/real-systems/windows.py runs it")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Fatal("refused: this only runs on a hosted machine of GitHub that is thrown away afterwards")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("needs administrator rights")
	}
}

// tell writes down when the network was closed and open. windows.py compares it
// with what it saw on the network card.
func tell(t *testing.T, state, text string) {
	t.Helper()
	t.Log(state, text)
	note(t, map[string]any{"state": state, "text": text})
}

func note(t *testing.T, what map[string]any) {
	t.Helper()
	what["at"] = float64(time.Now().UnixMicro()) / 1e6
	f, err := os.OpenFile(os.Getenv("CAVEVPN_REAL_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(what); err != nil {
		t.Fatal(err)
	}
}

// onItsWay is how long a packet may still be on its way when the guard closes.
// windows.py counts from then on, so nothing that matters happens earlier.
const onItsWay = 500 * time.Millisecond

// shut says that the network is closed from now on, and keeps the list of the
// filters. Windows names them by number when it tells what it dropped.
func shut(t *testing.T, text string) (enough func()) {
	t.Helper()
	tell(t, "closed", text)
	began := time.Now()
	time.Sleep(onItsWay)
	file := filepath.Join(filepath.Dir(os.Getenv("CAVEVPN_REAL_LOG")), fmt.Sprintf("filters-%d.xml", began.UnixMilli()))
	if b, err := exec.Command("netsh", "wfp", "show", "state", "file="+file).CombinedOutput(); err != nil {
		t.Logf("no list of the filters: %v %s", err, b)
	}
	return func() { time.Sleep(time.Until(began.Add(onItsWay + 1500*time.Millisecond))) }
}

// realHost is this computer, apart from the driver, which is not there. Its
// tunnel is any link the test names.
type realHost struct {
	*system
	wire *namedWire
}

func (h realHost) missing() []string         { return nil }
func (h realHost) openTunnel() (wire, error) { return h.wire, nil }
func (h realHost) linkExists() bool          { return false }

type namedWire struct{ luid uint64 }

func (w *namedWire) link() uint64                                      { return w.luid }
func (w *namedWire) configure(*platform.Tunnel) error                  { return nil }
func (w *namedWire) network(*platform.Tunnel, int, []netip.Addr) error { return nil }
func (w *namedWire) dropStaged() error                                 { return nil }
func (w *namedWire) stats() (wireStats, error)                         { return wireStats{}, nil }
func (w *namedWire) close() error                                      { return nil }

const (
	nobody = "198.51.100.10:80" // reserved for documentation
	exitAt = "203.0.113.1:51820"

	localService = `NT AUTHORITY\LOCAL SERVICE`
)

// try sends one datagram, or opens a connection, and says what Windows answered.
func try(network, to, content string) string {
	c, err := net.DialTimeout(network, to, 5*time.Second)
	if err == nil {
		defer c.Close()
		if strings.HasPrefix(network, "udp") {
			_, err = c.Write([]byte(content))
		}
	}
	return answer(err)
}

func answer(err error) string {
	switch {
	case err == nil:
		return "sent"
	case errors.Is(err, windows.WSAEACCES):
		return "blocked"
	case errors.Is(err, windows.WSAENETUNREACH), errors.Is(err, windows.WSAEHOSTUNREACH):
		return "no way"
	}
	return err.Error()
}

// tryEach takes what is to be tried, with the content of a datagram behind a
// comma.
func tryEach(what []string) map[string]string {
	said := map[string]string{}
	for _, w := range what {
		way, content, _ := strings.Cut(w, ",")
		network, to, _ := strings.Cut(way, "=")
		said[w] = try(network, to, content)
	}
	return said
}

// TestRealSend is the same program under another account. tryAs starts it.
func TestRealSend(t *testing.T) {
	if flag.NArg() < 2 {
		t.Skip("only a part of the other tests")
	}
	out := flag.Arg(0)
	b, _ := json.Marshal(tryEach(flag.Args()[1:]))
	if err := errors.Join(os.WriteFile(out+".new", b, 0o644), os.Rename(out+".new", out)); err != nil {
		t.Fatal(err)
	}
}

// tryAs lets this program send as one of the accounts of Windows itself, which
// only the task planner can do without a password.
func tryAs(t *testing.T, account string, what []string) map[string]string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(os.Getenv("PUBLIC"), "cavevpn-test-"+strings.NewReplacer(" ", "", `\`, "-").Replace(account)+".json")
	_ = os.Remove(out)
	const task = "CaveVPNTest"
	line := strings.Join(append([]string{self, "-test.run=^TestRealSend$", out}, what...), " ")
	defer exec.Command("schtasks", "/delete", "/f", "/tn", task).Run()
	for _, args := range [][]string{{"/create", "/f", "/tn", task, "/sc", "once", "/st", "23:59", "/ru", account, "/tr", line}, {"/run", "/tn", task}} {
		if b, err := exec.Command("schtasks", args...).CombinedOutput(); err != nil {
			t.Fatalf("schtasks %s: %v %s", args[0], err, b)
		}
	}
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if b, err := os.ReadFile(out); err == nil {
			_ = os.Remove(out)
			said := map[string]string{}
			if err := json.Unmarshal(b, &said); err != nil {
				t.Error(err)
			}
			return said
		}
	}
	b, _ := exec.Command("schtasks", "/query", "/tn", task, "/v", "/fo", "list").CombinedOutput()
	t.Errorf("the program did not run as %s\n%s", account, b)
	return nil
}

var numbered int

// packet is the content of a datagram that no other one has.
func packet() string { numbered++; return fmt.Sprintf("cavevpn-packet-%03d.", numbered) }

// expect tries every way as an account, or as this program when there is none.
//
// A connection is judged by what Windows answers. A datagram is not: "sent" only
// means that Windows took it. So each one carries a number, and windows.py looks
// for that number on the network card.
func expect(t *testing.T, who, account string, want map[string]string) {
	t.Helper()
	var what []string
	for way := range want {
		if strings.HasPrefix(way, "udp") {
			way += "," + packet()
		}
		what = append(what, way)
	}
	var said map[string]string
	if account == "" {
		said = tryEach(what)
	} else if said = tryAs(t, account, what); said == nil {
		return
	}
	for _, w := range what {
		way, content, datagram := strings.Cut(w, ",")
		if datagram {
			note(t, map[string]any{"state": "datagram", "text": who + ", " + way, "id": content, "want": want[way], "said": said[w]})
		}
		if said[w] != want[way] && !(datagram && said[w] == "sent") {
			t.Errorf("%s, %s: %s, want %s", who, way, said[w], want[way])
		}
	}
}

// sendEveryWay sends datagrams in every way there is and writes down what Windows
// says to each. The service needs a way that tells the truth, because it has to
// check its own guard. Each way has a port of its own.
func sendEveryWay(t *testing.T, card uint32, when, want string) {
	t.Helper()
	with := func(c syscall.RawConn, level, option, value int) error {
		var set error
		err := c.Control(func(fd uintptr) { set = windows.SetsockoptInt(windows.Handle(fd), level, option, value) })
		return errors.Join(err, set)
	}
	unbuffered := func(_, _ string, c syscall.RawConn) error { return with(c, windows.SOL_SOCKET, windows.SO_SNDBUF, 0) }
	tied := func(_, _ string, c syscall.RawConn) error {
		b := [4]byte{byte(card >> 24), byte(card >> 16), byte(card >> 8), byte(card)}
		return with(c, windows.IPPROTO_IP, unicastIF, int(*(*int32)(unsafe.Pointer(&b[0]))))
	}
	both := func(n, a string, c syscall.RawConn) error { return errors.Join(tied(n, a, c), unbuffered(n, a, c)) }
	type control func(string, string, syscall.RawConn) error
	connected := func(c control, more int) func(netip.AddrPort, []string) []error {
		return func(to netip.AddrPort, content []string) (errs []error) {
			s, err := (&net.Dialer{Control: c}).Dial("udp4", to.String())
			if err != nil {
				return []error{err}
			}
			defer s.Close()
			for _, x := range content {
				_, err := s.Write(append([]byte(x), make([]byte, more)...))
				errs = append(errs, err)
				time.Sleep(100 * time.Millisecond)
			}
			return errs
		}
	}
	loose := func(c control) func(netip.AddrPort, []string) []error {
		return func(to netip.AddrPort, content []string) (errs []error) {
			s, err := (&net.ListenConfig{Control: c}).ListenPacket(context.Background(), "udp4", ":0")
			if err != nil {
				return []error{err}
			}
			defer s.Close()
			for _, x := range content {
				_, err := s.WriteTo([]byte(x), net.UDPAddrFromAddrPort(to))
				errs = append(errs, err)
				time.Sleep(100 * time.Millisecond)
			}
			return errs
		}
	}
	waiting := func(buffer bool) func(netip.AddrPort, []string) []error { // a socket that returns when it is done
		return func(to netip.AddrPort, content []string) (errs []error) {
			s, err := windows.Socket(windows.AF_INET, windows.SOCK_DGRAM, windows.IPPROTO_UDP)
			if err != nil {
				return []error{err}
			}
			defer windows.Closesocket(s)
			if !buffer {
				if err := windows.SetsockoptInt(s, windows.SOL_SOCKET, windows.SO_SNDBUF, 0); err != nil {
					return []error{err}
				}
			}
			for _, x := range content {
				errs = append(errs, windows.Sendto(s, []byte(x), 0, &windows.SockaddrInet4{Port: int(to.Port()), Addr: to.Addr().As4()}))
				time.Sleep(100 * time.Millisecond)
			}
			return errs
		}
	}
	for n, way := range []struct {
		name string
		send func(netip.AddrPort, []string) []error
	}{
		{"connected", connected(nil, 0)},
		{"connected, without a buffer", connected(unbuffered, 0)},
		{"connected, 3000 bytes", connected(nil, 3000)},
		{"connected, tied to the card", connected(tied, 0)},
		{"connected, tied to the card, without a buffer", connected(both, 0)},
		{"not connected", loose(nil)},
		{"not connected, without a buffer", loose(unbuffered)},
		{"a waiting socket", waiting(true)},
		{"a waiting socket without a buffer", waiting(false)},
	} {
		to := netip.AddrPortFrom(netip.MustParseAddr("198.51.100.10"), uint16(21001+n))
		content := []string{packet(), packet(), packet()}
		errs := way.send(to, content)
		for i, x := range content[:len(errs)] {
			note(t, map[string]any{"state": "datagram", "text": fmt.Sprintf("%s, udp %s, number %d to %s", when, way.name, i+1, to), "id": x, "want": want, "said": answer(errs[i])})
		}
	}
	began := time.Now()
	s, err := (&net.Dialer{Control: tied, Timeout: time.Second}).Dial("tcp4", "198.51.100.10:21100")
	if err == nil {
		s.Close()
	}
	t.Logf("%s, tcp tied to the card: %s after %v", when, answer(err), time.Since(began).Round(time.Millisecond))
	t.Logf("%s, the question of the service itself: %s", when, answer((&system{}).probe(context.Background(), card, false)))
}

// atBoot counts our filters for the time before the filtering service runs. It
// does not list them, but it keeps them in the registry.
func atBoot() (int, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\BFE\Parameters\Policy\BootTime\Filter`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	n := 0
	for _, name := range names {
		if strings.HasPrefix(strings.ToLower(name), "{3d1b8a40-5c92-4e17-a826-cafe") {
			n++
		}
	}
	return n, err
}

func TestRealGuard(t *testing.T) {
	onlyOnAHostedMachine(t)
	ctx := context.Background()
	self, _ := os.Executable()
	h := realHost{&system{self: self, resolver: filepath.Join(filepath.Dir(self), "unbound.exe")}, nil}
	a := newAdapter(t.TempDir(), h)
	defer func() {
		if err := a.RemoveOwned(ctx); err != nil {
			t.Error("removing at the end: ", err)
		}
		tell(t, "open", "the end")
	}()

	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", "github.com")
	if err != nil || len(ips) == 0 {
		t.Fatal("no names even without a guard: ", err)
	}
	web := "tcp4=" + netip.AddrPortFrom(ips[0].Unmap(), 443).String()
	plain, transport := "udp4="+nobody, "udp4="+exitAt
	card, err := h.uplink(false)
	if err != nil {
		t.Fatal(err)
	}
	luid, err := winipcfg.LUIDFromIndex(card.index)
	if err != nil {
		t.Fatal(err)
	}

	const everyone = ""
	tell(t, "open", "before")
	sendEveryWay(t, card.index, "open", "sent")
	expect(t, "without a guard", everyone, map[string]string{web: "sent", plain: "sent", transport: "sent"})
	expect(t, "the system without a guard", "SYSTEM", map[string]string{web: "sent", plain: "sent", transport: "sent"})
	expect(t, "Local Service without a guard", localService, map[string]string{web: "sent", plain: "sent"})
	old, err := net.DialTimeout("tcp4", netip.AddrPortFrom(ips[0].Unmap(), 80).String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()

	// Strict mode without a tunnel: nothing gets out, whoever asks.
	strict := platform.Plan{Strict: true}
	if err := a.Guard(ctx, strict, nil); err != nil {
		t.Fatalf("the filtering platform refused the guard: %v", errors.Unwrap(err))
	}
	enough := shut(t, "strict, no tunnel")
	st, err := h.filters()
	if err != nil {
		t.Fatal(err)
	}
	early, err := atBoot()
	t.Logf("%d filters now, %d for the next start, %d before the filtering service (%v)", len(st.ids), st.boot, early, err)
	if st.boot == 0 || err == nil && early == 0 {
		t.Error("nothing would close the network while Windows starts")
	}
	expect(t, "strict", everyone, map[string]string{web: "blocked", plain: "blocked", transport: "blocked"})
	expect(t, "the system in strict", "SYSTEM", map[string]string{web: "blocked", plain: "blocked"})
	sendEveryWay(t, card.index, "strict", "blocked")
	if v, err := a.Verify(ctx, strict); err != nil || v.Block.Status != "pass" {
		t.Errorf("the adapter does not see its own guard: %+v %v", v.Block, err)
	}
	t.Run("a connection from before ends", func(t *testing.T) {
		_ = old.SetDeadline(time.Now().Add(4 * time.Second))
		_, werr := old.Write([]byte("GET / HTTP/1.1\r\nHost: github.com\r\n\r\n"))
		n, rerr := old.Read(make([]byte, 100))
		if n > 0 {
			t.Errorf("it is still answered after the guard: %d bytes", n)
		}
		t.Log(werr, rerr)
	})
	t.Run("the computer still talks to itself", func(t *testing.T) {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if got := try("tcp4", l.Addr().String(), ""); got != "sent" {
			t.Error(got)
		}
	})
	enough()

	// With an exit, before there is a tunnel: only the service itself may talk
	// to it. The account decides, since this is the same program.
	p := testPlan()
	p.Tunnel.Endpoint = netip.MustParseAddrPort(exitAt)
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	enough = shut(t, "an exit, no tunnel")
	expect(t, "an ordinary program", everyone, map[string]string{web: "blocked", plain: "blocked", transport: "blocked"})
	expect(t, "the service", "SYSTEM", map[string]string{web: "blocked", plain: "blocked", transport: "sent"})
	if st, _ := h.filters(); st.boot != 0 {
		t.Error("the filters for the next start stayed after strict mode")
	}
	if n, err := atBoot(); err == nil && n != 0 {
		t.Errorf("%d filters would still close the network while Windows starts", n)
	}
	enough()

	// The ordinary card in the place of the tunnel: the same traffic is allowed,
	// because it uses that link. During a hold only the service may.
	a.setRunning(&namedWire{uint64(luid)})
	tell(t, "open", "the card counts as the tunnel")
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	expect(t, "through the tunnel", everyone, map[string]string{web: "sent", plain: "sent"})
	expect(t, "names around the resolver", everyone, map[string]string{"udp4=198.51.100.53:53": "blocked"})
	p.Hold = true
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	expect(t, "held", everyone, map[string]string{web: "blocked", plain: "blocked"})
	expect(t, "the service while others are held", "SYSTEM", map[string]string{web: "sent", plain: "sent"})
	expect(t, "the resolver while others are held", localService, map[string]string{web: "sent", plain: "sent"})
	p.Hold = false
	a.setRunning(nil)
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	enough = shut(t, "no tunnel again")

	t.Run("somebody deletes a filter", func(t *testing.T) {
		st, err := h.filters()
		if err != nil || len(st.ids) == 0 {
			t.Fatal(err)
		}
		g, err := windows.GUIDFromString(st.ids[0])
		if err != nil {
			t.Fatal(err)
		}
		w, err := session()
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		if err := w.DeleteRule(wf.RuleID(g)); err != nil {
			t.Fatal(err)
		}
		if v, _ := a.Verify(ctx, p); v.Block.ReasonCode != reasonGuardChanged {
			t.Errorf("it says %+v", v.Block)
		}
		if !a.repairGuard(false) {
			t.Error("not repaired")
		}
		expect(t, "repaired", everyone, map[string]string{web: "blocked", plain: "blocked"})
	})
	enough()
	t.Run("somebody uses our place", func(t *testing.T) {
		w, err := session()
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		theirs := wf.RuleID{Data1: 0x11111111, Data4: [8]byte{1}}
		if err := w.AddRule(&wf.Rule{ID: theirs, Name: "of somebody else", Layer: wf.LayerALEAuthConnectV4, Sublayer: sublayerID, Weight: uint64(1), Action: wf.ActionPermit}); err != nil {
			t.Fatal(err)
		}
		tell(t, "open", "removing")
		if err := a.RemoveOwned(ctx); code(err) != "RESTORE_CONFLICT" {
			t.Errorf("it says %v", err)
		}
		expect(t, "ours are gone", everyone, map[string]string{web: "sent", plain: "sent"})
		if err := w.DeleteRule(theirs); err != nil {
			t.Error(err)
		}
	})
	if err := a.RemoveOwned(ctx); err != nil {
		t.Fatal(err)
	}
	st, err = h.filters()
	early, _ = atBoot()
	if err != nil || len(st.ids)+st.boot+st.foreign+early != 0 {
		t.Errorf("left behind: %+v, %d before the filtering service, %v", st, early, err)
	}
	expect(t, "afterwards", everyone, map[string]string{web: "sent", plain: "sent"})
}

// The rule for names is a key in the registry. Whether Windows follows it can
// only be seen by asking Windows for a name.
func TestRealNames(t *testing.T) {
	onlyOnAHostedMachine(t)
	c, err := net.ListenPacket("udp4", "127.0.0.1:53")
	if err != nil {
		t.Skip("NOT PROVEN: another program answers names on this computer: ", err)
	}
	defer c.Close()
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil || len(m.Questions) != 1 {
				continue
			}
			m.Header = dnsmessage.Header{ID: m.ID, Response: true, RecursionDesired: true, RecursionAvailable: true}
			m.Additionals = nil
			q := m.Questions[0]
			if q.Type == dnsmessage.TypeA {
				m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 1}, Body: &dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}}}}
			}
			if r, err := m.Pack(); err == nil {
				_, _ = c.WriteTo(r, from)
			}
		}
	}()
	ask := func(name string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", name)
		return fmt.Sprint(ips, err != nil)
	}
	s := &system{}
	if got := ask("n1.where.test"); strings.Contains(got, "203.0.113.9") {
		t.Fatal("the name exists already: ", got)
	}
	defer s.clearDNS()
	servers := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	if err := s.setDNS(servers); err != nil {
		t.Fatal("Windows does not take the rule: ", err)
	}
	if have, ok := s.dns(); !ok || len(have) != 1 || have[0] != servers[0] {
		t.Errorf("the rule says %v", have)
	}
	if got := ask("n2.where.test"); !strings.Contains(got, "203.0.113.9") {
		t.Errorf("Windows does not follow the rule: %s", got)
	}
	if err := s.clearDNS(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.dns(); ok {
		t.Error("the rule is still there")
	}
	if got := ask("n3.where.test"); strings.Contains(got, "203.0.113.9") {
		t.Errorf("Windows still follows the rule: %s", got)
	}
}

// TestRealLeave closes the network as the service would, in the folder of the
// service, and waits until somebody ends it by force. What stays is for the
// real "cavevpn recover".
func TestRealLeave(t *testing.T) {
	onlyOnAHostedMachine(t)
	if os.Getenv("CAVEVPN_REAL_LEAVE") != "1" {
		t.Skip("only when asked for")
	}
	if err := New(Options{}).Guard(context.Background(), platform.Plan{Strict: true}, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	tell(t, "closed", "waiting for a violent end")
	time.Sleep(2 * time.Minute)
}

// TestRealOpen removes the guard without the code under test. The watchdog of
// windows.py calls it when a phase takes too long.
func TestRealOpen(t *testing.T) {
	onlyOnAHostedMachine(t)
	if os.Getenv("CAVEVPN_REAL_OPEN") != "1" {
		t.Skip("only when asked for")
	}
	w, err := wf.New(&wf.Options{Name: "Cave VPN test"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	rules, err := w.Rules()
	if err != nil {
		t.Error(err)
	}
	for _, r := range rules {
		if r.Provider == providerID || r.Sublayer == sublayerID {
			if err := w.DeleteRule(r.ID); err != nil {
				t.Error(err)
			}
		}
	}
	for n := range 64 {
		_ = w.DeleteRule(earlyID(n))
	}
	_, _ = w.DeleteSublayer(sublayerID), w.DeleteProvider(providerID)
	_ = registry.DeleteKey(registry.LOCAL_MACHINE, nameRule)
}
