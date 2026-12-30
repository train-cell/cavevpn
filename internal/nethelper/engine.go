package nethelper

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Options configure an Engine.
type Options struct {
	Host                   netstate.Host
	Dir                    string
	System                 System
	Clock                  Clock
	Log                    *slog.Logger
	DaemonUID, ResolverUID int
	// Seed provides the filter lists of the package on the first start.
	Seed func() ([]FilterArgs, error)
}

// Engine keeps the machine in the state somebody confirmed.
type Engine struct {
	o     Options
	sys   System
	clock Clock
	log   *slog.Logger
	files store
	runID string

	// change serializes everything that alters the machine.
	change sync.Mutex

	// wrongs serializes writing the file about wrong addresses. unsaved means
	// that it does not say yet what is known here.
	wrongs  sync.Mutex
	unsaved atomic.Bool
	full    bool // the last writing failed, guarded by wrongs

	// mu guards the fields below. It is never held during slow work.
	mu       sync.RWMutex
	st       savedState
	running  netstate.Policy // confirmed or waiting for confirmation
	peers    []netstate.Peer
	revoked  map[string]time.Time
	pending  *pendingChange
	closed   map[int]bool // slots shut by a running change or missing proof, never edited in place
	gated    bool         // the kernel has accepted closed, so it can be told to people
	health   map[string]Health
	seen     map[string]ExitIP  // by exit
	verdicts map[string]verdict // by exit, what the seen address means
	machine  Machine
	gen      uint64 // grows with every change, so late probes are ignored
	healthy  bool   // the last full build succeeded
	watchers map[chan Event]struct{}
	foreign  bool            // another program keeps changing the rules
	restored []time.Duration // when foreign edits were undone, guarded by change

	mendWait, nextMend time.Duration // only the watching goroutine uses them

	timers map[string]func() bool
	wake   chan struct{}
	stop   context.CancelFunc
	life   context.Context // ends when the helper has to end
	done   sync.WaitGroup
}

type pendingChange struct {
	savedPending
	deadline time.Duration // monotonic
	health   []Health
}

