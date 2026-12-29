package enginetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
)

// verdict is what one answer says about the thing that was asked for.
type verdict int

const (
	silent verdict = iota // nobody said anything, so nothing is known
	right
	wrong
)

func aboutNames(err error) verdict {
	switch {
	case err == nil:
		return right
	case errors.Is(err, resolver.ErrValidation), errors.Is(err, resolver.ErrUntrusted), errors.Is(err, resolver.ErrFilter):
		return wrong
	}
	return silent
}

func aboutFinding(f platform.Finding) verdict {
	switch {
	case f.Status == "pass", f.Status == "unsupported", f.ReasonCode == "DNS_UNAVAILABLE":
		return right // where this computer asks is right, also when nobody answers
	case f.Status == "fail":
		return wrong
	}
	return silent
}

// outcome is what every question is answered with for a while.
type outcome struct {
	name     string
	names    error
	address  string // empty when the service says nothing
	address6 string // the same for IPv6
	findings map[string]platform.Finding
	still    bool // the tunnel brings nothing
	local    bool // only a resolver on this computer can find this out
}

func finding(status, reason string) platform.Finding {
	return platform.Finding{Status: status, ReasonCode: reason}
}

const (
	ofExit     = "198.51.100.7" // the right address of the exit
	ofSomebody = "198.51.100.99"

	ofExit6     = "2001:db8:7::7"
	ofSomebody6 = "2001:db8:99::99"
)

func aboutAddress(a netip.Addr, err error) verdict {
	switch {
	case err != nil:
		return silent
	case a == addr(ofExit), a == addr(ofExit6):
		return right
	}
	return wrong
}

var outcomes = func() []outcome {
	out := []outcome{
		{name: "right", address: ofExit},
		{name: "names late", names: resolver.ErrNoAnswer, address: ofExit},
		{name: "names unreachable", names: resolver.ErrUnreachable, address: ofExit},
		{name: "names forged", names: resolver.ErrValidation, address: ofExit, local: true},
		{name: "names unfiltered", names: resolver.ErrFilter, address: ofExit, local: true},
		{name: "resolver ended", names: resolver.ErrNotRunning, address: ofExit, local: true},
		{name: "address wrong", address: ofSomebody},
		{name: "address silent"},
		{name: "IPv6 address wrong, IPv4 right", address: ofExit, address6: ofSomebody6},
		{name: "IPv6 address wrong, IPv4 silent", address6: ofSomebody6},
		{name: "IPv4 address right, IPv6 silent", address: ofExit, address6: "-"},
		{name: "IPv6 address right, IPv4 silent", address6: ofExit6},
		{name: "IPv4 address wrong, IPv6 right", address: ofSomebody, address6: ofExit6},
		{name: "address wrong, names late", names: resolver.ErrNoAnswer, address: ofSomebody},
		{name: "address silent, names late", names: resolver.ErrNoAnswer},
		{name: "address silent, names forged", names: resolver.ErrValidation, local: true},
		{name: "nothing comes back", names: resolver.ErrNoAnswer, still: true},
		{name: "nobody can tell where names go", names: resolver.ErrNoAnswer, address: ofExit, findings: map[string]platform.Finding{"dns": finding("unknown", "DNS_NOT_MANAGED")}},
		{name: "names late, route lost", names: resolver.ErrNoAnswer, address: ofExit, findings: map[string]platform.Finding{"route": finding("fail", "ROUTE_OUTSIDE_TUNNEL")}},
		{name: "names late, guard gone", names: resolver.ErrNoAnswer, address: ofExit, findings: map[string]platform.Finding{"block": finding("fail", "GUARD_MISSING")}},
	}
	named := len(out)
	for check, fs := range map[string][]platform.Finding{
		"tunnel":   {finding("fail", "NO_HANDSHAKE"), finding("unknown", "NO_HANDSHAKE")},
		"route":    {finding("fail", "ROUTE_OUTSIDE_TUNNEL"), finding("unknown", "BYPASS_ROUTE")},
		"block":    {finding("fail", "GUARD_MISSING"), finding("unknown", "FLOW_NOT_OBSERVED")},
		"dns":      {finding("fail", "DNS_NOT_MANAGED")},
		"egressV4": {finding("fail", "ROUTE_OUTSIDE_TUNNEL"), finding("unknown", "")},
	} {
		for _, f := range fs {
			out = append(out, outcome{name: check + " " + f.Status, address: ofExit, findings: map[string]platform.Finding{check: f}})
		}
	}
	slices.SortStableFunc(out[named:], func(a, b outcome) int { return strings.Compare(a.name, b.name) })
	for i, o := range out {
		switch {
		case o.address6 == "-":
			out[i].address6 = ""
		case o.address6 == "" && o.address == ofSomebody:
			out[i].address6 = ofSomebody6
		case o.address6 == "" && o.address != "":
			out[i].address6 = ofExit6
		}
	}
	return out
}()

