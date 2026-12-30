package engine

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/platform"
)

// detailNoAnswer comes with a passed check: the packets of this family go into
// the tunnel, and nobody has seen an answer to them.
const detailNoAnswer = "FAMILY_NOT_ANSWERED"

// These come with the public address when only one of two families is confirmed.
const (
	detailNoV4 = "IPV4_NOT_CONFIRMED"
	detailNoV6 = "IPV6_NOT_CONFIRMED"
)

const (
	probeLimit = 5 * time.Second
	localTTL   = 90 * time.Second
	watchedGap = 30 * time.Second // between checks while a window is open
	quietGap   = 60 * time.Second

	addressGap      = 5 * time.Minute
	addressGapMovie = 30 * time.Minute // a film is not interrupted to measure
)

func (e *Engine) verify(ctx context.Context, plan platform.Plan) (platform.Verification, error) {
	return ask(ctx, e, func(ctx context.Context) (platform.Verification, error) { return e.o.Adapter.Verify(ctx, plan) })
}

// findings are the results of one round of checks.
type findings struct {
	proofs   map[string]proof
	required []string
	ip       addresses
}

// addresses is what the service said about the public address. The addresses
// stay in memory, and only for as long as somebody needs them.
type addresses struct {
	status string
	v4, v6 netip.Addr
	old    bool   // nobody said it now: the last answer was wrong and still counts
	silent string // the family without an answer, when the other one got its own
}

// proven is how the evidence shows it. ok is false when nobody was asked.
func (a addresses) proven() (status, detail string, ok bool) {
	switch a.status {
	case ipVerified:
		return pass, "", true
	case ipObserved:
		return unknown, ReasonUnconfirmed, true
	case ipMismatch:
		return failed, ReasonMismatch, true
	case ipUnreachable:
		return failed, orElse(map[string]string{"ipv4": detailNoV4, "ipv6": detailNoV6}[a.silent], ReasonVerifier), true
	}
	return "", "", false
}

// check proves everything about a link at the same time. Nothing here depends
// on the order, and the slowest question decides how long it takes.
func (e *Engine) check(ctx context.Context, l *link, plan platform.Plan, address bool) findings {
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()
	f := findings{proofs: map[string]proof{}}
	var (
		wg                  sync.WaitGroup
		v                   platform.Verification
		vErr, dErr          error
		vTook, dTook, iTook time.Duration
	)
	timed := func(took *time.Duration, do func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer crash.Report()
			begin := time.Now()
			do()
			*took = time.Since(begin)
		}()
	}
	timed(&vTook, func() {
		v, vErr = e.verify(ctx, plan)
	})
	timed(&dTook, func() { dErr = e.askNames(ctx, l) })
	if address {
		timed(&iTook, func() { f.ip = e.askAddress(ctx, l) })
	}
	wg.Wait()

	now, mono := e.now(), e.mono()
	put := func(check string, r platform.Finding, took time.Duration) {
		p := proof{status: orElse(r.Status, unknown), detail: r.ReasonCode, wall: now, at: mono, ttl: localTTL}
		f.proofs[check] = p
		// Where nobody answered, the time is the work of this computer and no round
		// trip. Such a number would look like a very fast connection.
		if p.status == pass && p.detail != detailNoAnswer || p.status == failed {
			e.tellProbe(agentapi.Probe{Check: check, Outcome: outcome(p.status == pass, vErr), Duration: took})
		}
	}
	put(CheckTunnel, v.Tunnel, vTook)
	put(CheckRoute, v.Route, vTook)
	put(CheckBlock, v.Block, vTook)
	f.proofs[CheckBlock] = e.blockProof(plan, v.Block)
	put(CheckV4, v.EgressV4, vTook)
	put(CheckV6, v.EgressV6, vTook)
	// The system points at the right place, and the answer comes from there. The
	// adapter knows the first. It asks a question as well, but only to see which
	// families answer: ours decides whether names do.
	put(CheckDNS, e.heard(v.DNS, dErr), dTook)
	if l.mode() == ModeFilters {
		for _, c := range []string{CheckTunnel, CheckRoute, CheckV4, CheckV6} {
			delete(f.proofs, c)
		}
	}
	f.required = required(l, f.proofs)
	return f
}

