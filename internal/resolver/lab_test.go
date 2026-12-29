//go:build linux

package resolver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/dns/relay"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "dns-relay" {
		os.Exit(relay.Main(os.Args[2:], os.Stdin, os.Stdout))
	}
	code := m.Run()
	if lab != "" {
		os.RemoveAll(lab)
	}
	os.Exit(code)
}

var lab string // a directory the unprivileged account can enter

const zone = `. 3600 IN SOA a.root.lab. admin.root.lab. 1 3600 900 86400 60
. 3600 IN NS a.root.lab.
a.root.lab. 3600 IN A 10.81.0.10
www.site.lab. 3600 IN A 192.0.2.10
ads.site.lab. 3600 IN A 192.0.2.11
cname.site.lab. 3600 IN CNAME x.tracker.lab.
x.tracker.lab. 3600 IN A 192.0.2.12
dname.lab. 3600 IN DNAME tracker.lab.
svc.site.lab. 3600 IN HTTPS 1 x.tracker.lab. alpn=h2
*.many.lab. 3600 IN A 192.0.2.13
`

func run(t testing.TB, dir, bin string, args ...string) string {
	t.Helper()
	c := exec.Command(bin, args...)
	c.Dir = dir
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", bin, err, b)
	}
	return strings.TrimSpace(string(b))
}

func needLab(t testing.TB) string {
	t.Helper()
	if os.Getenv("CAVEVPN_LAB") == "" {
		t.Skip("needs the test container, see tools/lab-engine/run.sh")
	}
	if lab == "" {
		d, err := os.MkdirTemp("", "lab")
		if err != nil {
			t.Fatal(err)
		}
		exe, _ := os.Executable()
		b, _ := os.ReadFile(exe)
		if err := errors.Join(os.Chmod(d, 0o755), os.WriteFile(filepath.Join(d, "agent"), b, 0o755)); err != nil {
			t.Fatal(err)
		}
		lab = d
	}
	return lab
}

// signedRoot makes a root zone with a fresh key and returns the file and the
// trust anchor for it.
func signedRoot(t testing.TB, dir string) (file, anchor string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "root"), []byte(zone), 0o644); err != nil {
		t.Fatal(err)
	}
	key := run(t, dir, "ldns-keygen", "-k", "-a", "ECDSAP256SHA256", ".")
	run(t, dir, "ldns-signzone", "-f", "root.signed", "root", key)
	ds, err := os.ReadFile(filepath.Join(dir, key+".ds"))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "root.signed"), strings.TrimSpace(string(ds))
}

type provider struct {
	Provider
	addr6  netip.Addr // the same server
	ca     string
	anchor string
	conf   string
	cmd    *exec.Cmd
}

var nextAddr atomic.Int32

// startProvider runs a DNS-over-TLS server with a real certificate for certName.
func startProvider(t testing.TB, certName string) *provider {
	t.Helper()
	needLab(t)
	dir := t.TempDir()
	n := byte(10 + nextAddr.Add(1))
	addr, addr6 := netip.AddrFrom4([4]byte{10, 81, 0, n}), netip.AddrFrom16([16]byte{0xfd, 0x81, 15: n})
	run(t, dir, "ip", "addr", "replace", addr.String()+"/32", "dev", "lo")
	run(t, dir, "ip", "addr", "replace", addr6.String()+"/128", "dev", "lo", "nodad")
	file, anchor := signedRoot(t, dir)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "lab " + addr.String()}, DNSNames: []string{certName},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(key)
	ca := filepath.Join(needLab(t), fmt.Sprintf("ca-%s.pem", addr))
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	conf := fmt.Sprintf(`server:
  interface: %[1]s@853
  interface: %[4]s@853
  access-control: 0.0.0.0/0 allow
  access-control: ::/0 allow
  tls-service-key: "%[2]s/key.pem"
  tls-service-pem: "%[2]s/cert.pem"
  chroot: ""
  username: ""
  pidfile: ""
  directory: "%[2]s"
  do-daemonize: no
  use-syslog: no
  module-config: "iterator"
  local-zone: "invalid." nodefault
remote-control:
  control-enable: no
auth-zone:
  name: "."
  zonefile: "%[3]s"
  for-downstream: yes
  for-upstream: yes
  fallback-enabled: no
`, addr, dir, file, addr6)
	if err := errors.Join(os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}), 0o600),
		os.WriteFile(filepath.Join(dir, "cert.pem"), cert, 0o644), os.WriteFile(ca, cert, 0o644),
		os.WriteFile(filepath.Join(dir, "p.conf"), []byte(conf), 0o644)); err != nil {
		t.Fatal(err)
	}
	p := &provider{Provider: Provider{ID: addr.String(), Addrs: []netip.Addr{addr}, TLSName: "dns.provider.test"}, addr6: addr6, ca: ca, anchor: anchor}
	p.conf = filepath.Join(dir, "p.conf")
	p.start(t, p.conf)
	return p
}