// secondQuestion is how long a wrong answer may stand before it has to have a
// consequence: the rest of that check, a second, and one more check.
const secondQuestion = 12 * time.Second

// scene is a connection whose answers change.
type scene struct {
	w    *world
	a, b *app // b only looks

	mu    sync.Mutex
	since map[string]time.Time // questions whose last answer was wrong
	next  map[string]func()    // what happens after the next answer to one
	still atomic.Bool
	slow  atomic.Bool
	said  []string
}

func (s *scene) complain(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.said) < 3 {
		s.said = append(s.said, fmt.Sprintf(format, args...))
	}
}

func (s *scene) hears(question string, v verdict) {
	s.mu.Lock()
	switch _, ok := s.since[question]; {
	case v == right:
		delete(s.since, question)
	case v == wrong && !ok:
		s.since[question] = time.Now()
	}
	f := s.next[question]
	delete(s.next, question)
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

// answers sets what one kind of question gets from now on.
func (s *scene) answers(question string, o outcome) {
	switch question {
	case "names":
		s.w.dns.set(func(d *fakeDNS) { d.checkErr = o.names })
		s.w.mu.Lock()
		s.w.probeErr = o.names
		s.w.mu.Unlock()
		if errors.Is(o.names, resolver.ErrNotRunning) {
			select {
			case s.w.dns.changed <- struct{}{}:
			default:
			}
		}
	case "address", "address6":
		s.w.mu.Lock()
		defer s.w.mu.Unlock()
		s.w.address, s.w.addrErr = maps.Clone(s.w.address), nil
		v4 := question == "address"
		delete(s.w.address, v4) // which is no answer
		if a := map[bool]string{true: o.address, false: o.address6}[v4]; a != "" {
			s.w.address[v4] = addr(a)
		}
	case "tunnel": // stands for everything the system itself tells
		s.still.Store(o.still)
		s.slow.Store(errors.Is(o.names, resolver.ErrNoAnswer))
		s.w.os.set(func(f *fakeOS) { f.broken = maps.Clone(o.findings) })
	}
}

var questions = []string{"names", "address", "address6", "tunnel"}

func (s *scene) become(o outcome) {
	for _, q := range questions {
		s.answers(q, o)
	}
}

func (s *scene) opened() {
	if s.b == nil {
		return
	}
	if now := say(s.b.snap()); strings.HasPrefix(now, "BLOCKED") {
		s.complain("it says %s at the moment applications get through", now)
	}
}

// watch looks at two things for a while. Applications never pass after a wrong
// answer until the right one, and nobody says "blocked" while they do.
func (s *scene) watch(d time.Duration, strict bool) {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		flows := s.w.os.flows()
		if flows[len(flows)-1] == "closed" {
			continue
		}
		s.mu.Lock()
		for q, at := range s.since {
			if strict && time.Since(at) > secondQuestion && len(s.said) == 0 {
				s.said = append(s.said, fmt.Sprintf("%v after a wrong answer about %s applications reach %q", time.Since(at), q, flows[len(flows)-1]))
			}
		}
		s.mu.Unlock()
		now := say(s.b.snap())
		if strings.HasPrefix(now, "BLOCKED") && len(s.w.os.flows()) == len(flows) {
			s.complain("it says %s while applications reach %q", now, flows[len(flows)-1])
		}
	}
}

// moments are when the first outcome turns into the second one.
var moments = []string{"at the next question", "with another network", "with a new agent", "after a minute"}

