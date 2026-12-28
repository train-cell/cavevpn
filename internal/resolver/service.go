package resolver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/dns/relay"
)

// Reasons why names do not resolve. They tell a person what to do, so they are
// kept apart.
var (
	ErrPortInUse   = relay.ErrPortInUse
	ErrMissing     = errors.New("the resolver program is not installed")
	ErrNotRunning  = errors.New("the resolver is not running")
	ErrFilter      = errors.New("the filter does not block")
	ErrUnreachable = errors.New("the DNS provider cannot be reached")
	ErrUntrusted   = errors.New("the DNS provider has a wrong certificate")
	ErrValidation  = errors.New("answers fail DNSSEC validation")
)

// Options describe the installation.
type Options struct {
	Unbound      string   // path of the program
	Bundled      bool     // it came with Cave VPN and is not the one of the system
	RelayCommand []string // starts the relay, see relay.Options
	Account      *relay.Account
	Dir          string // runtime directory that Account may enter
	CABundle     string
	Addrs        []netip.Addr // where applications ask; the first one is required
	Port         uint16

	anchors []string // tests have their own root
	roots   *x509.CertPool
}

// Service is the running DNS of this computer.
type Service struct {
	o       Options
	changed chan struct{}

	mu       sync.Mutex
	sockets  *relay.Sockets
	proc     *relay.Process
	back     *unbound
	provider Provider
	rules    relay.Setup
	base     relay.Totals // of relays that ended
	last     relay.Totals
	running  bool
	stop     context.CancelFunc
	seq      int

	look    sync.Mutex
	program Program
	seen    os.FileInfo // the file that program describes
}

// NewService prepares a service. Nothing runs before Start.
func NewService(o Options) *Service {
	return &Service{o: o, changed: make(chan struct{}, 1)}
}

// Changed gets a value whenever a process ended or came back, so earlier checks
// are no longer true.
func (s *Service) Changed() <-chan struct{} { return s.changed }

func (s *Service) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Addrs are the addresses to enter in the system settings.
func (s *Service) Addrs() []netip.AddrPort {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sockets == nil {
		return nil
	}
	return slices.Clone(s.sockets.Addrs)
}

// Reserve takes the port and returns the addresses names will be answered at.
// A guard has to know them before anything answers there, and a port that is
// taken shows before anything on the system was changed. Stop gives it back.
func (s *Service) Reserve() ([]netip.AddrPort, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reserveLocked(); err != nil {
		return nil, err
	}
	return slices.Clone(s.sockets.Addrs), nil
}

func (s *Service) reserveLocked() error {
	if s.sockets != nil {
		return nil
	}
	sockets, err := relay.Bind(s.o.Port, s.o.Addrs...)
	if err == nil {
		s.sockets = sockets
	}
	return err
}

// Program says which Unbound this computer uses.
type Program struct {
	Bundled bool
	Version string
}

var versionLine = regexp.MustCompile(`(?m)^Version ([0-9][0-9A-Za-z.+~-]{0,31})\r?$`)

// Program asks Unbound for its version, once for every file it sees. It is
// false when there is none that works.
func (s *Service) Program(ctx context.Context) (Program, bool) {
	s.look.Lock()
	defer s.look.Unlock()
	st, err := os.Stat(s.o.Unbound)
	if err != nil || st.IsDir() {
		return Program{}, false
	}
	if s.seen != nil && os.SameFile(st, s.seen) && st.ModTime().Equal(s.seen.ModTime()) && st.Size() == s.seen.Size() {
		return s.program, true
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.o.Unbound, "-V")
	cmd.Env, cmd.Dir, cmd.WaitDelay = []string{}, filepath.Dir(s.o.Unbound), 100*time.Millisecond
	if relay.Restrict(cmd, s.o.Account) != nil {
		return Program{}, false
	}
	out, err := cmd.Output()
	m := versionLine.FindSubmatch(out)
	if err != nil || m == nil {
		return Program{}, false
	}
	s.seen, s.program = st, Program{Bundled: s.o.Bundled, Version: string(m[1])}
	return s.program, true
}

