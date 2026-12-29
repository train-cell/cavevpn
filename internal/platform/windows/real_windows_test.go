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
	"reflect"
	"slices"
	"strconv"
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

// keepNames writes down number and name of every filter of the computer. Windows
// gives only the number when it tells what it threw away.
func keepNames(t *testing.T) {
	t.Helper()
	w, err := session()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	rules, err := w.Rules()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, r := range rules {
		names[fmt.Sprint(r.KernelID)] = fmt.Sprintf("%s (%v)", r.Name, r.Layer)
	}
	b, _ := json.Marshal(names)
	file := filepath.Join(filepath.Dir(os.Getenv("CAVEVPN_REAL_LOG")), fmt.Sprintf("filters-%d.json", time.Now().UnixMicro()))
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// shut says that the network is closed from now on.
func shut(t *testing.T, text string) (enough func()) {
	t.Helper()
	tell(t, "closed", text)
	began := time.Now()
	keepNames(t)
	time.Sleep(onItsWay)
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

// question asks as the check of the service does, but where the test wants it.
func question(t *testing.T, card uint32, what, to string, want error) {
	t.Helper()
	w, err := session()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	began := time.Now()
	got := stops(context.Background(), asked{w, card}, netip.MustParseAddrPort(to))
	t.Logf("question: %s: %v after %v", what, got, time.Since(began).Round(time.Millisecond))
	if (got == nil) != (want == nil) || !errors.Is(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// cut deletes the filter that stops names on the link of the tunnel, for one
// protocol and in one place. It is the only one of ours that looks at a protocol
// there. When it is gone in both places, there is a hole for datagrams alone, or
// for connections alone.
func cut(t *testing.T, link uint64, protocol uint8, where layer) {
	t.Helper()
	w, err := session()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	rules, err := w.Rules()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.Provider != providerID || r.Layer != layers[where] || r.Action != wf.ActionBlock {
			continue
		}
		have := map[wf.FieldID]uint64{}
		for _, c := range r.Conditions {
			if v := reflect.ValueOf(c.Value); c.Op == wf.MatchTypeEqual && v.CanUint() {
				have[c.Field] = v.Uint()
			}
		}
		if have[wf.FieldIPProtocol] == uint64(protocol) && have[wf.FieldIPRemotePort] == 53 && have[wf.FieldIPLocalInterface] == link {
			if err := w.DeleteRule(r.ID); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no filter for names over protocol %d on the link", protocol)
}

// stranger is another firewall that stops everything to one address. It is gone
// when it is closed, or when this program ends.
func stranger(t *testing.T, address string) (leave func()) {
	t.Helper()
	w, err := wf.New(&wf.Options{Name: "of somebody else", Dynamic: true})
	if err != nil {
		t.Fatal(err)
	}
	place := wf.SublayerID{Data1: 0x22222222, Data4: [8]byte{2}}
	if err := errors.Join(w.AddSublayer(&wf.Sublayer{ID: place, Name: "of somebody else", Weight: 100}),
		w.AddRule(&wf.Rule{ID: wf.RuleID{Data1: 0x33333333, Data4: [8]byte{3}}, Name: "of somebody else", Layer: wf.LayerALEAuthConnectV4, Sublayer: place, Weight: uint64(1),
			Conditions: []*wf.Match{{Field: wf.FieldIPRemoteAddress, Op: wf.MatchTypeEqual, Value: netip.PrefixFrom(netip.MustParseAddr(address), 32)}}, Action: wf.ActionBlock})); err != nil {
		t.Fatal(err)
	}
	return func() { w.Close() }
}

// theProofOfTheGuard makes holes into the real guard and looks whether the check
// of the service finds them. The card counts as the tunnel, so everything may
// leave but names. Every question goes to an address of its own.
func theProofOfTheGuard(t *testing.T, a *Adapter, card uint32, link uint64) {
	const everyone = ""
	repair := func() {
		t.Helper()
		if !a.repairGuard(false) {
			t.Fatal("not repaired")
		}
		keepNames(t)
	}
	question(t, card, "names are stopped", "198.51.100.101:53", errBlocked)

	cut(t, link, protoUDP, connectV4)
	question(t, card, "single packets are stopped as well", "198.51.100.111:53", errBlocked)
	expect(t, "past the first filter", everyone, map[string]string{"udp4=198.51.100.112:53": "blocked"})
	cut(t, link, protoUDP, packetV4)
	question(t, card, "a hole for datagrams", "198.51.100.102:53", nil)
	expect(t, "through a hole for datagrams", everyone, map[string]string{"udp4=198.51.100.103:53": "sent", "tcp4=198.51.100.103:53": "blocked"})
	repair()
	question(t, card, "that hole is closed again", "198.51.100.104:53", errBlocked)

	cut(t, link, protoTCP, connectV4)
	cut(t, link, protoTCP, packetV4)
	question(t, card, "a hole for connections", "198.51.100.105:53", nil)
	expect(t, "beside a hole for connections", everyone, map[string]string{"udp4=198.51.100.106:53": "blocked"})
	repair()

	question(t, card, "what may leave", "198.51.100.107:21200", nil)
	leave := stranger(t, "198.51.100.108")
	keepNames(t)
	question(t, card, "another firewall stops what we do not", "198.51.100.108:21200", errUnclear)
	leave()
}

// TestRealNoList looks at a Windows that keeps no list of what it throws away.
// The guard holds there, but nobody can prove it. This machine is thrown away.
// The service itself never changes that setting.
func TestRealNoList(t *testing.T) {
	onlyOnAHostedMachine(t)
	ctx, strict := context.Background(), platform.Plan{Strict: true}
	self, _ := os.Executable()
	a := newAdapter(t.TempDir(), realHost{&system{self: self}, nil})
	defer func() {
		if err := a.RemoveOwned(ctx); err != nil {
			t.Error("removing at the end: ", err)
		}
	}()
	if err := a.Guard(ctx, strict, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	keep := func(to string) {
		t.Helper()
		if b, err := exec.Command("netsh", "wfp", "set", "options", "netevents="+to).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, b)
		}
	}
	look := func(when, status, reason string) {
		t.Helper()
		began := time.Now()
		v, err := a.Verify(ctx, strict)
		t.Logf("%s: %s %s after %v (%v)", when, v.Block.Status, v.Block.ReasonCode, time.Since(began).Round(time.Millisecond), err)
		if v.Block.Status != status || v.Block.ReasonCode != reason {
			t.Errorf("%s: %+v, want %s %s", when, v.Block, status, reason)
		}
	}
	look("with a list", "pass", "")
	keep("off")
	defer keep("on")
	look("without a list", "unknown", reasonNotConfirmed)
	if got := try("tcp4", nobody, ""); got != "blocked" {
		t.Errorf("the guard itself needs the list: %s", got)
	}
	keep("on")
	look("with a list again", "pass", "")
}

// sendEveryWay sends datagrams in every way there is and writes down what Windows
// says to each. So far it said "sent" to all of them, also to those it threw
// away. Each way has a port of its own.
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
	began = time.Now()
	err = (&system{}).probe(context.Background(), card, false)
	t.Logf("%s, the question of the service itself: %v after %v", when, err, time.Since(began).Round(time.Millisecond))
	if (want == "blocked") != errors.Is(err, errBlocked) || want == "sent" && err != nil {
		t.Errorf("%s, the service thinks: %v", when, err)
	}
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
	leave := stranger(t, "198.51.100.108")
	question(t, card.index, "another firewall beside ours", "198.51.100.108:21200", errBlocked)
	leave()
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
	keepNames(t)
	expect(t, "names around the resolver", everyone, map[string]string{"udp4=198.51.100.53:53": "blocked"})
	t.Run("the proof of the guard", func(t *testing.T) { theProofOfTheGuard(t, a, card.index, uint64(luid)) })
	p.Hold = true
	if err := a.Guard(ctx, p, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	keepNames(t)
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
		keepNames(t)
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

// dying is this computer, and ends this process by force as soon as Windows has
// the filters, before anybody could note that.
type dying struct {
	host
	sets int // how many times it still sets them
}

func (h *dying) setFilters(run, boot []filter, announce func([]string)) error {
	err := h.host.setFilters(run, boot, announce)
	if h.sets--; h.sets == 0 && err == nil {
		return windows.TerminateProcess(windows.CurrentProcess(), 9)
	}
	return err
}

// TestRealDies closes the network in the folder of the service and dies with its
// first guard, or with one that takes the place of another. windows.py asks the
// real programs afterwards whose guard that is.
func TestRealDies(t *testing.T) {
	onlyOnAHostedMachine(t)
	n, err := strconv.Atoi(os.Getenv("CAVEVPN_REAL_DIES"))
	if err != nil {
		t.Skip("only when asked for")
	}
	a := New(Options{})
	a.sys = &dying{a.sys, n}
	for range n {
		if err := a.Guard(context.Background(), platform.Plan{Strict: true}, nil); err != nil {
			t.Fatal(errors.Unwrap(err))
		}
	}
	t.Fatal("it is still alive")
}

// timed is this computer, and says exactly when the filters were complete.
type timed struct {
	host
	t *testing.T
	// Without the filters for single packets, to see what they are good for.
	onlyConnections bool
}

func (h *timed) setFilters(run, boot []filter, announce func([]string)) error {
	if h.onlyConnections {
		run = slices.DeleteFunc(slices.Clone(run), func(f filter) bool { return f.layer.packet() })
	}
	tell(h.t, "closing", fmt.Sprint(len(run), " filters"))
	err := h.host.setFilters(run, boot, announce)
	tell(h.t, "complete", fmt.Sprint(err))
	return err
}

// TestRealOlder closes the network while the connections of another program are
// sending. Some of them get no answers any more, so their data waits to be sent
// again. Then it waits until it is ended by force, or until it may open the
// network again.
func TestRealOlder(t *testing.T) {
	onlyOnAHostedMachine(t)
	silent := os.Getenv("CAVEVPN_REAL_SILENT")
	if silent == "" {
		t.Skip("only when asked for")
	}
	a := New(Options{})
	a.sys = &timed{a.sys, t, os.Getenv("CAVEVPN_REAL_ONLY_CONNECTIONS") == "1"}

	w, err := wf.New(&wf.Options{Name: "of somebody else", Dynamic: true})
	if err != nil {
		t.Fatal(err)
	}
	place := wf.SublayerID{Data1: 0x22222222, Data4: [8]byte{4}}
	deaf := &wf.Rule{ID: wf.RuleID{Data1: 0x33333333, Data4: [8]byte{5}}, Name: "no answers", Layer: wf.LayerInboundTransportV4, Sublayer: place, Weight: uint64(1), Action: wf.ActionBlock}
	for _, p := range strings.Split(silent, ",") {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			t.Fatal(err)
		}
		deaf.Conditions = append(deaf.Conditions, &wf.Match{Field: wf.FieldIPLocalPort, Op: wf.MatchTypeEqual, Value: uint16(n)})
	}
	// The clock of the network card and this one need not be the same.
	for range 5 {
		id := packet()
		note(t, map[string]any{"state": "clock", "text": "", "id": id})
		try("udp4", nobody, id)
		time.Sleep(20 * time.Millisecond)
	}
	if err := errors.Join(w.AddSublayer(&wf.Sublayer{ID: place, Name: "of somebody else", Weight: 100}), w.AddRule(deaf)); err != nil {
		t.Fatal(err)
	}
	tell(t, "deaf", silent)
	time.Sleep(700 * time.Millisecond)

	ctx, strict := context.Background(), platform.Plan{Strict: true}
	if err := a.Guard(ctx, strict, nil); err != nil {
		t.Fatal(errors.Unwrap(err))
	}
	tell(t, "closed", "older connections")
	keepNames(t)
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(os.Getenv("CAVEVPN_REAL_STOP")); err == nil {
			break
		}
	}
	w.Close()
	if err := a.RemoveOwned(ctx); err != nil {
		t.Error(errors.Unwrap(err))
	}
	tell(t, "open", "the end")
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