func (p *provider) start(t testing.TB, conf string) {
	t.Helper()
	p.cmd = exec.Command("unbound", "-d", "-c", conf)
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.kill)
	for range 200 {
		if c, err := net.Dial("tcp", p.Endpoints()[0].String()); err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the lab provider did not start")
}

func (p *provider) kill() {
	if p.cmd != nil {
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
		p.cmd = nil
	}
}

func service(t testing.TB, p *provider, change func(*Options)) *Service {
	t.Helper()
	d := needLab(t)
	a, err := relay.FindAccount("cavevpn-dns")
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Unbound: "/usr/sbin/unbound", RelayCommand: []string{filepath.Join(d, "agent"), "dns-relay"}, Account: a, Dir: filepath.Join(d, "run"),
		CABundle: p.ca, anchors: []string{p.anchor}, Addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, Port: 53}
	if change != nil {
		change(&o)
	}
	s := NewService(o)
	t.Cleanup(s.Stop)
	return s
}

func short(t testing.TB, d time.Duration) context.Context {
	c, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return c
}

func lookup(t testing.TB, s *Service, name string, typ dnsmessage.Type) dns.Reply {
	t.Helper()
	r, err := dns.Exchange(short(t, 5*time.Second), "udp", s.Addrs()[0], name, typ)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return r
}

func rules(r ...string) *dns.Index {
	var b dns.Builder
	for _, n := range r {
		name, below := strings.CutPrefix(n, "*.")
		b.Add(name, below)
	}
	return b.Build()
}

func TestResolvesValidatesAndFilters(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, nil)
	ctx := short(t, 20*time.Second)
	if err := s.SetRules(ctx, map[string]*dns.Index{dns.Trackers: rules("*.tracker.lab"), dns.Ads: rules("ads.site.lab")}, nil); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := s.Start(ctx, p.Provider, false); err != nil {
		t.Fatal(err)
	}
	up := time.Since(start)
	start = time.Now()
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("start %v, complete check %v", up, time.Since(start))
	if r := lookup(t, s, "www.site.lab", 1); !r.Authentic || len(r.Addrs) != 1 || r.Addrs[0].String() != "192.0.2.10" {
		t.Fatalf("got %+v", r)
	}
	for _, n := range []string{"ads.site.lab", "x.tracker.lab", "cname.site.lab", "x.dname.lab"} {
		if r := lookup(t, s, n, 1); r.RCode != dnsmessage.RCodeNameError || r.Authentic {
			t.Errorf("%s was not blocked: %+v", n, r)
		}
	}
	tot, ok := s.Totals(ctx)
	if !ok || tot.Blocked[dns.Trackers] != 3 || tot.Blocked[dns.Ads] != 1 {
		t.Errorf("totals %+v", tot)
	}
	// Both processes work without privileges, and the resolver is not
	// reachable from outside.
	if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", s.back.cmd.Process.Pid)); !strings.Contains(string(b), "CapEff:\t0000000000000000") || strings.Contains(string(b), "Uid:\t0") {
		t.Error("the resolver has privileges")
	}
	if !s.back.addr.Addr().IsLoopback() {
		t.Error("the resolver listens on the network")
	}
}

func TestReasonsAreToldApart(t *testing.T) {
	good := startProvider(t, "dns.provider.test")
	wrongName := startProvider(t, "somebody.else.test")
	for _, tc := range []struct {
		name string
		p    *provider
		opt  func(*Options)
		want error
	}{
		{"certificate for another name", wrongName, nil, ErrUntrusted},
		{"certificate nobody vouches for", good, func(o *Options) { o.CABundle = wrongName.ca }, ErrUntrusted},
		{"no list of certificate authorities", good, func(o *Options) { o.CABundle = "" }, ErrUntrusted},
		{"signed with another key", good, func(o *Options) { o.anchors = []string{wrongName.anchor} }, ErrValidation},
		{"nobody there", &provider{Provider: Provider{ID: "x", Addrs: addrs("10.81.0.250"), TLSName: "dns.provider.test"}, ca: good.ca, anchor: good.anchor}, nil, ErrUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := service(t, tc.p, tc.opt)
			if err := s.Start(short(t, 10*time.Second), tc.p.Provider, false); err != nil {
				t.Fatal(err)
			}
			if err := s.Check(short(t, 8*time.Second)); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if r, err := dns.Exchange(short(t, 4*time.Second), "udp", s.Addrs()[0], "www.site.lab", 1); err == nil && r.RCode == dnsmessage.RCodeSuccess {
				t.Fatal("an address was delivered anyway")
			}
			s.Stop()
		})
	}
}