// Running reports whether both processes are there.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running && alive(s.proc) && s.back.alive()
}

func alive(p *relay.Process) bool {
	if p == nil {
		return false
	}
	select {
	case <-p.Done():
		return false
	default:
		return true
	}
}

// Start makes provider answer. A working setup with the same provider stays as
// it is unless fresh is set. Otherwise the new resolver is ready before the old
// one stops, so names keep resolving during a change.
func (s *Service) Start(ctx context.Context, p Provider, fresh bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running && !fresh && s.provider.ID == p.ID && slices.Equal(s.provider.Addrs, p.Addrs) && alive(s.proc) && s.back.alive() {
		return nil
	}
	if err := s.reserveLocked(); err != nil {
		return err
	}
	back, err := s.startUnbound(ctx, p)
	if err == nil {
		old, oldRules := s.back, s.rules
		s.rules.Backend = back.addr
		if err = s.applyLocked(ctx); err == nil {
			s.back, s.provider = back, p
			// Answers that are on their way still arrive.
			if old != nil {
				time.AfterFunc(2*time.Second, old.close)
			}
		} else {
			s.rules = oldRules
			back.close()
		}
	}
	if err != nil {
		if !s.running {
			s.closeLocked()
		}
		return err
	}
	if !s.running {
		s.running = true
		watch, cancel := context.WithCancel(context.Background())
		s.stop = cancel
		go s.supervise(watch)
	}
	return nil
}

// applyLocked sends the rules, starting the relay when it is not there.
func (s *Service) applyLocked(ctx context.Context) error {
	if !alive(s.proc) {
		s.base, s.last = add(s.base, s.last), relay.Totals{}
		p, err := relay.Start(relay.Options{Command: s.o.RelayCommand, Sockets: s.sockets, Account: s.o.Account})
		if err != nil {
			return ErrNotRunning
		}
		s.proc = p
	}
	return s.proc.Apply(ctx, s.rules)
}

// SetRules replaces lists and exceptions. On an error the previous rules stay
// active.
func (s *Service) SetRules(ctx context.Context, lists map[string]*dns.Index, ex []dns.Exception) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.rules
	s.rules.Lists, s.rules.Exceptions = lists, ex
	if !s.running {
		return nil
	}
	err := s.applyLocked(ctx)
	if errors.Is(err, relay.ErrRefused) {
		s.rules = old
	}
	return err
}

// supervise brings a process back that ended by itself. Until then questions
// stay unanswered: the sockets are ours, so nobody else can answer either.
func (s *Service) supervise(ctx context.Context) {
	wait := 50 * time.Millisecond
	for {
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		proc, back := s.proc, s.back
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-proc.Done():
		case <-back.done:
		}
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		if s.proc != proc || s.back != back {
			s.mu.Unlock() // replaced on purpose
			continue
		}
		s.mu.Unlock()
		s.signal()
		start := time.Now()
		for {
			s.mu.Lock()
			if ctx.Err() != nil {
				s.mu.Unlock()
				return
			}
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := error(nil)
			if !s.back.alive() {
				var b *unbound
				if b, err = s.startUnbound(c, s.provider); err == nil {
					s.back, s.rules.Backend = b, b.addr
				}
			}
			if err == nil {
				err = s.applyLocked(c)
			}
			cancel()
			s.mu.Unlock()
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(2*wait, 5*time.Second)
		}
		s.signal()
		if time.Since(start) < time.Minute {
			// A process that ends again and again must not keep the CPU busy.
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(2*wait, 5*time.Second)
		} else {
			wait = 50 * time.Millisecond
		}
	}
}

// Stop ends both processes and gives the port back.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
}

func (s *Service) closeLocked() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	if s.proc != nil {
		if alive(s.proc) {
			c, cancel := context.WithTimeout(context.Background(), time.Second)
			if t, err := s.proc.Totals(c); err == nil {
				s.last = t
			}
			cancel()
		}
		s.base, s.last = add(s.base, s.last), relay.Totals{}
		s.proc.Close()
		s.proc = nil
	}
	if s.back != nil {
		s.back.close()
		s.back = nil
	}
	if s.sockets != nil {
		s.sockets.Close()
		s.sockets = nil
	}
	s.rules.Backend = netip.AddrPort{}
	s.running = false
}

