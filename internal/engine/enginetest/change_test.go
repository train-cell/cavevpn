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
	"testing/synctest"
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
		{name: "names late, IPv4 lost", names: resolver.ErrNoAnswer, address: ofExit, findings: map[string]platform.Finding{"egressV4": finding("fail", "ROUTE_OUTSIDE_TUNNEL")}},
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
	w *world
	a *app
	b atomic.Pointer[app] // only looks, also from the goroutines of the agent

	mu    sync.Mutex
	since map[string]time.Time // questions whose last answer was wrong
	next  map[string]func()    // what happens after the next answer to one
	still atomic.Bool
	slow  atomic.Bool
	said  []string
	n     int // of the change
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
	b := s.b.Load()
	if b == nil {
		return
	}
	if now := say(b.snap()); strings.HasPrefix(now, "BLOCKED") {
		s.complain("it says %s at the moment applications get through", now)
	}
}

// watch looks at two things for a while. Applications never pass after a wrong
// answer until the right one, and nobody says "blocked" while they do. It looks
// at what an app was told last. Asking every time would take most of the time of
// this test, so that is done now and then, and has to give the same.
func (s *scene) watch(d time.Duration, strict bool) {
	b := s.b.Load()
	for i, end := 1, time.Now().Add(d); time.Now().Before(end); i++ {
		time.Sleep(200 * time.Millisecond)
		told := b.told()
		if i%20 == 0 {
			now := say(b.snap())
			if synctest.Wait(); now != told && b.told() == told {
				s.complain("an app was told %s, and whoever asks reads %s", told, now)
			}
		}
		flow := s.w.os.now()
		if flow == "closed" {
			continue
		}
		s.mu.Lock()
		for q, at := range s.since {
			if strict && time.Since(at) > secondQuestion && len(s.said) == 0 {
				s.said = append(s.said, fmt.Sprintf("%v after a wrong answer about %s applications reach %q", time.Since(at), q, flow))
			}
		}
		s.mu.Unlock()
		if strings.HasPrefix(told, "BLOCKED") && b.told() == told && s.w.os.now() == flow {
			s.complain("it says %s while applications reach %q", told, flow)
		}
	}
}

// twoFamilies adds IPv6 to a configuration.
func twoFamilies(conf string) string {
	return strings.NewReplacer("Address = ", "Address = fd00:7::2/128, ", "AllowedIPs = ", "AllowedIPs = ::/0, ").Replace(conf)
}

// moments are when the first outcome turns into the second one.
var moments = []string{"at the next question", "with another network", "with a new agent", "after a minute"}

// sceneOf begins with a connection of one kind that works.
func sceneOf(w *world, kind, policy string) *scene {
	w.address[false] = addr(ofExit6)
	w.start()
	a := w.app(ann)
	a.watch(true)
	x := a.addExitWith("Athens", twoFamilies(wg(athens, "")))
	a.addProfile("p1", set{"failureMode": "strict"})
	a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
	a.known(x)
	a.addProfile("p2", set{"dnsPolicy": policy, "failureMode": map[bool]string{true: "manual", false: "strict"}[kind == "manual"], "blockWithoutExitIp": kind == "needs the address"})
	a.wantOp(a.connect("p2"), "ok", "")
	b := w.app(ann)
	b.watch(true)
	s := &scene{w: w, a: a, since: map[string]time.Time{}, next: map[string]func(){}}
	s.b.Store(b)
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
	return s
}

// traffic goes on until the returned function is called.
func (s *scene) traffic() (stop func()) {
	quit := make(chan struct{})
	go func() {
		for {
			select {
			case <-quit:
				return
			case <-time.After(time.Second):
			}
			s.w.os.set(func(o *fakeOS) {
				if o.tx += 900; !s.still.Load() {
					o.rx += 9000
				}
			})
		}
	}()
	return func() { close(quit) }
}