// On a slow line the provider is there and its answer does not come in time. That
// is no false signature, and a new resolver would only have to begin again. The
// same goes when our own question gets its answer late. Only a provider that
// answers us at once has something wrong with the answers it gives the resolver.
func TestNoAnswerIsNotAFalseSignature(t *testing.T) {
	for name, tc := range map[string]struct {
		after time.Duration // how long our own question waits, 0 for ever
		want  error
	}{
		"nothing is answered":     {0, ErrNoAnswer},
		"we are answered late":    {1200 * time.Millisecond, ErrNoAnswer},
		"we are answered at once": {time.Millisecond, ErrValidation},
	} {
		t.Run(name, func(t *testing.T) { noAnswer(t, tc.after, tc.want) })
	}
}

func noAnswer(t *testing.T, after time.Duration, want error) {
	p := startProvider(t, "dns.provider.test")
	p.kill()
	dir := filepath.Dir(p.conf)
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", p.Endpoints()[0].String(), &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var asked atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for b := make([]byte, 512); ; asked.Add(1) {
					n, err := c.Read(b)
					if err != nil {
						return
					}
					// The start of the root zone, as a whole message: that is our own question.
					if after != 0 && n > 5 && string(b[n-5:n]) == "\x00\x00\x06\x00\x01" {
						time.Sleep(after)
						b[4] |= 0x80 // the same message as an answer
						_, _ = c.Write(b[:n])
					}
				}
			}()
		}
	}()
	s := service(t, p, nil)
	if err := s.Start(short(t, 10*time.Second), p.Provider, false); err != nil {
		t.Fatal(err)
	}
	before := s.back
	if err := s.Check(short(t, 8*time.Second)); !errors.Is(err, want) {
		t.Errorf("got %v, want %v", err, want)
	}
	if asked.Load() == 0 {
		t.Error("the provider was never asked, so this proves nothing")
	}
	if want == ErrNoAnswer && s.back != before {
		t.Error("the resolver was started again")
	}
}