func add(a, b relay.Totals) relay.Totals {
	out := relay.Totals{Queries: a.Queries + b.Queries, Dropped: a.Dropped + b.Dropped, Blocked: map[string]uint64{}}
	for _, t := range []relay.Totals{a, b} {
		for c, n := range t.Blocked {
			out.Blocked[c] += n
		}
	}
	return out
}

// Totals counts since the agent started. ok is false when nothing ever ran,
// which is not the same as zero.
func (s *Service) Totals(ctx context.Context) (t relay.Totals, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if alive(s.proc) {
		if t, err := s.proc.Totals(ctx); err == nil {
			s.last = t
		}
	}
	return add(s.base, s.last), s.proc != nil || s.base.Queries > 0
}

// Check proves with real questions that the whole path works: an allowed and a
// blocked name through the address applications use, and one question that no
// cache can answer, encrypted to the provider and validated.
func (s *Service) Check(ctx context.Context) error {
	if !s.Running() {
		return ErrNotRunning
	}
	s.mu.Lock()
	at, p := s.sockets.Addrs[0], s.provider
	s.mu.Unlock()
	if err := s.CheckFilter(ctx); err != nil {
		return err
	}
	r, err := ask(ctx, at, randomName())
	switch {
	case err == nil && r.RCode == dnsmessage.RCodeNameError && r.Authentic:
		return nil
	case err == nil && r.RCode == dnsmessage.RCodeNameError:
		return ErrValidation // the provider removed the signatures
	case err == nil && slices.ContainsFunc(r.Extended, bogus):
		return ErrValidation
	case ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled):
		return ctx.Err()
	}
	return s.diagnose(ctx, p)
}

// CheckFilter is the part of Check that does not leave this computer.
func (s *Service) CheckFilter(ctx context.Context) error {
	addrs := s.Addrs()
	if len(addrs) == 0 {
		return ErrNotRunning
	}
	errs := make(chan error, len(addrs))
	for _, at := range addrs {
		go func() {
			if r, err := ask(ctx, at, dns.CheckAllowed); err != nil || r.RCode != dnsmessage.RCodeSuccess {
				errs <- ErrNotRunning
			} else if r, err := ask(ctx, at, dns.CheckBlocked); err != nil {
				errs <- ErrNotRunning
			} else if r.RCode != dnsmessage.RCodeNameError {
				errs <- ErrFilter
			} else {
				errs <- nil
			}
		}()
	}
	var err error
	for range addrs {
		err = errors.Join(err, <-errs)
	}
	switch {
	case errors.Is(err, ErrFilter):
		return ErrFilter
	case err != nil:
		return ErrNotRunning
	}
	return nil
}

