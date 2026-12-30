package nethelper

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

var bg = context.Background()

func TestStartLoadsClosedRulesBeforeAnythingElse(t *testing.T) {
	m := newMachine()
	var atTunnel []int
	m.onStep = func(name string) {
		if name == "base" {
			m.mu.Lock()
			atTunnel = slices.Clone(m.closed)
			m.mu.Unlock()
		}
	}
	r := boot(t, t.TempDir(), m, newClock())
	if s := m.seen(); !order(s, "rules", "base", "sync", "paths", "resolvers", "probe", "gate") {
		t.Fatalf("order: %s", joined(s))
	}
	if !slices.Equal(atTunnel, []int{1}) {
		t.Fatalf("the tunnel came up with profiles open: closed=%v", atTunnel)
	}
	st, err := r.Status(bg)
	r.must(err)
	if st.Health[0].Gate != "open" {
		t.Fatal("still closed after a good start")
	}
}

func TestSampleListIsNotProtection(t *testing.T) {
	r := fresh(t)
	st, err := r.Status(bg)
	r.must(err)
	for _, f := range st.Filters {
		if want := map[string]string{"ads": "ready"}[f.Category]; want == "" && f.State != "needs-download" || want != "" && f.State != want {
			t.Errorf("%s is %s", f.Category, f.State)
		}
	}
	p := r.view().Policy.Clone()
	p.Revision++
	p.Profiles[0].Filters = []string{"ads", "malware"}
	wantCode(t, r.Check(bg, p), "PROFILE_UNSUPPORTED")
}

func TestConfirmedChangeSurvivesRestart(t *testing.T) {
	r := fresh(t)
	res := r.apply("c1", r.awayPolicy())
	if res.Remaining != time.Minute {
		t.Fatalf("remaining %v", res.Remaining)
	}
	if got := r.m.path("d1"); got != "GATEWAY_EXIT" {
		t.Fatalf("path %s", got)
	}
	s, err := r.Confirm(bg, "c1")
	r.must(err)
	if s.Outcome != "confirmed" {
		t.Fatal(s)
	}
	again, err := r.Confirm(bg, "c1")
	r.must(err)
	if !again.At.Equal(s.At) || again.Outcome != s.Outcome {
		t.Fatal("a repeated confirmation changed something")
	}
	r.c.advance(time.Hour)
	if got := r.m.path("d1"); got != "GATEWAY_EXIT" {
		t.Fatalf("the watchdog undid a confirmed change: %s", got)
	}
	r.Stop()
	m := newMachine()
	boot(t, r.dir, m, r.c)
	if got := m.path("d1"); got != "GATEWAY_EXIT" {
		t.Fatalf("after restart: %s", got)
	}
}

func TestAffectedDevicesAreClosedWhileTheirPathMoves(t *testing.T) {
	r := fresh(t)
	during := map[string]string{}
	r.m.onStep = func(name string) { during[name] = r.m.path("d1") }
	r.m.forget()
	r.apply("c1", r.awayPolicy())
	s := r.m.seen()
	if !order(s, "check", "gate", "paths", "resolvers", "rules", "flows", "probe", "gate") {
		t.Fatalf("order: %s", joined(s))
	}
	for _, step := range []string{"paths", "resolvers"} {
		if during[step] != "closed" {
			t.Errorf("%s ran while the device used %s", step, during[step])
		}
	}
	if during["probe"] != "closed" {
		t.Errorf("the test ran after opening: %s", during["probe"])
	}
}