// New reads the saved state. It does not touch the machine yet.
func New(o Options) (*Engine, error) {
	if o.Clock == nil {
		o.Clock = realClock{}
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if err := o.Host.Validate(); err != nil {
		return nil, err
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	e := &Engine{
		o: o, sys: o.System, clock: o.Clock, log: o.Log, files: store{o.Dir}, runID: hex.EncodeToString(id),
		life: context.Background(), revoked: map[string]time.Time{}, closed: map[int]bool{}, health: map[string]Health{}, seen: map[string]ExitIP{}, verdicts: map[string]verdict{},
		watchers: map[chan Event]struct{}{}, timers: map[string]func() bool{}, wake: make(chan struct{}, 1),
	}
	e.files.sweep()
	switch err := e.files.read(fileState, &e.st); {
	case errors.Is(err, errNoFile):
		e.st = savedState{SchemaVersion: netstate.SchemaVersion}
	case err != nil:
		return nil, fmt.Errorf("saved state cannot be read: %w", err)
	case e.st.SchemaVersion != netstate.SchemaVersion:
		return nil, errors.New("saved state belongs to another version")
	}
	if e.st.Exits == nil {
		e.st.Exits = map[string]netstate.Exit{}
	}
	if e.st.Filters == nil {
		e.st.Filters = map[string]Filter{}
	}
	if err := e.files.read(filePeers, &e.peers); err != nil && !errors.Is(err, errNoFile) {
		return nil, fmt.Errorf("saved devices cannot be read: %w", err)
	}
	var gone []revokedKey
	if err := e.files.read(fileRevoked, &gone); err != nil && !errors.Is(err, errNoFile) {
		return nil, fmt.Errorf("saved revocations cannot be read: %w", err)
	}
	for _, r := range gone {
		e.revoked[r.PublicKey] = r.At
	}
	e.loadWrong()
	// Revocation wins over everything else that was saved.
	e.peers = slices.DeleteFunc(e.peers, func(p netstate.Peer) bool { _, no := e.revoked[p.PublicKey]; return no })
	return e, nil
}

// Start builds the machine from the saved state and keeps watching it. It
// returns once devices are either connected or safely closed.
func (e *Engine) Start(ctx context.Context) error {
	ctx, e.stop = context.WithCancel(ctx)
	e.life = ctx
	e.change.Lock()
	err := e.recover(ctx)
	if err == nil {
		err = e.build(ctx)
	}
	e.change.Unlock()
	if err != nil {
		e.log.Error("the machine is closed for devices until a retry succeeds", "code", Code(err), "detail", Detail(err), "cause", cause(err))
	}
	changes, werr := e.sys.Changes(ctx)
	if werr != nil {
		e.log.Error("changes made by other programs will not be noticed", "cause", cause(werr))
	}
	e.done.Add(1)
	go func() {
		defer e.done.Done()
		defer crash.Report()
		e.watchMachine(ctx, changes)
	}()
	return nil
}

// Stop ends the background work. The machine keeps its rules and tunnels.
// After it nothing changes the machine any more, so somebody else may.
func (e *Engine) Stop() {
	if e.stop != nil {
		e.stop()
	}
	e.done.Wait()
	e.change.Lock()   // a timer or a request may be in the middle of something
	e.change.Unlock() //nolint:staticcheck // the wait was all
	e.mu.Lock()
	for _, stop := range e.timers {
		stop()
	}
	e.mu.Unlock()
	e.saveWrong() // the last chance, when the disk was full before
}

// take keeps the machine for one change. From the moment on in which the
// helper has to end it is refused, because whoever ends it may be about to take
// the machine apart, and nothing may be put back then.
func (e *Engine) take() error {
	e.change.Lock()
	return e.takenLocked()
}

// tryTake is take for work that can wait for the next look.
func (e *Engine) tryTake() bool { return e.change.TryLock() && e.takenLocked() == nil }

func (e *Engine) takenLocked() error {
	if e.life.Err() != nil {
		e.change.Unlock()
		return fail("AGENT_UNREACHABLE", "stopping")
	}
	return nil
}

// outdate drops what a look at the machine finds that began before now. It saw
// a machine in the middle of a change, or the one before.
func (e *Engine) outdate() {
	e.mu.Lock()
	e.gen++
	e.mu.Unlock()
}

// recover settles what an interruption left behind and prepares first use.
func (e *Engine) recover(ctx context.Context) error {
	now := e.now()
	if len(e.st.Filters) == 0 && e.o.Seed != nil {
		lists, err := e.o.Seed()
		if err != nil {
			e.log.Error("the filter lists of the package cannot be read", "cause", cause(err))
		}
		for _, f := range lists {
			if err := e.storeFilter(ctx, f, now); err != nil {
				return err
			}
		}
	}
	if len(e.st.Policy.Profiles) == 0 {
		var ready []string
		for c, f := range e.st.Filters {
			if f.State == "ready" {
				ready = append(ready, c)
			}
		}
		e.st.Policy = netstate.DefaultPolicy(e.o.Host.Role, ready)
	}
	var p savedPending
	err := e.files.read(filePending, &p)
	if err != nil && !errors.Is(err, errNoFile) {
		// Unreadable intent: the confirmed version is the only one to trust.
		e.log.Error("an unfinished change cannot be read and is dropped", "cause", cause(err))
	}
	if err == nil && p.Next.Revision > e.st.Policy.Revision {
		// Nobody confirmed it, so it never happened.
		s := Settled{ChangeID: p.ChangeID, Outcome: "rolled-back", Reason: "restart", At: now, Revision: p.Next.Revision + 1}
		if p.Stage == stageOpen {
			s.Held = lessProtected(p.Next, e.st.Policy)
			e.st.Held = union(e.st.Held, s.Held)
		}
		e.st.Policy.Revision = s.Revision
		e.st.LastSettled = &s
	}
	e.st.Latest = now
	if err := e.files.write(fileState, e.st); err != nil {
		return storage(err)
	}
	if err := e.files.remove(filePending); err != nil {
		return storage(err)
	}
	e.running = e.st.Policy
	return nil
}

// build makes the whole machine match the running policy, starting from
// nothing or from any half finished state. Devices pass nothing until the end.
// Their open connections survive that, because it is over in a moment. When it
// fails, the paths are closed like any other.
func (e *Engine) build(ctx context.Context) error {
	err := e.buildAll(ctx)
	if err != nil && ctx.Err() == nil { // one that ends early goes on with the next start
		e.shutAll(ctx)
	}
	return err
}

func (e *Engine) buildAll(ctx context.Context) error {
	defer e.outdate()
	e.setHealthy(false)
	m, err := e.sys.Machine()
	if err != nil {
		return wrap("INTERNAL", "interfaces", err)
	}
	e.mu.Lock()
	e.machine = m
	e.closed, e.gated = map[int]bool{}, false
	for _, p := range e.running.InUse() {
		e.closed[p.Slot] = true
	}
	e.mu.Unlock()

	v := e.view().Pause()
	for _, step := range []struct {
		name string
		run  func(context.Context, netstate.View) error
	}{
		{"rules", e.sys.Rules}, {"tunnel", e.sys.Base}, {"devices", e.sys.SyncPeers},
		{"paths", e.sys.Paths}, {"resolvers", e.sys.Resolvers}, {"tidy", e.sys.Tidy},
	} {
		if err := step.run(ctx, v); err != nil {
			return wrap("INTERNAL", step.name, err)
		}
		if step.name == "rules" { // they carry the gate
			e.mu.Lock()
			e.gated = true
			e.mu.Unlock()
		}
	}
	for _, h := range e.probeAll(ctx, v) {
		e.keepHealth(h)
	}
	e.setHealthy(true)
	e.schedule()
	return e.openProven(ctx)
}

// unprovenLocked lists the slots of profiles that promise full protection and
// cannot prove it right now. It also puts the address result of the exit in use
// into their health, so a result from before a change can never decide.
func (e *Engine) unprovenLocked() map[int]bool {
	out := map[int]bool{}
	for _, p := range e.running.InUse() {
		h := e.health[p.ID]
		h.Address = e.addressLocked(p)
		if h.ProfileID != "" {
			e.health[p.ID] = h
		}
		if p.Combined && (!h.Local() || h.Address.Code == "EXIT_MISMATCH") {
			out[p.Slot] = true
		}
	}
	return out
}

// gateWaits tells whether the gate still has to follow the proofs.
func (e *Engine) gateWaits() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.healthy && (!e.gated || !maps.Equal(e.unprovenLocked(), e.closed))
}

// openProven opens every slot except profiles that promise full protection
// and cannot prove it right now.
func (e *Engine) openProven(ctx context.Context) error {
	e.mu.Lock()
	before, closed := e.closed, e.unprovenLocked()
	same := e.gated && maps.Equal(closed, before)
	if same {
		e.tellGatesLocked()
	}
	e.mu.Unlock()
	if same {
		return nil
	}
	if err := e.setGate(ctx, closed); err != nil {
		return wrap("INTERNAL", "gate", err)
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, p := range e.running.InUse() {
		if closed[p.Slot] && !before[p.Slot] {
			e.log.Warn("combined protection is not proven, so its path is closed", "profile", p.ID, "missing", strings.Join(e.health[p.ID].missing(), " "))
		} else if before[p.Slot] && !closed[p.Slot] {
			e.log.Info("the path is open again", "profile", p.ID)
		}
	}
	return nil
}

// setGate tells the kernel which slots pass nothing. It is the only place that
// moves the gate of a machine that runs. What people hear about a path follows
// the kernel: when it refuses, the old value stays and counts as unknown until
// another try works.
func (e *Engine) setGate(ctx context.Context, closed map[int]bool) error {
	err := e.sys.SetClosed(ctx, slots(closed))
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gated = err == nil; e.gated {
		e.closed = closed
	}
	e.tellGatesLocked()
	return err
}

func (e *Engine) tellGatesLocked() {
	for id, h := range e.health {
		if p := e.running.ProfileByID(id); p != nil {
			h.Gate = e.gateLocked(p.Slot)
			e.health[id] = h
		}
	}
}

func (e *Engine) gateLocked(slot int) string {
	if !e.gated {
		return "unknown"
	}
	return gate(e.closed[slot])
}

func gate(closed bool) string {
	if closed {
		return "closed"
	}
	return "open"
}

// Check validates and tests a policy without applying it.
func (e *Engine) Check(ctx context.Context, next netstate.Policy) error {
	e.mu.RLock()
	exits := e.st.Exits
	e.mu.RUnlock()
	if err := next.Validate(e.o.Host, exits); err != nil {
		return err
	}
	if err := e.listsReady(next); err != nil {
		return err
	}
	v := e.viewOf(next)
	if err := e.sys.Check(ctx, v); err != nil {
		return wrap("INVALID_REQUEST", "rejected-by-system", err)
	}
	return nil
}

// listsReady refuses a filter that has no real list. A switch that protects
// from nothing must not look like protection.
func (e *Engine) listsReady(p netstate.Policy) error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, pr := range p.InUse() {
		for _, c := range pr.Filters {
			if e.st.Filters[c].State != "ready" {
				return fail("PROFILE_UNSUPPORTED", "filter-needs-list")
			}
		}
	}
	return nil
}

// NeedsConfirmation tells whether going from one policy to another can take
// the connection away from somebody, for example a new path, another resolver
// or a device in another profile. The rest, like one more exception, cannot.
func NeedsConfirmation(from, to netstate.Policy, peers []netstate.Peer) bool {
	d := compare(from, to, peers)
	return len(d.path) > 0 || len(d.names) > 0 || d.moved
}

// Apply moves the machine to a new policy and starts the watchdog. The old
// version stays ready next to it until somebody confirms. Without a time to
// confirm, only a change that nobody can be cut off by is accepted.
func (e *Engine) Apply(ctx context.Context, a ApplyArgs) (ApplyResult, error) {
	if !netstate.ValidID(a.ChangeID) || a.ConfirmWithin != 0 && (a.ConfirmWithin < 5*time.Second || a.ConfirmWithin > 10*time.Minute) {
		return ApplyResult{}, fail("INVALID_REQUEST", "change")
	}
	if err := e.take(); err != nil {
		return ApplyResult{}, err
	}
	defer e.change.Unlock()
	e.mu.RLock()
	pending, settled, cur, healthy := e.pending, e.st.LastSettled, e.running, e.healthy
	e.mu.RUnlock()
	switch {
	case pending != nil && pending.ChangeID == a.ChangeID:
		return e.result(pending), nil
	case pending != nil:
		return ApplyResult{}, fail("BUSY", "change-waiting")
	case settled != nil && settled.ChangeID == a.ChangeID:
		return ApplyResult{}, fail("CONFLICT", "change-settled")
	case !healthy:
		return ApplyResult{}, fail("RESTORE_CONFLICT", "machine-not-ready")
	case a.Policy.Revision <= cur.Revision:
		return ApplyResult{}, fail("STALE_REVISION", "")
	}
	next := a.Policy.Clone()
	if a.ConfirmWithin == 0 && NeedsConfirmation(cur, next, e.Peers()) {
		return ApplyResult{}, fail("INVALID_REQUEST", "needs-confirmation")
	}
	if err := e.Check(ctx, next); err != nil {
		return ApplyResult{}, err
	}

	p := &pendingChange{savedPending: savedPending{SchemaVersion: netstate.SchemaVersion, ChangeID: a.ChangeID, Stage: stagePrepare, Next: next}}
	if err := e.files.write(filePending, p.savedPending); err != nil {
		return ApplyResult{}, storage(err)
	}
	e.mu.Lock()
	e.pending = p
	e.mu.Unlock()

	// From here on the caller may vanish. The change finishes or is undone.
	ctx = context.WithoutCancel(ctx)
	if err := e.move(ctx, cur, next, true); err != nil {
		if back := e.goBack(ctx, "failed"); back != nil {
			e.log.Error("the previous version is not complete, devices stay closed", "cause", cause(back))
		}
		return ApplyResult{}, err
	}
	now := e.now()
	e.mu.Lock()
	p.AppliedAt = now
	p.deadline = e.clock.Mono() + a.ConfirmWithin
	for _, pr := range next.InUse() {
		p.health = append(p.health, e.health[pr.ID])
	}
	e.mu.Unlock()
	if err := e.files.write(filePending, p.savedPending); err != nil {
		_ = e.goBack(ctx, "failed")
		return ApplyResult{}, storage(err)
	}
	id := a.ChangeID
	if a.ConfirmWithin == 0 {
		if _, err := e.confirm(ctx, id); err != nil {
			_ = e.goBack(ctx, "failed")
			return ApplyResult{}, err
		}
		return e.result(p), nil
	}
	e.after("watchdog", a.ConfirmWithin, func() { e.expire(id) })
	e.publish(Event{Kind: "policy"})
	return e.result(p), nil
}

func (e *Engine) result(p *pendingChange) ApplyResult {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return ApplyResult{ChangeID: p.ChangeID, AppliedAt: p.AppliedAt, Remaining: max(0, p.deadline-e.clock.Mono()), Health: p.health}
}

// move carries devices from one policy to another. Order matters: affected
// profiles close first, then paths and names change, then the result is
// tested, and only then anything opens.
func (e *Engine) move(ctx context.Context, from, to netstate.Policy, prove bool) error {
	defer e.outdate()
	d := compare(from, to, e.Peers())

	e.mu.RLock()
	shut := maps.Clone(e.closed)
	e.mu.RUnlock()
	for s := range d.path {
		shut[s] = true
	}
	if len(d.path) > 0 {
		if err := e.stage(stageClosed); err != nil {
			return err
		}
		if err := e.setGate(ctx, shut); err != nil {
			return wrap("INTERNAL", "gate", err)
		}
	}

	e.mu.Lock()
	e.running = to
	e.gen++
	ask := to.Verifier != "" && to.Verifier != from.Verifier
	for _, p := range to.InUse() {
		if d.path[p.Slot] && p.Mode == netstate.ModeExit && to.Verifier != "" {
			e.askAgainLocked(p.ExitID)
			ask = true
		}
	}
	e.mu.Unlock()
	if ask {
		defer e.poke() // a new exit is asked about at once, and so is a new service
	}
	v := e.view()
	if err := e.sys.Paths(ctx, v); err != nil {
		return wrap("INTERNAL", "paths", err)
	}
	if err := e.sys.Resolvers(ctx, v); err != nil {
		return wrap("DNS_UNAVAILABLE", "resolver-start", err)
	}
	if err := e.sys.Rules(ctx, v); err != nil {
		return wrap("INTERNAL", "rules", err)
	}
	if err := e.sys.ForgetFlows(ctx, d.devices); err != nil {
		return wrap("INTERNAL", "flows", err)
	}

	if prove {
		if err := e.proveAll(ctx, v, d.names); err != nil {
			return err
		}
		if err := e.stage(stageOpen); err != nil {
			return err
		}
	}
	return e.openProven(ctx)
}

// proveAll tests every changed profile and gives a new tunnel or resolver a
// few seconds to come up.
func (e *Engine) proveAll(ctx context.Context, v netstate.View, names map[string]bool) error {
	const patience = 12 * time.Second
	begin := e.clock.Mono()
	for _, p := range v.Policy.InUse() {
		if !names[p.ID] {
			continue
		}
		for {
			h := e.probe(ctx, v, p)
			e.keepHealth(h)
			if h.Local() {
				break
			}
			if e.clock.Mono()-begin > patience {
				if h.Tunnel.Status == "fail" || h.Tunnel.Status == "unknown" {
					return fail("NO_SAFE_EXIT", "exit-not-reached")
				}
				if h.Route.Status == "fail" {
					return fail("INTERNAL", "route")
				}
				return fail("DNS_UNAVAILABLE", "resolver-not-proven")
			}
			if err := e.pause(ctx, 200*time.Millisecond); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) pause(ctx context.Context, d time.Duration) error {
	ready := make(chan struct{})
	stop := e.clock.AfterFunc(d, func() { close(ready) })
	defer stop()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return fail("TIMEOUT", "")
	}
}

// difference between two policies, as far as devices can notice it.
type difference struct {
	path    map[int]bool    // slots whose way out changes
	names   map[string]bool // profiles to test again
	devices []netip.Addr    // devices whose open connections must end
	moved   bool            // a device leaves another way than before
}

func compare(from, to netstate.Policy, peers []netstate.Peer) difference {
	d := difference{path: map[int]bool{}, names: map[string]bool{}}
	old, now := map[int]netstate.Profile{}, map[int]netstate.Profile{}
	for _, p := range from.InUse() {
		old[p.Slot] = p
	}
	for _, p := range to.InUse() {
		now[p.Slot] = p
	}
	upstream := !reflect.DeepEqual(from.Upstream, to.Upstream)
	for s, p := range now {
		o, had := old[s]
		if !had || !p.SamePath(o) {
			d.path[s] = true
		}
		if d.path[s] || upstream || !slices.Equal(p.Filters, o.Filters) {
			d.names[p.ID] = true
		}
	}
	for s := range old {
		if _, still := now[s]; !still {
			d.path[s] = true
		}
	}
	for _, p := range peers {
		a, b := from.ProfileOf(p), to.ProfileOf(p)
		moved := a == nil || b == nil || !a.SamePath(*b)
		d.moved = d.moved || moved
		if moved || rulesDiffer(from, to, p) {
			d.devices = append(d.devices, p.Address4, p.Address6)
		}
	}
	return d
}

// rulesDiffer reports whether a device lost a way to the local network, so an
// open connection does not outlive the rule that allowed it.
func rulesDiffer(from, to netstate.Policy, p netstate.Peer) bool {
	for _, r := range from.Rules {
		if r.GroupID == from.GroupOf(p) && !slices.ContainsFunc(to.Rules, func(x netstate.Rule) bool {
			return x.ID == r.ID && x.Destination == r.Destination && x.Service == r.Service && x.GroupID == to.GroupOf(p)
		}) {
			return true
		}
	}
	return false
}

// lessProtected lists groups whose devices would lose protection by going
// from one policy to another.
func lessProtected(from, to netstate.Policy) []string {
	var out []string
	for _, g := range to.Groups {
		a, b := from.GroupByID(g.ID), to.ProfileByID(g.ProfileID)
		if a == nil || b == nil {
			continue
		}
		if was := from.ProfileByID(a.ProfileID); was != nil && was.Mode.Protection() > b.Mode.Protection() {
			out = append(out, g.ID)
		}
	}
	return out
}

func (e *Engine) stage(s string) error {
	e.mu.Lock()
	p := e.pending
	if p == nil {
		e.mu.Unlock()
		return nil // going back has no journal of its own: a restart ends there too
	}
	p.Stage = s
	saved := p.savedPending
	e.mu.Unlock()
	if err := e.files.write(filePending, saved); err != nil {
		return storage(err)
	}
	return nil
}

// Confirm keeps the waiting policy.
func (e *Engine) Confirm(ctx context.Context, id string) (Settled, error) {
	if err := e.take(); err != nil {
		return Settled{}, err
	}
	defer e.change.Unlock()
	return e.confirm(ctx, id)
}

func (e *Engine) confirm(ctx context.Context, id string) (Settled, error) {
	e.mu.RLock()
	p, last := e.pending, e.st.LastSettled
	e.mu.RUnlock()
	if p == nil || p.ChangeID != id {
		if last != nil && last.ChangeID == id {
			if last.Outcome == "confirmed" {
				return *last, nil
			}
			return *last, fail("CONFLICT", "rolled-back")
		}
		return Settled{}, fail("NOT_FOUND", "change")
	}
	now := e.now()
	s := Settled{ChangeID: id, Outcome: "confirmed", Reason: "admin", Revision: p.Next.Revision, At: now}
	e.mu.Lock()
	st := e.st
	st.Policy, st.LastSettled, st.Latest = p.Next, &s, now
	st.Held = stillHeld(st.Held, p.Next)
	e.mu.Unlock()
	// The confirmed version is safe on disk before the intent disappears. A
	// stop between the two finds a confirmed version and keeps it.
	if err := e.files.write(fileState, st); err != nil {
		return Settled{}, storage(err)
	}
	e.cancel("watchdog")
	e.mu.Lock()
	e.st, e.pending = st, nil
	e.mu.Unlock()
	if err := e.files.remove(filePending); err != nil {
		e.log.Error("the finished change is still noted", "cause", cause(err))
	}
	if err := e.sys.Tidy(context.WithoutCancel(ctx), e.view()); err != nil {
		e.log.Error("unused parts were not removed", "cause", cause(err))
	}
	e.schedule()
	e.publish(Event{Kind: "settled", Settled: &s})
	return s, nil
}

// stillHeld drops holds of groups that no longer exist or now have an external
// path, because the reason for the hold is gone.
func stillHeld(held []string, p netstate.Policy) []string {
	return slices.DeleteFunc(slices.Clone(held), func(id string) bool {
		g := p.GroupByID(id)
		if g == nil {
			return true
		}
		pr := p.ProfileByID(g.ProfileID)
		return pr != nil && pr.Mode == netstate.ModeExit
	})
}

// Rollback returns to the last confirmed policy because the owner asked.
func (e *Engine) Rollback(ctx context.Context, id string) (Settled, error) {
	if err := e.take(); err != nil {
		return Settled{}, err
	}
	defer e.change.Unlock()
	e.mu.RLock()
	p, last := e.pending, e.st.LastSettled
	e.mu.RUnlock()
	if p == nil || p.ChangeID != id {
		if last != nil && last.ChangeID == id && last.Outcome == "rolled-back" {
			return *last, nil
		}
		return Settled{}, fail("NOT_FOUND", "change")
	}
	if err := e.goBack(context.WithoutCancel(ctx), "admin"); err != nil {
		return Settled{}, err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return *e.st.LastSettled, nil
}

// expire is the watchdog. It runs inside this process, so neither the daemon
// nor a browser has to be alive for it.
func (e *Engine) expire(id string) {
	if e.take() != nil {
		return
	}
	defer e.change.Unlock()
	e.mu.RLock()
	p := e.pending
	e.mu.RUnlock()
	if p == nil || p.ChangeID != id {
		return
	}
	if err := e.goBack(context.Background(), "timeout"); err != nil {
		e.log.Error("the previous version is not complete, devices stay closed", "cause", cause(err))
	}
}

// goBack settles the waiting change as undone. The decision is on disk before
// the machine changes, so an interruption leads to the same place.
func (e *Engine) goBack(ctx context.Context, reason string) error {
	e.cancel("watchdog")
	now := e.now()
	e.mu.Lock()
	p := e.pending
	from := e.running
	st := e.st
	st.Policy = st.Policy.Clone()
	st.Policy.Revision = p.Next.Revision + 1
	s := Settled{ChangeID: p.ChangeID, Outcome: "rolled-back", Reason: reason, Revision: st.Policy.Revision, At: now}
	if reason == "timeout" && p.Stage == stageOpen {
		// Devices were using the stronger path. Dropping them back onto the home
		// connection without a word would expose them.
		s.Held = lessProtected(p.Next, st.Policy)
		st.Held = union(st.Held, s.Held)
	}
	st.LastSettled, st.Latest = &s, now
	e.mu.Unlock()
	werr := e.files.write(fileState, st)
	if werr == nil {
		werr = e.files.remove(filePending)
	}
	e.mu.Lock()
	e.st, e.pending = st, nil
	e.mu.Unlock()

	err := e.move(ctx, from, st.Policy, false)
	if err == nil {
		err = e.sys.Tidy(ctx, e.view())
	}
	if err != nil {
		e.setHealthy(false)
		e.shutAll(ctx)
		e.poke()
	}
	e.schedule()
	e.publish(Event{Kind: "settled", Settled: &s})
	if err != nil {
		return err
	}
	if werr != nil {
		return storage(werr)
	}
	return nil
}

// shutAll closes every profile. It is the last resort and must not depend on
// anything that just failed.
func (e *Engine) shutAll(ctx context.Context) {
	e.mu.RLock()
	all := maps.Clone(e.closed)
	for _, p := range e.running.InUse() {
		all[p.Slot] = true
	}
	e.mu.RUnlock()
	if err := e.setGate(ctx, all); err != nil {
		e.log.Error("closing failed", "cause", cause(err))
	}
}

// Reopen lets a held group use its profile again.
func (e *Engine) Reopen(ctx context.Context, group string) error {
	if err := e.take(); err != nil {
		return err
	}
	defer e.change.Unlock()
	e.mu.RLock()
	st := e.st
	e.mu.RUnlock()
	if !slices.Contains(st.Held, group) {
		return fail("NOT_FOUND", "group")
	}
	st.Held = slices.DeleteFunc(slices.Clone(st.Held), func(g string) bool { return g == group })
	if err := e.files.write(fileState, st); err != nil {
		return storage(err)
	}
	e.mu.Lock()
	e.st = st
	e.gen++
	e.mu.Unlock()
	if err := e.sys.Rules(context.WithoutCancel(ctx), e.view()); err != nil {
		return wrap("INTERNAL", "rules", err)
	}
	e.publish(Event{Kind: "policy"})
	return nil
}

// view is a snapshot of what the machine should look like now.
func (e *Engine) view() netstate.View {
	e.mu.RLock()
	p := e.running
	e.mu.RUnlock()
	return e.viewOf(p)
}

func (e *Engine) viewOf(p netstate.Policy) netstate.View {
	now := e.now()
	e.mu.RLock()
	defer e.mu.RUnlock()
	exits := make(map[string]netstate.Exit, len(e.st.Exits))
	for k, v := range e.st.Exits {
		exits[k] = v
	}
	return netstate.View{
		Host: e.o.Host, Policy: p.WithoutExpired(now), Peers: slices.Clone(e.peers), Exits: exits,
		Closed: slots(e.closed), Held: slices.Clone(e.st.Held), OnLink: slices.Clone(e.machine.OnLink), OnlyOwnForwarding: e.machine.OnlyOwnForwarding,
		DaemonUID: e.o.DaemonUID, ResolverUID: e.o.ResolverUID,
	}
}

// now never goes back, even when somebody turns the clock back.
func (e *Engine) now() time.Time {
	t := e.clock.Now().UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.Before(e.st.Latest) {
		return e.st.Latest
	}
	e.st.Latest = t
	return t
}

func (e *Engine) setHealthy(ok bool) {
	e.mu.Lock()
	e.healthy = ok
	e.mu.Unlock()
}

func slots(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for s, on := range m {
		if on {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func wrap(code, detail string, err error) error {
	var known *Error
	if errors.As(err, &known) {
		return err
	}
	return &Error{Code: code, Detail: detail, Cause: err}
}

func storage(err error) error {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return &Error{Code: "STORAGE_FULL", Cause: err}
	}
	return &Error{Code: "INTERNAL", Detail: "journal", Cause: err}
}

// cause is for the local system journal only. It never contains keys, because
// no step puts one into an error.
func cause(err error) string {
	var known *Error
	if errors.As(err, &known) && known.Cause != nil {
		return known.Cause.Error()
	}
	return err.Error()
}