func outcome(ok bool, err error) string {
	switch {
	case ok:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "error"
}

// required lists what has to be proven for this link.
func required(l *link, proofs map[string]proof) []string {
	if l.mode() == ModeFilters {
		return []string{CheckDNS}
	}
	r := []string{CheckTunnel, CheckRoute, CheckDNS, CheckV4, CheckV6}
	// Where the exit does not carry a family of addresses, only the guard holds it
	// back. Then the guard is what is wrong, and not the exit.
	if guard := proofs[CheckBlock]; guard.status != pass {
		r = slices.DeleteFunc(r, func(c string) bool {
			p := proofs[c]
			return (c == CheckV4 || c == CheckV6) && p.status == guard.status && p.detail == guard.detail
		})
	}
	if l.strict() {
		return append(r, CheckBlock)
	}
	// Without a strict guard a network can offer routes around the tunnel. The
	// tunnel works, so say what the network does instead of failing.
	if p := proofs[CheckRoute]; p.status == unknown && p.detail == ReasonBypass {
		p.reason = ReasonBypass
		proofs[CheckRoute] = p
		r = slices.DeleteFunc(r, func(c string) bool { return c == CheckRoute })
	}
	return r
}

// taken reports whether something on this computer took away or changed what the
// last attempt had made: the tunnel, its routes or its DNS. The exit has no part in
// that, and the DNS of the system forgets it with every restart of its service.
func (f findings) taken() bool {
	t := f.proofs[CheckTunnel].detail
	return t == "TUNNEL_DOWN" || t == "TUNNEL_CHANGED" || f.proofs[CheckRoute].status == failed || f.proofs[CheckDNS].detail == "DNS_NOT_MANAGED"
}

// judge names the first required check that did not pass.
func (f findings) judge() *failure {
	for _, c := range checkOrder {
		p := f.proofs[c]
		if !slices.Contains(f.required, c) || p.status == pass || p.status == unsupported && (c == CheckV4 || c == CheckV6) {
			continue
		}
		if c == CheckBlock && p.status == unknown && (p.detail == ReasonUnseen || p.detail == "") {
			return broken(ReasonOffline, p.detail)
		}
		if c == CheckDNS {
			return &failure{reason: ReasonDNS, detail: p.detail, silent: p.status != failed || slices.Contains(silences, p.detail)}
		}
		detail := p.detail
		if c == CheckTunnel || c == CheckRoute {
			detail = orElse(detail, "TIMEOUT") // no answer before the check had to end
		}
		return broken(checkReason[c], detail)
	}
	return nil
}

// askNames proves that a name is really looked up at the other end. This is
// also what tells a silent tunnel from a dead one: an old handshake alone says
// nothing.
func (e *Engine) askNames(ctx context.Context, l *link) error {
	if l.local() {
		return e.o.Resolver.Check(ctx)
	}
	errs := make(chan error, len(l.plan.DNS.Servers))
	for _, s := range l.plan.DNS.Servers {
		go func() { defer crash.Report(); errs <- e.o.Probe(ctx, s) }()
	}
	var err error
	for range l.plan.DNS.Servers {
		if err = <-errs; err == nil {
			return nil
		}
	}
	return err
}

// askAddress asks the chosen service which address it sees, once per IP family
// the exit carries. What it returns already counts the last answers in, see
// judged. To switch the service off is no right answer either: where a wrong
// address stops traffic, it goes on doing that.
func (e *Engine) askAddress(ctx context.Context, l *link) addresses {
	e.mu.Lock()
	url := val(e.m.prefs.ExitIPVerifierURL)
	e.mu.Unlock()
	if l.mode() == ModeFilters || l.mode() == ModeHome {
		return addresses{status: ipNotConfigured}
	}
	if url == "" {
		return e.notAsked(l)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := e.co.consent.watch(cancel) // switched off meanwhile
	defer stop()
	begin := time.Now()
	var a addresses
	var wg sync.WaitGroup
	for _, fam := range l.families {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer crash.Report()
			got, err := e.o.Address(ctx, url, fam == "ipv4", l.plan.DNS.Servers)
			switch {
			case err != nil:
			case fam == "ipv4":
				a.v4 = got
			default:
				a.v6 = got
			}
		}()
	}
	wg.Wait()
	e.mu.Lock()
	same := val(e.m.prefs.ExitIPVerifierURL) == url
	e.mu.Unlock()
	if !same {
		// One family may have got its answer before that. A wrong one still counts.
		e.judged(l, a)
		return e.notAsked(l)
	}
	e.tellProbe(agentapi.Probe{Check: CheckExitIP, Outcome: outcome(a.v4.IsValid() || a.v6.IsValid(), context.Cause(ctx)), Duration: time.Since(begin)})
	return e.judged(l, a)
}

// notAsked is what counts while nobody may be asked.
func (e *Engine) notAsked(l *link) addresses {
	if (l.strict() || l.needsIP()) && e.seenWrong(l) {
		return addresses{status: ipMismatch, old: true}
	}
	return addresses{status: ipNotConfigured}
}

// consent ends running questions to a service when the person switches it off.
type consent struct {
	mu   sync.Mutex
	next int
	run  map[int]func()
}

func (c *consent) watch(cancel func()) (stop func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run == nil {
		c.run = map[int]func(){}
	}
	c.next++
	id := c.next
	c.run[id] = cancel
	return func() { c.mu.Lock(); delete(c.run, id); c.mu.Unlock() }
}

func (c *consent) withdraw() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.run {
		f()
	}
}