func TestUnconfirmedChangeRollsBackByItself(t *testing.T) {
	r := fresh(t)
	// Both paths go home, so nothing needs a decision afterwards.
	p := r.view().Policy.Clone()
	p.Revision++
	p.Profiles[0].Filters = []string{}
	r.apply("c1", p)
	r.c.advance(59 * time.Second)
	if st, _ := r.Status(bg); st.Pending == nil || st.Pending.Remaining != time.Second {
		t.Fatalf("pending %+v", st.Pending)
	}
	r.c.advance(time.Second)
	st, err := r.Status(bg)
	r.must(err)
	if st.Pending != nil || st.LastSettled.Outcome != "rolled-back" || st.LastSettled.Reason != "timeout" {
		t.Fatalf("%+v", st.LastSettled)
	}
	if len(r.view().Policy.Profiles[0].Filters) != 1 {
		t.Fatal("the old version is not back")
	}
	if st.Revision <= p.Revision {
		t.Fatal("the revision went back, so an old browser tab could overwrite this state")
	}
	_, err = r.Confirm(bg, "c1")
	wantCode(t, err, "CONFLICT")
}

func TestTimeoutNeverMovesADeviceBackHomeSilently(t *testing.T) {
	r := fresh(t)
	r.apply("c1", r.awayPolicy())
	r.c.advance(time.Minute)
	if got := r.m.path("d1"); got != "none" {
		t.Fatalf("the device continues on %s without a decision", got)
	}
	st, _ := r.Status(bg)
	if !slices.Equal(st.Held, []string{"home"}) || !slices.Equal(st.LastSettled.Held, []string{"home"}) {
		t.Fatalf("held %v", st.Held)
	}
	r.Stop()
	m := newMachine()
	r2 := boot(t, r.dir, m, r.c)
	if got := m.path("d1"); got != "none" {
		t.Fatalf("a restart released the hold: %s", got)
	}
	r2.must(r2.Reopen(bg, "home"))
	if got := m.path("d1"); got != "HOME_GATEWAY" {
		t.Fatalf("after the decision: %s", got)
	}
	wantCode(t, r2.Reopen(bg, "home"), "NOT_FOUND")
}

func TestOwnerMayGoBackWithoutHold(t *testing.T) {
	r := fresh(t)
	r.apply("c1", r.awayPolicy())
	_, err := r.Rollback(bg, "c1")
	r.must(err)
	if got := r.m.path("d1"); got != "HOME_GATEWAY" {
		t.Fatalf("path %s", got)
	}
}