func play(t *testing.T, kind, policy, moment string, first, second outcome) (said []string) {
	in(t, func(w *world) {
		w.address[false] = addr(ofExit6)
		w.start()
		a := w.app(ann)
		a.watch(true)
		x := a.addExitWith("Athens", strings.NewReplacer("Address = ", "Address = fd00:7::2/128, ", "AllowedIPs = ", "AllowedIPs = ::/0, ").Replace(wg(athens, "")))
		a.addProfile("p1", set{"failureMode": "strict"})
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.known(x)
		a.addProfile("p2", set{"dnsPolicy": policy, "failureMode": map[bool]string{true: "manual", false: "strict"}[kind == "manual"], "blockWithoutExitIp": kind == "needs the address"})
		a.wantOp(a.connect("p2"), "ok", "")
		s := &scene{w: w, a: a, b: w.app(ann), since: map[string]time.Time{}, next: map[string]func(){}}
		w.mu.Lock()
		w.told = s.hears
		w.mu.Unlock()
		w.os.set(func(o *fakeOS) { o.opens = s.opened })
		w.os.hook(func(ctx context.Context, step string) error {
			if step == "Verify" && s.slow.Load() { // it waits for names as well
				select {
				case <-ctx.Done():
				case <-time.After(4 * time.Second):
				}
			}
			return nil
		})
		quit := make(chan struct{})
		defer close(quit)
		go func() {
			for {
				select {
				case <-quit:
					return
				case <-time.After(time.Second):
				}
				w.os.set(func(o *fakeOS) {
					if o.tx += 900; !s.still.Load() {
						o.rx += 9000
					}
				})
			}
		}()
		strict, rev := kind != "manual", a.snap().Revision
		time.Sleep(5 * time.Second)

		s.become(first)
		if moment != "after a minute" {
			s.mu.Lock()
			for _, q := range questions {
				s.next[q] = func() { s.answers(q, second) }
			}
			s.mu.Unlock()
		}
		// It asks everything now, and not in half a minute.
		go func() { // the answer may never come, when the agent dies
			_, _ = s.a.c.Do(context.Background(), contracts.Envelope{Command: "health.run", IdempotencyKey: "look-now-0001", ExpectedRevision: &rev,
				Payload: []byte(`{"checks":["dns","exitIp"],"revealExitIp":false}`)})
		}()
		switch moment {
		case "with another network":
			time.Sleep(20 * time.Millisecond) // the address service needs 40 to answer
			w.os.move(platform.NetworkInfo{ID: "net-cafe", Kind: "wifi"})
		case "with a new agent":
			s.watch(7*time.Second, strict)
			s.b = nil
			w.crash()
			s.a, s.b = w.app(ann), w.app(ann)
		case "after a minute":
			s.watch(time.Minute, strict)
			s.become(second)
		}
		s.watch(50*time.Second, strict)

		// Closed for ever would satisfy both, so it has to come back as well.
		s.mu.Lock()
		clear(s.next)
		s.mu.Unlock()
		s.become(outcomes[0])
		patience := 3 * time.Minute
		if quiet := func(o outcome) bool { return o.address == "" && o.address6 == "" }; quiet(first) && quiet(second) {
			patience = 6 * time.Minute // a service that never answers is asked less and less often
		}
		for end := time.Now().Add(patience); ; {
			s.watch(time.Second, strict)
			if now := say(s.b.snap()); now == "EXIT_ACTIVE" && w.os.now() != "closed" {
				break
			} else if time.Now().After(end) {
				s.complain("everything is right for %v, and it still says %s", patience, now)
				break
			}
		}
		said = s.said
	})
	return said
}

// TestAnswersThatChange lets every outcome turn into every other one between two
// questions. CAVEVPN_ALL=1 also turns them at other moments, and tries profiles
// that need the address and names from the exit.
func TestAnswersThatChange(t *testing.T) {
	kinds, policies, when := []string{"strict", "manual"}, []string{"local-filter"}, moments[:1]
	if os.Getenv("CAVEVPN_ALL") != "" {
		kinds, policies, when = append(kinds, "needs the address"), append(policies, "tunnel"), moments
	}
	var cells atomic.Int64
	t.Cleanup(func() { t.Logf("%d changes", cells.Load()) })
	for _, kind := range kinds {
		for _, policy := range policies {
			for _, moment := range when {
				for _, first := range outcomes {
					t.Run(strings.Join([]string{kind, policy, moment, first.name}, "/"), func(t *testing.T) {
						t.Parallel()
						for _, second := range outcomes {
							if policy == "tunnel" && (first.local || second.local) {
								continue
							}
							cells.Add(1)
							for _, s := range play(t, kind, policy, moment, first, second) {
								t.Errorf("then %s: %s", second.name, s)
							}
						}
					})
				}
			}
		}
	}
}