// play lets one outcome turn into another one, and ends with a connection that
// works again. It reports what was wrong on the way.
func (s *scene) play(c change) []string {
	w, strict, rev := s.w, c.kind != "manual", s.a.snap().Revision
	s.n++
	time.Sleep(5 * time.Second)

	s.become(c.first)
	if c.moment != "after a minute" {
		s.mu.Lock()
		for _, q := range questions {
			s.next[q] = func() { s.answers(q, c.second) }
		}
		s.mu.Unlock()
	}
	// It asks everything now, and not in half a minute.
	asks, key := s.a, fmt.Sprintf("look-now-%04d", s.n)
	go func() { // the answer may never come, when the agent dies
		_, _ = asks.c.Do(context.Background(), contracts.Envelope{Command: "health.run", IdempotencyKey: key, ExpectedRevision: &rev,
			Payload: []byte(`{"checks":["dns","exitIp"],"revealExitIp":false}`)})
	}()
	switch c.moment {
	case "with another network":
		time.Sleep(20 * time.Millisecond) // the address service needs 40 to answer
		w.os.move(platform.NetworkInfo{ID: fmt.Sprint("net-", s.n), Kind: "wifi"})
	case "with a new agent":
		s.watch(7*time.Second, strict)
		s.b.Store(nil)
		w.crash()
		a, b := w.app(ann), w.app(ann)
		b.watch(true)
		s.a = a
		s.b.Store(b)
	case "after a minute":
		s.watch(time.Minute, strict)
		s.become(c.second)
	}
	s.watch(50*time.Second, strict)

	// Closed for ever would satisfy both, so it has to come back as well.
	s.mu.Lock()
	clear(s.next)
	s.mu.Unlock()
	s.become(outcomes[0])
	patience := 3 * time.Minute
	quiet := func(o outcome) bool {
		return (o.address == "" || o.address6 == "") && o.address != ofSomebody && o.address6 != ofSomebody6
	}
	if quiet(c.first) && quiet(c.second) {
		patience = 6 * time.Minute // a service that never answers for both families is asked less and less often
	}
	for end := time.Now().Add(patience); ; {
		s.watch(time.Second, strict)
		if now := say(s.b.Load().snap()); now == "EXIT_ACTIVE" && w.os.now() != "closed" {
			break
		} else if time.Now().After(end) {
			s.complain("everything is right for %v, and it still says %s", patience, now)
			break
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.said
}

// change is one pair of outcomes and the circumstances.
type change struct {
	kind, policy, moment string
	first, second        outcome
}

var (
	profileKinds = []string{"strict", "manual", "needs the address"}
	dnsPolicies  = []string{"local-filter", "tunnel"}

	// dangerous has one outcome of every kind that can let applications out or
	// say something untrue, and the good one.
	dangerous = []string{"right", "names late", "names forged", "address wrong", "address silent", "IPv6 address wrong, IPv4 right", "nothing comes back", "route fail", "block fail"}
)

// everyChange is every outcome after every other one, for every kind of profile,
// both ways to get names and all moments.
func everyChange() (out []change) {
	for _, kind := range profileKinds {
		for _, policy := range dnsPolicies {
			for _, moment := range moments {
				for _, first := range outcomes {
					for _, second := range outcomes {
						out = append(out, change{kind, policy, moment, first, second})
					}
				}
			}
		}
	}
	return slices.DeleteFunc(out, change.impossible)
}

func (c change) impossible() bool { return c.policy == "tunnel" && (c.first.local || c.second.local) }

// someChanges is what a normal run takes from that:
//
//   - every dangerous outcome after every other one, between two questions, in a
//     strict and in a manual profile with local filters,
//   - for every kind of profile and both ways to get names, every outcome once as
//     the first and once as the second one, at changing moments.
//
// It leaves out the other pairs of harmless outcomes, the dangerous pairs at the
// other moments, and those of a profile that needs the address or gets its names
// from the exit. CAVEVPN_ALL=1 takes all of them.
func someChanges() (out []change) {
	for _, kind := range profileKinds[:2] {
		for _, first := range outcomes {
			for _, second := range outcomes {
				if slices.Contains(dangerous, first.name) && slices.Contains(dangerous, second.name) {
					out = append(out, change{kind, dnsPolicies[0], moments[0], first, second})
				}
			}
		}
	}
	for i, kind := range profileKinds {
		for j, policy := range dnsPolicies {
			of := outcomes
			if policy == "tunnel" {
				of = slices.DeleteFunc(slices.Clone(of), func(o outcome) bool { return o.local })
			}
			for n, first := range of {
				out = append(out, change{kind, policy, moments[(n+i+j)%len(moments)], first, of[(n+2*i+j+1)%len(of)]})
			}
		}
	}
	return out
}

// TestAnswersThatChange lets one outcome turn into another one. A few changes of
// the same kind follow each other on one computer, because setting one up takes
// longer than the change.
func TestAnswersThatChange(t *testing.T) {
	const together = 9
	changes := someChanges()
	if os.Getenv("CAVEVPN_ALL") != "" {
		changes = everyChange()
	}
	var played atomic.Int64
	t.Cleanup(func() {
		if n := int(played.Load()); n != len(changes) && !t.Failed() {
			t.Errorf("%d of %d changes", n, len(changes))
		} else {
			t.Logf("%d changes", n)
		}
	})
	for i := 0; i < len(changes); {
		first, n := changes[i], 1
		for n < together && i+n < len(changes) && changes[i+n].kind == first.kind && changes[i+n].policy == first.policy {
			n++
		}
		rest := changes[i : i+n]
		i += n
		t.Run(fmt.Sprintf("%s/%s/%d", first.kind, first.policy, i), func(t *testing.T) {
			t.Parallel()
			for len(rest) > 0 { // after a failure with another computer
				in(t, func(w *world) {
					s := sceneOf(w, first.kind, first.policy)
					defer s.traffic()()
					for good := true; good && len(rest) > 0; rest = rest[1:] {
						c := rest[0]
						for _, said := range s.play(c) {
							t.Errorf("%s, then %s %s: %s", c.first.name, c.second.name, c.moment, said)
							good = false
						}
						played.Add(1)
					}
				})
			}
		})
	}
}

// What a normal run leaves out must not grow without anybody noticing.
func TestSelectionOfChanges(t *testing.T) {
	some, all := someChanges(), everyChange()
	key := func(c change) string {
		return strings.Join([]string{c.kind, c.policy, c.moment, c.first.name, c.second.name}, "/")
	}
	known := map[string]bool{}
	for _, c := range all {
		known[key(c)] = true
	}
	seen := map[string]bool{}
	for _, c := range some {
		if !known[key(c)] {
			t.Errorf("%s is not one of all changes", key(c))
		}
		for _, k := range []string{"first " + c.first.name, "second " + c.second.name} {
			seen[k], seen[c.kind+c.policy+k] = true, true
		}
		seen[key(c)], seen[c.kind+c.moment], seen[c.policy+c.moment] = true, true, true
	}
	for _, o := range outcomes {
		for _, side := range []string{"first ", "second "} {
			for _, kind := range profileKinds {
				if !seen[kind+dnsPolicies[0]+side+o.name] || !o.local && !seen[kind+dnsPolicies[1]+side+o.name] {
					t.Errorf("%s never comes %sin a profile that is %s", o.name, side, kind)
				}
			}
		}
	}
	for _, m := range moments {
		for _, x := range append(slices.Clone(profileKinds), dnsPolicies...) {
			if !seen[x+m] {
				t.Errorf("nothing changes %s with %s", m, x)
			}
		}
	}
	for _, first := range dangerous {
		for _, second := range dangerous {
			for _, kind := range profileKinds[:2] {
				if k := strings.Join([]string{kind, dnsPolicies[0], moments[0], first, second}, "/"); !seen[k] {
					t.Errorf("%s is missing", k)
				}
			}
		}
	}
}