// ask repeats a question that got lost, quickly at first: on this computer an
// answer takes well under a millisecond. The last wait leaves time for a slow
// line, where the first question has to set up the encrypted connection. Then it
// gives up, so that the reason can still be found and told.
func ask(ctx context.Context, at netip.AddrPort, name string) (r dns.Reply, err error) {
	for _, wait := range []time.Duration{250 * time.Millisecond, time.Second, 3 * time.Second} {
		c, cancel := context.WithTimeout(ctx, wait)
		r, err = dns.Exchange(c, "udp", at, name, dnsmessage.TypeA)
		cancel()
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	return r, err
}

// randomName does not exist, so the answer is a signed "no" from the root and
// cannot come from a cache.
func randomName() string {
	b := make([]byte, 12)
	for i := range b {
		b[i] = 'a' + byte(rand.IntN(26))
	}
	return string(b)
}

// bogus recognises the extended errors that mean "validation failed".
func bogus(code uint16) bool { return code >= 5 && code <= 12 || code == 1 || code == 2 }

// diagnose finds out why the provider does not answer, by connecting to it the
// same way the resolver does.
func (s *Service) diagnose(ctx context.Context, p Provider) error {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	results := make(chan error, len(p.Addrs))
	for _, e := range p.Endpoints() {
		go func() {
			d := tls.Dialer{Config: &tls.Config{ServerName: p.TLSName, RootCAs: s.o.roots, MinVersion: tls.VersionTLS12}}
			conn, err := d.DialContext(c, "tcp", e.String())
			if err == nil {
				conn.Close()
			}
			results <- err
		}()
	}
	untrusted, connected := false, false
	for range p.Addrs {
		err := <-results
		var cert *tls.CertificateVerificationError
		untrusted = untrusted || errors.As(err, &cert)
		connected = connected || err == nil
	}
	switch {
	case connected:
		return ErrValidation // it is there and it is the right one, but its answers were refused
	case untrusted:
		return ErrUntrusted
	}
	return ErrUnreachable
}

// unbound is one instance of the validating resolver.
type unbound struct {
	addr netip.AddrPort
	cmd  *exec.Cmd
	dir  string
	done chan struct{}
}

func (u *unbound) alive() bool {
	if u == nil {
		return false
	}
	select {
	case <-u.done:
		return false
	default:
		return true
	}
}

func (u *unbound) close() {
	_ = u.cmd.Process.Signal(os.Interrupt)
	select {
	case <-u.done:
	case <-time.After(500 * time.Millisecond):
		_ = u.cmd.Process.Kill()
		<-u.done
	}
	_ = os.RemoveAll(u.dir)
}

func (s *Service) startUnbound(ctx context.Context, p Provider) (*unbound, error) {
	if st, err := os.Stat(s.o.Unbound); err != nil || st.IsDir() {
		return nil, ErrMissing
	}
	var err error
	for range 3 {
		var u *unbound
		if u, err = s.tryUnbound(ctx, p); err == nil || ctx.Err() != nil {
			return u, err
		}
	}
	return nil, err
}

func (s *Service) tryUnbound(ctx context.Context, p Provider) (*unbound, error) {
	at, err := freePort()
	if err != nil {
		return nil, err
	}
	s.seq++
	dir := filepath.Join(s.o.Dir, "resolver-"+strconv.Itoa(os.Getpid())+"-"+strconv.Itoa(s.seq))
	anchors := s.o.anchors
	if anchors == nil {
		anchors = rootKeys
	}
	conf, err := Config{Dir: dir, Listen: []netip.AddrPort{at}, Provider: p, CABundle: s.o.CABundle}.render(anchors)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(dir, "unbound.conf")
	if err := errors.Join(os.MkdirAll(s.o.Dir, 0o755), os.RemoveAll(dir), os.Mkdir(dir, 0o750), os.WriteFile(file, []byte(conf), 0o640), giveGroup(s.o.Account, dir, file)); err != nil {
		return nil, ErrNotRunning
	}
	cmd := exec.Command(s.o.Unbound, "-d", "-c", file)
	cmd.Env, cmd.Dir = []string{}, dir
	if err := relay.Restrict(cmd, s.o.Account); err != nil {
		return nil, ErrNotRunning
	}
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, ErrNotRunning
	}
	// For Sweep, in case this process is killed.
	_ = os.WriteFile(filepath.Join(dir, pidFile), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	u := &unbound{addr: at, cmd: cmd, dir: dir, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(u.done) }()
	// Ready means it answers, not that the process exists.
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && u.alive() && ctx.Err() == nil; time.Sleep(2 * time.Millisecond) {
		c, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		r, err := dns.Exchange(c, "udp", at, dns.CheckAllowed, dnsmessage.TypeA)
		cancel()
		if err == nil && r.RCode == dnsmessage.RCodeSuccess && u.alive() {
			return u, nil
		}
	}
	u.close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, ErrNotRunning
}

// freePort finds a port on this computer that nobody uses for UDP or TCP.
func freePort() (netip.AddrPort, error) {
	for range 20 {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return netip.AddrPort{}, err
		}
		at := c.LocalAddr().(*net.UDPAddr).AddrPort()
		ln, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(at))
		c.Close()
		if err == nil {
			ln.Close()
			return at, nil
		}
	}
	return netip.AddrPort{}, ErrNotRunning
}