// The machine may stop after any step. Whatever is on disk at that moment has
// to lead to the old version, never to one nobody confirmed.
func TestPowerCutAtEveryStep(t *testing.T) {
	names := []string{"gate", "paths", "resolvers", "rules", "flows", "probe"}
	for _, cut := range append(names, "waiting") {
		t.Run(cut, func(t *testing.T) {
			r := fresh(t)
			frozen := filepath.Join(t.TempDir(), "disk")
			copied := false
			snapshot := func() {
				if err := os.CopyFS(frozen, os.DirFS(r.dir)); err != nil {
					t.Error(err)
				}
				copied = true
			}
			r.m.onStep = func(name string) {
				if name == cut && !copied {
					snapshot()
				}
			}
			r.apply("c1", r.awayPolicy())
			if cut == "waiting" {
				snapshot()
			}
			if !copied {
				t.Fatal("the step never ran")
			}
			half := filepath.Join(frozen, ".new-123")
			if err := os.WriteFile(half, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			m := newMachine()
			after := boot(t, frozen, m, r.c)
			if _, err := os.Stat(half); !os.IsNotExist(err) {
				t.Fatal("a half written file stays forever")
			}
			st, err := after.Status(bg)
			after.must(err)
			if st.Pending != nil || st.LastSettled == nil || st.LastSettled.Outcome != "rolled-back" || st.LastSettled.Reason != "restart" {
				t.Fatalf("%+v %+v", st.Pending, st.LastSettled)
			}
			want := "HOME_GATEWAY"
			if cut == "waiting" {
				want = "none" // it had been open through the exit
			}
			if got := m.path("d1"); got != want {
				t.Fatalf("path %s, want %s", got, want)
			}
		})
	}
}

func TestFailedStepReturnsToTheOldVersion(t *testing.T) {
	for _, step := range []string{"paths", "resolvers"} {
		t.Run(step, func(t *testing.T) {
			r := fresh(t)
			first := true
			r.m.onStep = func(name string) {
				r.m.mu.Lock()
				defer r.m.mu.Unlock()
				if name == step && first {
					first = false
					r.m.failAt[step] = nil // only once
				}
			}
			r.m.failAt[step] = errBoom
			_, err := r.Apply(bg, ApplyArgs{ChangeID: "c1", Policy: r.awayPolicy(), ConfirmWithin: time.Minute})
			if err == nil {
				t.Fatal("a failed step was reported as success")
			}
			if got := r.m.path("d1"); got != "HOME_GATEWAY" {
				t.Fatalf("path %s", got)
			}
			if st, _ := r.Status(bg); st.LastSettled.Reason != "failed" || st.Pending != nil {
				t.Fatalf("%+v", st.LastSettled)
			}
		})
	}
}

func TestExitThatDoesNotAnswerIsNeverOpened(t *testing.T) {
	r := fresh(t)
	r.m.health = func(p netstate.Profile) Health {
		h := good()
		if p.Mode == netstate.ModeExit {
			h.Tunnel = Finding{Status: "fail", Code: "NO_SAFE_EXIT"}
		}
		return h
	}
	opened := false
	r.m.onStep = func(string) { opened = opened || r.m.path("d1") == "GATEWAY_EXIT" }
	_, err := r.Apply(bg, ApplyArgs{ChangeID: "c1", Policy: r.awayPolicy(), ConfirmWithin: time.Minute})
	wantCode(t, err, "NO_SAFE_EXIT")
	if opened {
		t.Fatal("devices were sent into an exit that does not work")
	}
}

func TestRevokedKeyNeverReturns(t *testing.T) {
	r := fresh(t)
	d := device(0, "home")
	r.m.flows[d.Address4] = true
	r.must(r.RevokePeer(bg, "d1"))
	if _, there := r.m.peers["d1"]; there || r.m.flows[d.Address4] {
		t.Fatal("the device or its connection is still there")
	}
	wantCode(t, r.PutPeer(bg, PeerArgs{Peer: d}), "PERMISSION_DENIED")
	d.ID = "other"
	wantCode(t, r.PutPeer(bg, PeerArgs{Peer: d}), "PERMISSION_DENIED")
	// A restored backup of the daemon still lists it.
	r.must(r.SyncPeers(bg, []netstate.Peer{device(0, "home"), device(1, "home")}))
	if _, there := r.m.peers["d1"]; there {
		t.Fatal("a restored list brought it back")
	}
	r.Stop()
	m := newMachine()
	boot(t, r.dir, m, r.c)
	if _, there := m.peers["d1"]; there || len(m.peers) != 1 {
		t.Fatalf("after restart: %v", m.peers)
	}
}

func TestRevocationIsOnDiskBeforeTheKernelChanges(t *testing.T) {
	r := fresh(t)
	r.m.failAt["drop"] = errBoom
	if r.RevokePeer(bg, "d1") == nil {
		t.Fatal("a failed removal was reported as success")
	}
	r.Stop()
	m := newMachine()
	boot(t, r.dir, m, r.c)
	if len(m.peers) != 0 {
		t.Fatal("a device came back after a stop in the middle of its revocation")
	}
}

func TestRollbackDoesNotUndoRevocation(t *testing.T) {
	r := fresh(t)
	r.must(r.PutPeer(bg, PeerArgs{Peer: device(1, "home")}))
	r.apply("c1", r.awayPolicy())
	r.must(r.RevokePeer(bg, "d1"))
	_, err := r.Rollback(bg, "c1")
	r.must(err)
	if _, there := r.m.peers["d1"]; there || r.m.path("d1") != "none" {
		t.Fatal("going back revived a revoked device")
	}
	if r.m.path("d2") != "HOME_GATEWAY" {
		t.Fatal("the other device was lost")
	}
}

func TestKeyRotationBuriesTheOldKey(t *testing.T) {
	r := fresh(t)
	d := device(0, "home")
	old := d.PublicKey
	d.PublicKey = key(77)
	wantCode(t, r.PutPeer(bg, PeerArgs{Peer: d}), "CONFLICT")
	r.must(r.PutPeer(bg, PeerArgs{Peer: d, ReplacesKey: old}))
	if r.m.peers["d1"].PublicKey != d.PublicKey {
		t.Fatal("new key missing")
	}
	d.PublicKey = old
	wantCode(t, r.PutPeer(bg, PeerArgs{Peer: d, ReplacesKey: key(77)}), "PERMISSION_DENIED")
}

func TestWaitingDeviceHasNoPathAndExpires(t *testing.T) {
	r := fresh(t)
	d := device(1, "home")
	d.State = netstate.PeerPending
	end := r.c.Now().Add(5 * time.Minute)
	d.ExpiresAt = &end
	r.must(r.PutPeer(bg, PeerArgs{Peer: d}))
	if got := r.m.path("d2"); got != "none" {
		t.Fatalf("a waiting device uses %s", got)
	}
	r.c.advance(5 * time.Minute)
	if _, there := r.m.peers["d2"]; there {
		t.Fatal("the invitation did not end")
	}
	// It never became a member, so the same key may try again.
	d.ExpiresAt = nil
	d.State = netstate.PeerActive
	r.must(r.PutPeer(bg, PeerArgs{Peer: d}))
}

// The end of a guest does not depend on the program that knows its name.
func TestAGuestLeavesAlsoWhenNobodyAsks(t *testing.T) {
	r := fresh(t)
	d := device(1, "home")
	end := r.c.Now().Add(time.Hour)
	d.ExpiresAt = &end
	r.must(r.PutPeer(bg, PeerArgs{Peer: d}))
	if got := r.m.path("d2"); got != "HOME_GATEWAY" {
		t.Fatalf("a guest uses %s", got)
	}
	r.c.advance(time.Hour)
	if _, there := r.m.peers["d2"]; there {
		t.Fatal("the guest is still there")
	}
	d.ExpiresAt = nil
	if err := r.PutPeer(bg, PeerArgs{Peer: d}); Code(err) != "PERMISSION_DENIED" {
		t.Fatalf("the key of the guest came back: %v", err)
	}
}

func TestSmallChangesDoNotReloadRules(t *testing.T) {
	r := fresh(t)
	r.m.forget()
	r.must(r.PutPeer(bg, PeerArgs{Peer: device(1, "home")}))
	r.must(r.RevokePeer(bg, "d2"))
	if slices.Contains(r.m.seen(), "rules") {
		t.Fatalf("steps: %s", joined(r.m.seen()))
	}
}

// A provider that does not answer takes away new names, and nothing else. A
// connection that is open needs none, and it leaves through the exit as before.
func TestSilentProviderClosesNothing(t *testing.T) {
	r := fresh(t)
	p := r.awayPolicy()
	p.Profiles[1].Combined, p.Profiles[1].Filters = true, netstate.Categories
	for _, c := range netstate.Categories {
		_, err := r.PutFilter(bg, FilterArgs{Category: c, Domains: []string{"one.example.com"}})
		r.must(err)
	}
	r.apply("c1", p)
	_, err := r.Confirm(bg, "c1")
	r.must(err)
	set := func(tunnel Finding) {
		r.m.mu.Lock()
		defer r.m.mu.Unlock()
		r.m.steps = nil
		r.m.health = func(netstate.Profile) Health {
			h := good()
			h.Upstream, h.Tunnel = Finding{Status: "fail", Code: "DNS_UNAVAILABLE"}, tunnel
			return h
		}
	}
	set(Finding{Status: "pass"})
	for range 5 {
		if next := r.checkAll(bg); next != checkBroken {
			t.Fatalf("the next look comes after %s", next)
		}
		if got := r.m.path("d1"); got != "GATEWAY_EXIT" {
			t.Fatalf("a silent provider cut a device off: %s", got)
		}
	}
	if got := joined(r.m.seen()); strings.Contains(got, "gate") {
		t.Fatalf("the gate moved: %s", got)
	}
	// Nothing comes out of the tunnel either, so the exit may be gone.
	set(Finding{Status: "unknown", Code: "TIMEOUT"})
	r.checkAll(bg)
	if got := r.m.path("d1"); got != "closed" {
		t.Fatalf("path %s", got)
	}
}

func TestCombinedProfileClosesWithoutProof(t *testing.T) {
	r := fresh(t)
	p := r.awayPolicy()
	p.Profiles[1].Combined = true
	p.Profiles[1].Filters = netstate.Categories
	for _, c := range netstate.Categories {
		_, err := r.PutFilter(bg, FilterArgs{Category: c, Domains: []string{"one.example.com", "two.example.com"}})
		r.must(err)
	}
	r.apply("c1", p)
	_, err := r.Confirm(bg, "c1")
	r.must(err)
	var mu = &r.m.mu
	set := func(ok bool) {
		mu.Lock()
		defer mu.Unlock()
		r.m.health = func(netstate.Profile) Health {
			h := good()
			if !ok {
				h.Filters = Finding{Status: "fail"}
			}
			return h
		}
	}
	set(false)
	r.checkAll(bg)
	if got := r.m.path("d1"); got != "closed" {
		t.Fatalf("combined protection without filters still passes traffic: %s", got)
	}
	set(true)
	r.checkAll(bg)
	if got := r.m.path("d1"); got != "GATEWAY_EXIT" {
		t.Fatalf("it did not open again: %s", got)
	}
}

func TestExpiredRuleEndsAndStaysEnded(t *testing.T) {
	r := fresh(t)
	p := r.view().Policy.Clone()
	p.Revision++
	end := r.c.Now().Add(10 * time.Minute)
	p.Exceptions = []netstate.Exception{{ID: "e1", Domain: "shop.example.com", Category: "ads", ExpiresAt: end}}
	r.apply("c1", p)
	_, err := r.Confirm(bg, "c1")
	r.must(err)
	r.m.forget()
	r.c.advance(10 * time.Minute)
	if !slices.Contains(r.m.seen(), "exceptions") || len(r.view().Policy.Exceptions) != 0 {
		t.Fatal("the exception is still in force")
	}
	// Somebody turns the clock back and restarts.
	r.Stop()
	r.c.mu.Lock()
	r.c.now = r.c.now.Add(-time.Hour)
	r.c.mu.Unlock()
	r2 := boot(t, r.dir, newMachine(), r.c)
	if len(r2.view().Policy.Exceptions) != 0 {
		t.Fatal("an older clock revived an expired exception")
	}
}

func TestOneChangeAtATime(t *testing.T) {
	r := fresh(t)
	p := r.awayPolicy()
	r.apply("c1", p)
	q := p.Clone()
	q.Revision++
	_, err := r.Apply(bg, ApplyArgs{ChangeID: "c2", Policy: q, ConfirmWithin: time.Minute})
	wantCode(t, err, "BUSY")
	r.m.forget()
	r.apply("c1", p) // the same request again, as after a lost answer
	if len(r.m.seen()) != 0 {
		t.Fatalf("applied twice: %s", joined(r.m.seen()))
	}
	_, err = r.Confirm(bg, "c1")
	r.must(err)
	_, err = r.Apply(bg, ApplyArgs{ChangeID: "c3", Policy: p, ConfirmWithin: time.Minute})
	wantCode(t, err, "STALE_REVISION")
}

func TestForeignEditIsUndoneButNotForever(t *testing.T) {
	r := fresh(t)
	for i := range 8 {
		r.m.mu.Lock()
		r.m.broken = true
		r.m.mu.Unlock()
		r.rulesTouched(bg)
		r.m.mu.Lock()
		still := r.m.broken
		r.m.mu.Unlock()
		if still != (i >= 5) {
			t.Fatalf("round %d: broken=%v", i, still)
		}
	}
}

// Somebody deletes a link by hand. The rest of the machine keeps running.
func TestRemovedPartReturns(t *testing.T) {
	r := fresh(t)
	r.quiet() // only the test looks, not the background as well
	bad := good()
	bad.Tunnel = Finding{Status: "fail", Code: "NO_SAFE_EXIT"}
	set := func(gone string, h Health) {
		r.m.mu.Lock()
		defer r.m.mu.Unlock()
		r.m.steps, r.m.gone, r.m.health = nil, gone, func(netstate.Profile) Health { return h }
	}
	building := func() string {
		var out []string
		for _, s := range r.m.seen() {
			if s != "probe" {
				out = append(out, s)
			}
		}
		return joined(out)
	}
	set("", bad)
	r.checkAll(bg)
	if got := building(); strings.Contains(got, "paths") {
		t.Fatalf("an exit that is only down was rebuilt: %s", got)
	}
	set("cvx1", bad)
	if next := r.checkAll(bg); next != time.Second {
		t.Errorf("the result is looked at after %s", next)
	}
	if got := building(); got != "base sync paths resolvers" {
		t.Fatalf("steps: %s", got)
	}
	set("cvx1", bad)
	r.checkAll(bg)
	if got := building(); strings.Contains(got, "paths") {
		t.Fatalf("it tries again at once: %s", got)
	}
	r.c.advance(checkBroken)
	r.checkAll(bg)
	if got := building(); !strings.Contains(got, "paths") {
		t.Fatalf("it gave up: %s", got)
	}
	// A route somebody flushed counts too.
	bad.Route = Finding{Status: "fail"}
	r.c.advance(time.Minute)
	set("", bad)
	r.checkAll(bg)
	if got := building(); !strings.Contains(got, "paths") {
		t.Fatalf("the missing route stays missing: %s", got)
	}
}

func TestLostSettingsReturnWithoutInterruption(t *testing.T) {
	r := fresh(t)
	r.keepSettings(bg)
	r.m.mu.Lock()
	r.m.steps, r.m.reset = nil, true
	r.m.mu.Unlock()
	r.keepSettings(bg)
	r.keepSettings(bg)
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if !slices.Equal(r.m.steps, []string{"base"}) || r.m.reset {
		t.Errorf("steps %v, still lost: %v", r.m.steps, r.m.reset)
	}
}

func TestBrokenStartStaysClosedAndRecovers(t *testing.T) {
	m := newMachine()
	m.failAt["paths"] = errBoom
	r := boot(t, t.TempDir(), m, newClock())
	r.must(r.PutPeer(bg, PeerArgs{Peer: device(0, "home")}))
	if got := m.path("d1"); got != "closed" && got != "none" {
		t.Fatalf("a half built machine passes traffic: %s", got)
	}
	m.mu.Lock()
	m.failAt["paths"] = nil
	m.mu.Unlock()
	r.must(r.Repair(bg))
	if got := m.path("d1"); got != "HOME_GATEWAY" {
		t.Fatalf("after the retry: %s", got)
	}
}

func TestExitInUseCannotDisappear(t *testing.T) {
	r := fresh(t)
	r.apply("c1", r.awayPolicy())
	wantCode(t, r.RemoveExit("ex-1"), "CONFLICT")
	_, err := r.Rollback(bg, "c1")
	r.must(err)
	r.must(r.RemoveExit("ex-1"))
	if _, there := r.m.exits["ex-1"]; there {
		t.Fatal("the key of a removed exit is still there")
	}
}

func TestShrunkenListIsRefused(t *testing.T) {
	r := fresh(t)
	many := make([]string, 100)
	for i := range many {
		many[i] = "x" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".example.com"
	}
	_, err := r.PutFilter(bg, FilterArgs{Category: "ads", Domains: many})
	r.must(err)
	_, err = r.PutFilter(bg, FilterArgs{Category: "ads", Domains: many[:3]})
	wantCode(t, err, "UPDATE_REJECTED")
}

func TestOnlyAWrongAddressInterruptsAnybody(t *testing.T) {
	r := fresh(t)
	for _, c := range netstate.Categories {
		_, err := r.PutFilter(bg, FilterArgs{Category: c, Domains: []string{"one.example.com"}})
		r.must(err)
	}
	r.mu.Lock()
	x := r.st.Exits["ex-1"]
	x.Expected4 = netip.MustParseAddr("203.0.113.9")
	r.st.Exits["ex-1"] = x
	r.mu.Unlock()
	p := r.awayPolicy()
	p.Profiles[1].Combined, p.Profiles[1].Filters = true, netstate.Categories
	p.Verifier = "https://address.example/ip"
	r.apply("c1", p)
	_, err := r.Confirm(bg, "c1")
	r.must(err)
	answer := func(a string, err error) {
		r.m.mu.Lock()
		defer r.m.mu.Unlock()
		r.m.outside = func() (ExitIP, error) {
			if err != nil {
				return ExitIP{}, err
			}
			return ExitIP{V4: netip.MustParseAddr(a), ObservedAt: r.c.Now()}, nil
		}
	}
	check := func(code, path string) {
		t.Helper()
		h, err := r.CheckAddress(bg, "away")
		r.must(err)
		if h.Address.Code != code || r.m.path("d1") != path {
			t.Fatalf("%+v, path %s", h.Address, r.m.path("d1"))
		}
	}
	answer("", errBoom)
	check("VERIFIER_UNREACHABLE", "GATEWAY_EXIT")
	answer("203.0.113.9", nil)
	check("", "GATEWAY_EXIT")
	answer("198.51.100.77", nil)
	check("EXIT_MISMATCH", "closed")
	answer("", errBoom) // silence is no proof that it is right again
	check("EXIT_MISMATCH", "closed")
	answer("203.0.113.9", nil)
	check("", "GATEWAY_EXIT")
}

func TestOnlyHarmlessChangesSkipTheConfirmation(t *testing.T) {
	r := fresh(t)
	p := r.awayPolicy()
	_, err := r.Apply(bg, ApplyArgs{ChangeID: "c1", Policy: p})
	wantCode(t, err, "INVALID_REQUEST")
	if r.m.path("d1") != "HOME_GATEWAY" {
		t.Fatal("a refused change was applied")
	}
	q := r.view().Policy.Clone()
	q.Revision++
	q.Exceptions = append(q.Exceptions, netstate.Exception{ID: "e1", Domain: "a.example.com", Category: "ads", ExpiresAt: r.c.Now().Add(time.Hour)})
	res, err := r.Apply(bg, ApplyArgs{ChangeID: "c2", Policy: q})
	r.must(err)
	st, _ := r.Status(bg)
	if res.Remaining != 0 || st.Pending != nil || st.LastSettled.Outcome != "confirmed" || len(r.view().Policy.Exceptions) != 1 {
		t.Fatalf("%+v %+v", res, st.LastSettled)
	}
	r.c.advance(30 * time.Minute)
	if len(r.view().Policy.Exceptions) != 1 {
		t.Fatal("it was undone")
	}
	// Moving one device is a new path for that device.
	m := r.view().Policy.Clone()
	m.Revision++
	m.Profiles = append(m.Profiles, netstate.Profile{ID: "names", Slot: 3, Mode: netstate.ModeDNSOnly, Filters: []string{"ads"}})
	m.Groups = append(m.Groups, netstate.Group{ID: "tv", ProfileID: "names"})
	m.Members = map[string]string{"d1": "tv"}
	_, err = r.Apply(bg, ApplyArgs{ChangeID: "c3", Policy: m})
	wantCode(t, err, "INVALID_REQUEST")
}