// A computer has its own list of certificate authorities, and a resolver that is
// given none has to use that one.
func TestSystemCertificatesCount(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, func(o *Options) { o.CABundle = "" })
	if err := s.Start(short(t, 10*time.Second), p.Provider, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(short(t, 8*time.Second)); err == nil {
		t.Fatal("a certificate nobody vouches for was accepted")
	}
	s.Stop()
	b, err := os.ReadFile(p.ca)
	if err == nil {
		err = os.WriteFile("/usr/local/share/ca-certificates/lab.crt", b, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		os.Remove("/usr/local/share/ca-certificates/lab.crt")
		run(t, "/", "update-ca-certificates", "--fresh")
	}()
	run(t, "/", "update-ca-certificates")
	if err := s.Start(short(t, 10*time.Second), p.Provider, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(short(t, 8*time.Second)); err != nil {
		t.Fatalf("the system vouches for it: %v", err)
	}
}

// Homes have addresses that lead nowhere. Names must not wait for them.
func TestOneFamilyIsEnough(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	run(t, "", "sh", "-ec", "ip link add cvnull type dummy; ip link set cvnull up; ip route add 10.81.9.0/24 dev cvnull; ip -6 route add fd81:9::/64 dev cvnull; ip route add unreachable 10.81.8.0/24")
	t.Cleanup(func() { run(t, "", "sh", "-c", "ip link del cvnull; ip route del unreachable 10.81.8.0/24") })
	for name, c := range map[string]struct {
		addrs []netip.Addr
		limit time.Duration
	}{
		"IPv6 leads nowhere":   {[]netip.Addr{p.Addrs[0], netip.MustParseAddr("fd81:9::1"), netip.MustParseAddr("fd81:9::2")}, 1500 * time.Millisecond},
		"there is no IPv4":     {[]netip.Addr{netip.MustParseAddr("10.81.8.1"), p.addr6}, 1500 * time.Millisecond},
		"one server is silent": {[]netip.Addr{p.Addrs[0], netip.MustParseAddr("10.81.9.1")}, 8 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			s := service(t, p, nil)
			to := p.Provider
			to.Addrs = c.addrs
			var worst time.Duration
			for range 6 { // Unbound picks a server at random
				began := time.Now()
				if err := s.Start(short(t, 10*time.Second), to, true); err != nil {
					t.Fatal(err)
				}
				for s.Check(short(t, 5*time.Second)) != nil {
					if time.Since(began) > 20*time.Second {
						t.Fatal("names never work")
					}
				}
				worst = max(worst, time.Since(began))
			}
			t.Logf("at most %v", worst)
			if worst > c.limit {
				t.Errorf("names worked only after %v", worst)
			}
		})
	}
}

// The first start of a new program can be slow, and that is no failure.
func TestSlowFirstStart(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	slow := filepath.Join(needLab(t), "slow-unbound")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nsleep 4\nexec /usr/sbin/unbound \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := service(t, p, func(o *Options) { o.Unbound = slow })
	if err := s.Start(short(t, 20*time.Second), p.Provider, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(short(t, 5*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestPortInUseChangesNothing(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	other, err := net.ListenPacket("udp", "127.0.0.1:53")
	if err != nil {
		t.Fatal(err)
	}
	s := service(t, p, nil)
	if err := s.Start(short(t, 5*time.Second), p.Provider, false); !errors.Is(err, ErrPortInUse) {
		t.Fatalf("got %v", err)
	}
	go func() {
		b := make([]byte, 512)
		n, from, _ := other.ReadFrom(b)
		_, _ = other.WriteTo(b[:n], from)
	}()
	c, _ := net.Dial("udp", "127.0.0.1:53")
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	_, _ = c.Write([]byte("still mine"))
	b := make([]byte, 64)
	if n, err := c.Read(b); err != nil || string(b[:n]) != "still mine" {
		t.Fatal("the other program was disturbed")
	}
	other.Close()
	if err := s.Start(short(t, 5*time.Second), p.Provider, false); err != nil {
		t.Fatalf("after the port became free: %v", err)
	}
}

func TestMissingProgram(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, func(o *Options) { o.Unbound = "/nowhere/unbound" })
	if err := s.Start(short(t, 5*time.Second), p.Provider, false); !errors.Is(err, ErrMissing) {
		t.Fatalf("got %v", err)
	}
	if l, err := net.Listen("tcp", "127.0.0.1:53"); err != nil {
		t.Fatal("the port was kept after a failure")
	} else {
		l.Close()
	}
}

// While a process is dead nothing answers, and afterwards the filter is active
// again without anybody asking for it.
func TestDeadProcessesComeBack(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, nil)
	ctx := short(t, 40*time.Second)
	if err := errors.Join(s.SetRules(ctx, map[string]*dns.Index{dns.Ads: rules("ads.site.lab")}, nil), s.Start(ctx, p.Provider, false), s.Check(ctx)); err != nil {
		t.Fatal(err)
	}
	lookup(t, s, "ads.site.lab", 1)
	if _, ok := s.Totals(ctx); !ok {
		t.Fatal("no totals")
	}
	for _, victim := range []string{"relay", "unbound"} {
		s.mu.Lock()
		pid := s.back.cmd.Process.Pid
		if victim == "relay" {
			pid = s.proc.PID()
		}
		s.mu.Unlock()
		proc, _ := os.FindProcess(pid)
		_ = proc.Kill()
		select {
		case <-s.Changed():
		case <-time.After(3 * time.Second):
			t.Fatalf("nobody noticed the death of %s", victim)
		}
		start := time.Now()
		for s.Check(ctx) != nil {
			if time.Since(start) > 10*time.Second {
				t.Fatalf("%s did not come back", victim)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Logf("%s back and checked after %v", victim, time.Since(start))
		if r := lookup(t, s, "ads.site.lab", 1); r.RCode != dnsmessage.RCodeNameError {
			t.Fatalf("not filtering after %s came back", victim)
		}
	}
	if tot, _ := s.Totals(ctx); tot.Blocked[dns.Ads] < 2 {
		t.Errorf("the totals were lost with the process: %+v", tot)
	}
}

// A signed "no" from the root covers every name between two endings. Unbound
// answers from it without asking anybody, unless that is turned off, and then a
// check would pass long after the provider is gone.
func TestCheckIsNeverAnsweredFromTheCache(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, nil)
	ctx := short(t, time.Minute)
	if err := s.SetRules(ctx, map[string]*dns.Index{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(ctx, p.Provider, false); err != nil {
		t.Fatal(err)
	}
	for range 40 {
		if err := s.Check(ctx); err != nil {
			t.Fatalf("with a working provider: %v", err)
		}
	}
	p.kill()
	time.Sleep(200 * time.Millisecond)
	const tries = 40
	errs := make(chan error, tries)
	for range tries {
		go func() { errs <- s.Check(short(t, 2*time.Second)) }()
	}
	passed := 0
	for range tries {
		if <-errs == nil {
			passed++
		}
	}
	if passed > 0 {
		t.Errorf("without a provider %d of %d checks still say that names resolve", passed, tries)
	}
}

// Two providers never share a cache, and names keep resolving while one
// replaces the other.
func TestNamesComeBackRightAfterFalseSignatures(t *testing.T) {
	p, other := startProvider(t, "dns.provider.test"), startProvider(t, "dns.provider.test")
	s := service(t, p, nil)
	ctx := short(t, 30*time.Second)
	zone := func(conf string) (string, string) {
		b, err := os.ReadFile(conf)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(b), "zonefile: ")
		file, _, _ := strings.Cut(rest, "\n")
		return string(b), file
	}
	text, right := zone(p.conf)
	_, wrong := zone(other.conf)
	forged := p.conf + ".forged"
	if err := os.WriteFile(forged, []byte(strings.Replace(text, right, wrong, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	p.kill()
	p.start(t, forged)
	if err := s.Start(ctx, p.Provider, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Check(ctx); !errors.Is(err, ErrValidation) {
		t.Fatalf("false signatures: %v", err)
	}
	p.kill()
	p.start(t, p.conf)
	// Unbound alone would go on refusing for a minute.
	if err := s.Check(ctx); err != nil {
		t.Errorf("the true provider is back: %v", err)
	}
	if r := lookup(t, s, "www.site.lab", 1); !r.Authentic {
		t.Errorf("got %+v", r)
	}
}

func TestSwitchHasNoGapAndNoSharedCache(t *testing.T) {
	a, b := startProvider(t, "dns.provider.test"), startProvider(t, "dns.provider.test")
	pem1, _ := os.ReadFile(a.ca)
	pem2, _ := os.ReadFile(b.ca)
	both := filepath.Join(needLab(t), "both.pem")
	if err := os.WriteFile(both, append(pem1, pem2...), 0o644); err != nil {
		t.Fatal(err)
	}
	s := service(t, a, func(o *Options) {
		o.CABundle, o.anchors = both, []string{a.anchor, b.anchor}
	})
	ctx := short(t, 30*time.Second)
	if err := errors.Join(s.Start(ctx, a.Provider, false), s.Check(ctx)); err != nil {
		t.Fatal(err)
	}
	lookup(t, s, "www.site.lab", 1)
	first := s.back.addr
	if err := s.Start(ctx, a.Provider, false); err != nil || s.back.addr != first {
		t.Fatalf("a working resolver was replaced: %v", err)
	}
	stop, failed := make(chan struct{}), atomic.Int64{}
	done := make(chan int)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				done <- n
				return
			default:
			}
			c, cancel := context.WithTimeout(ctx, time.Second)
			if r, err := dns.Exchange(c, "udp", s.Addrs()[0], "www.site.lab", 1); err != nil || r.RCode != 0 {
				failed.Add(1)
			}
			cancel()
			n++
		}
	}()
	time.Sleep(50 * time.Millisecond)
	if err := s.Start(ctx, b.Provider, false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	close(stop)
	if err := s.Check(ctx); err != nil {
		t.Errorf("after the switch: %v", err)
	}
	if n := <-done; failed.Load() != 0 || n < 20 {
		t.Errorf("%d of %d questions failed during the switch", failed.Load(), n)
	}
	b.kill()
	time.Sleep(50 * time.Millisecond)
	if r, err := dns.Exchange(short(t, 3*time.Second), "udp", s.Addrs()[0], "ads.site.lab", 1); err == nil && r.RCode == 0 {
		t.Error("an answer that only the first provider had given arrived")
	}
}
