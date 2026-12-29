package nethelper

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// changing are the steps that alter the machine.
var changing = []string{"base", "rules", "gate", "paths", "resolvers", "exceptions", "tidy", "sync", "put", "drop", "flows", "filter"}

func (m *machine) changed() (out []string) {
	for _, s := range m.seen() {
		if slices.Contains(changing, s) {
			out = append(out, s)
		}
	}
	return out
}

func within(t *testing.T, c <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(30 * time.Second):
		t.Fatal(what)
	}
}

// A look at the machine is in progress when the helper has to end, and a part
// is gone, because somebody takes the machine apart. The look must not put it
// back, neither before the helper has ended nor after.
func TestNothingIsPutBackOnceTheHelperEnds(t *testing.T) {
	r := fresh(t)
	looking, answer := make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.m.mu.Lock()
	r.m.gone = "cavevpn0"
	r.m.health = func(netstate.Profile) Health {
		once.Do(func() { close(looking) })
		<-answer
		return Health{} // nothing works on a machine without its tunnel
	}
	r.m.mu.Unlock()
	r.poke()
	within(t, looking, "nobody looks")
	r.m.forget()
	ended := make(chan struct{})
	go func() { r.Stop(); close(ended) }()
	within(t, r.life.Done(), "the helper does not begin to end")
	close(answer)
	within(t, ended, "the helper does not end")
	if did := r.m.changed(); len(did) != 0 {
		t.Fatalf("put back after the end had begun: %v", did)
	}
}

// What has begun may finish, and the helper has not ended before that.
func TestTheHelperEndsAfterItsLastStep(t *testing.T) {
	r := fresh(t)
	begun, finish := make(chan struct{}), make(chan struct{})
	r.m.mu.Lock()
	r.m.onStep = func(name string) {
		if name == "rules" {
			close(begun)
			<-finish
		}
	}
	r.m.mu.Unlock()
	go r.expireRules() // as its timer does it
	within(t, begun, "no step")
	ended := make(chan struct{})
	go func() { r.Stop(); close(ended) }()
	within(t, r.life.Done(), "the helper does not begin to end")
	select {
	case <-ended:
		t.Fatal("ended in the middle of a step")
	case <-time.After(100 * time.Millisecond):
	}
	close(finish)
	within(t, ended, "the helper does not end")
}

// Timers that were set before, and requests that come late.
func TestNobodyChangesTheMachineAfterTheEnd(t *testing.T) {
	r := fresh(t)
	ends := r.c.Now().Add(time.Minute)
	late := device(1, "home")
	late.State, late.ExpiresAt = netstate.PeerPending, &ends
	r.must(r.PutPeer(bg, PeerArgs{Peer: late}))
	next := r.awayPolicy()
	r.apply("waiting", next)
	r.Stop()
	r.m.forget()
	r.expire("waiting")
	r.expireRules()
	r.dropExpired(bg)
	r.keepSettings(bg)
	r.networkChanged(bg)
	r.m.mu.Lock()
	r.m.broken, r.m.reset = true, true
	r.m.mu.Unlock()
	r.rulesTouched(bg)
	r.keepSettings(bg)
	r.checkAll(bg)
	r.c.advance(time.Hour)
	_, applied := r.Apply(bg, ApplyArgs{ChangeID: "late", Policy: next, ConfirmWithin: time.Minute})
	_, confirmed := r.Confirm(bg, "waiting")
	_, undone := r.Rollback(bg, "waiting")
	_, filter := r.PutFilter(bg, FilterArgs{Category: "ads", Domains: []string{"late.example.com"}})
	_, saved := r.SaveExit(ExitSaveArgs{Exit: exit(), PrivateKey: make([]byte, 32)})
	_, prepared := r.PrepareExit("late")
	for name, err := range map[string]error{
		"apply": applied, "confirm": confirmed, "rollback": undone, "filter": filter, "save exit": saved, "prepare exit": prepared,
		"put": r.PutPeer(bg, PeerArgs{Peer: device(2, "home")}), "revoke": r.RevokePeer(bg, "d1"), "remove": r.RemovePeer(bg, late.ID),
		"sync": r.SyncPeers(bg, nil), "repair": r.Repair(bg), "reopen": r.Reopen(bg, "home"), "remove exit": r.RemoveExit("ex-1"),
	} {
		if Code(err) != "AGENT_UNREACHABLE" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if did := r.m.changed(); len(did) != 0 {
		t.Errorf("done after the end: %v", did)
	}
}

// A change takes longer than one round of the watch. The round begins while the
// new path is being built, so nothing works in it, and ends when the change is
// done. What it saw is over.
func TestALookDuringAChangeSaysNothingAboutTheResult(t *testing.T) {
	f := rightFirst(t)
	looking, answer, looked := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	first := true
	f.m.mu.Lock()
	f.m.onStep = func(name string) {
		if name != "paths" {
			return
		}
		once.Do(func() {
			go func() { f.checkAll(bg); close(looked) }()
			within(t, looking, "nobody looks")
		})
	}
	f.m.health = func(netstate.Profile) Health {
		f.m.mu.Lock()
		mine := first
		first = false
		f.m.mu.Unlock()
		if !mine {
			return good()
		}
		close(looking)
		<-answer
		return Health{Tunnel: Finding{Status: "fail", Code: "NO_SAFE_EXIT"}, Route: Finding{Status: "fail", Code: "INTERNAL"}}
	}
	f.m.mu.Unlock()
	f.use("ex-2")
	f.m.forget()
	close(answer)
	within(t, looked, "the look does not end")
	if f.m.path("d1") != open || f.said() != "open" {
		t.Errorf("path %s, people hear %q", f.m.path("d1"), f.said())
	}
	if h := f.health["away"]; h.Tunnel.Status != "pass" {
		t.Errorf("tunnel %+v", h.Tunnel)
	}
	if did := f.m.changed(); len(did) != 0 {
		t.Errorf("a machine that is complete was mended: %v", did)
	}
}

// A start builds everything, also after an update. Nobody may be told that the
// paths are closed, because that ends every open connection.
func TestAStartOnlyPausesThePaths(t *testing.T) {
	f := rightFirst(t)
	seen := false
	m := newMachine()
	m.exits, m.outside = f.m.exits, f.m.outside
	m.onStep = func(name string) {
		if name != "paths" {
			return
		}
		seen = true
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.rules.Closed) != 0 || len(m.rules.Paused) != 1 {
			t.Errorf("closed %v, paused %v", m.rules.Closed, m.rules.Paused)
		}
	}
	r := boot(t, f.dir, m, f.c)
	if !seen || m.path("d1") != open || slices.Contains(m.seen()[:slices.Index(m.seen(), "paths")], "gate") {
		t.Errorf("seen %v, path %s, steps %v", seen, m.path("d1"), m.seen())
	}
	// One that fails is no moment any more. Programs hear it.
	r.quiet()
	m.mu.Lock()
	m.onStep, m.failAt["paths"] = nil, errBoom
	m.mu.Unlock()
	m.forget()
	if r.Repair(bg) == nil {
		t.Fatal("it was built")
	}
	if s := m.seen(); s[len(s)-1] != "gate" || m.path("d1") != shut {
		t.Errorf("path %s, steps %v", m.path("d1"), s)
	}
}
