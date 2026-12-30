package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/storage"
)

// crashLimit is how many starts in a row may try to bring a connection back
// before a person has to decide. Without it a fault that ends the agent would
// repeat for ever.
const crashLimit = 3

// recover compares the journal with the system and continues from there. It
// never repeats an old change blindly: it either builds the wanted connection
// from its first step, or takes away what is left.
func (e *Engine) recover() {
	c := &e.co
	if e.jn() == nil {
		e.stuck(&failure{reason: ReasonJournal})
		return
	}
	want, crashes := e.jn().Desired(), len(e.jn().Pending())
	ctx, done := e.begin(true)
	on := want.Mode != "" && want.Mode != ModeOff
	if !on && len(e.jn().Owned()) == 0 {
		left, _ := e.leftovers(ctx) // most often there is nothing, so no answer is no alarm
		done()
		if len(left) > 0 {
			// Something of ours is active and nobody knows why. It may be what
			// keeps a person safe, so it is not taken away without asking.
			e.stuck(&failure{reason: ReasonNoRecord})
			return
		}
		e.idle(nil)
		return
	}
	ictx, cancel := context.WithTimeout(ctx, probeLimit)
	states, err := e.inspect(ictx)
	cancel()
	done()
	foreign, gone, theirs, linked := false, true, false, false
	for _, s := range states {
		linked = linked || s.Resource.Kind == "interface" && s.State != "missing"
		guard := s.Resource.Kind == "firewall"
		foreign = foreign || s.State == "changed-by-other"
		theirs = theirs || guard && s.State == "changed-by-other"
		gone = gone && !(guard && s.State == "owned")
	}
	foreign, gone = foreign && err == nil, gone || err != nil
	t, lost := e.targetOf(want)
	if t.strict() {
		// Less was only tried, and nobody confirmed it. That may have needed no exit,
		// so none is on record, and the profile finds its own again.
		want.Strict = true
	}
	if !want.Strict {
		// A manual connection that may still run is not interrupted. After a pause
		// there is none, and nothing gets out until it is back.
		gone = err == nil && (gone || !linked)
	}
	if lost != "" && e.db == nil {
		lost = ReasonDatabase
	}
	known := lost == ""
	// Somebody wanted it, and nobody ended it since. A manual connection ends when
	// the computer starts again, and filters without a VPN never closed anything.
	kept := want.Strict || want.Boot == e.o.Boot && want.Mode != ModeFilters
	secure := func() {
		e.secure(t, gone)
		if err != nil && kept && c.guard == nil {
			e.close(t, nil) // nobody could see whether one is there
		}
	}
	if !known && kept {
		// The guard needs no profile and no exit.
		t.profile.RoutingMode, t.profile.FailureMode = ModeDirect, "strict"
		if !want.Strict {
			t.profile.FailureMode = "manual"
			secure = func() { e.close(t, nil) }
		}
	}
	switch {
	case !on && !foreign:
		e.release(nil)
	case foreign:
		e.freeze()
		look := func() {}
		if known && want.Strict {
			look = func() { e.lookAtGuard(t) }
		}
		if on && kept && !theirs {
			look = secure // what somebody changed is not the guard
		}
		e.stay(t, known && want.Strict, ReasonConflict, look)
		e.announceRecovery()
	case !known && kept:
		e.stay(t, false, lost, secure)
		if want.Strict && want.ExitID == "" {
			// It was to connect by itself and something was missing. Say what.
			c.rule = want.ProfileID
			e.retryRule()
		}
	case !known:
		e.release(&failure{reason: lost})
	case crashes >= crashLimit && kept:
		// The guard of an attempt lets a manual connection use its tunnel, and
		// nobody has looked at that one.
		e.stay(t, true, ReasonInterrupted, func() { e.close(t, nil) })
		c.refused = true // until a person asks, or on another network
	case crashes >= crashLimit:
		e.release(&failure{reason: ReasonInterrupted})
	case kept || want.Boot == e.o.Boot:
		c.want, c.was = &t, true
		e.replaceOp(e.startOp("connect").OperationID)
		e.request(t)
		secure()
		e.try()
	default:
		// The computer was started again. A manual connection ends with that.
		e.release(nil)
	}
}

// stay keeps traffic stopped and says why nothing else happens.
func (e *Engine) stay(t target, known bool, reason string, look func()) {
	c := &e.co
	c.was = true
	if known {
		c.want = &t
		e.request(t)
	}
	look()
	e.update(func(m *model) {
		m.f = facts{phase: phaseBlocked, reason: reason, mode: ModeDirect, exitIP: ipNotConfigured, proofs: m.f.proofs, looking: m.f.looking}
		m.desired = e.jn().Desired().Mode
	})
	e.planChecks()
}

// lookLimit is enough for most computers to find their network after a start. A
// person can do nothing while the state is "recovering", so it ends then.
const lookLimit = 10 * time.Second

// fastenLimit is long, because nothing else is worth doing before the guard is
// in place. Giving up earlier would leave a slow computer open.
const fastenLimit = 20 * time.Second

const secureLimit = 2 * time.Second // to read what a guard needs to know

// secure puts the guard of a connection that was up in place, before anything
// that can fail. While the agent was away, somebody may have taken the guard
// off, and an attempt can end long before it sets its own. It is also what makes
// the adapter watch the guard and put it back: it only does that with a guard it
// was given in this run. Until all this is done the state is "recovering".
//
// gone says that the guard of the last run is not there, or may not be. No
// tunnel is left then that applications could be kept waiting for.
func (e *Engine) secure(t target, gone bool) {
	c := &e.co
	if gone {
		e.close(t, nil)
		return
	}
	c.made = false // not in this run, as far as anybody knows
	if t.mode() == ModeFilters {
		return // names only; nothing else was ever stopped
	}
	e.update(func(m *model) { m.f.looking = e.mono() + lookLimit })
	ctx, done := e.begin(true)
	defer done()
	lctx, cancel := context.WithTimeout(ctx, secureLimit)
	ls, f := e.links(lctx, t)
	cancel()
	switch {
	case f == nil && e.barred(ls[0]) != nil:
		e.closeAll(t)
	case f == nil:
		// The guard an attempt begins with. If the tunnel still runs, a strict
		// profile waits here until it has been checked again.
		c.last = ls[0]
		plan := ls[0].plan
		plan.Hold = ls[0].hold
		e.fasten(plan)
	case t.strict() && c.guard == nil:
		e.closeAll(t)
	}
	if c.guard != nil {
		_ = e.proveBlock(ctx, c.last, *c.guard)
	}
}

// close stops everything before the way back to a connection is tried. was is
// the one that was up before, if this run knows it.
func (e *Engine) close(t target, was *link) {
	c := &e.co
	c.made = false
	if t.mode() == ModeFilters {
		return // names only; nothing else was ever stopped
	}
	c.bare = true
	e.update(func(m *model) { m.f.looking = e.mono() + lookLimit })
	ctx, done := e.begin(true)
	defer done()
	defer func() { _ = e.proveBlock(ctx, c.last, *c.guard) }()
	l := was
	if !t.strict() && (l == nil || !l.sameWay(t)) {
		// An exit can be given by a name that nobody has looked up yet, and
		// afterwards nobody can.
		lctx, cancel := context.WithTimeout(ctx, secureLimit)
		if ls, f := e.links(lctx, t); f == nil {
			l = ls[0]
		}
		cancel()
	}
	if t.strict() || l == nil || !l.canHold {
		if e.closeAll(t) == nil || t.strict() || l == nil {
			return
		}
		// Not every system can do that. Then the guard of the connection has to do:
		// it lets everybody into the tunnel and nowhere else, and there is none.
	}
	n := *l
	n.target, n.plan.Strict, n.plan.LAN = t, false, e.lan(t, n.plan)
	c.last = &n
	plan := n.plan
	plan.Hold = n.canHold
	e.fasten(plan)
}

// closeAll sets a guard that needs to know nothing about the exit. Even the
// tunnel is closed until an attempt has got further. Only a strict profile asks
// to stay closed over a start of the computer. That promise is not taken back
// while it is not known whether this system can keep it, because a strict profile
// that asks for less would open the next start.
//
// The system is not asked beforehand, as it may not answer. Only when it is
// certain that it cannot do one of the two, the other one has to close
// everything for now, and the attempt says what is missing.
func (e *Engine) closeAll(t target) *failure {
	set := func(strict bool) *failure {
		e.co.last = &link{target: t, plan: platform.Plan{Strict: strict, Hold: !strict, LAN: e.lan(t, platform.Plan{})}}
		return e.fasten(e.co.last.plan)
	}
	f := set(t.strict())
	if f != nil && f.reason == "PROFILE_UNSUPPORTED" {
		f = set(!t.strict())
	}
	return f
}

// fasten sets the guard whatever else is going on. A newer request or another
// network is no reason to leave the computer open.
func (e *Engine) fasten(plan platform.Plan) *failure {
	plan.OperationID, plan.Generation = orElse(e.co.op, randomID("op")), e.generation()
	ctx, cancel := context.WithTimeout(e.ctx, fastenLimit)
	defer cancel()
	if err := e.protect(ctx, plan.OperationID, plan); err != nil {
		return failedWith(ctx, err)
	}
	return nil
}

// lookAtGuard checks a guard that somebody else changed. A person has to decide
// about it, so it stays as it is.
func (e *Engine) lookAtGuard(t target) {
	c := &e.co
	e.update(func(m *model) { m.f.looking = e.mono() + lookLimit })
	ctx, done := e.begin(true)
	defer done()
	ls, f := e.links(ctx, t)
	if f != nil || t.mode() == ModeFilters {
		return
	}
	c.last, c.theirs = ls[0], true
	for _, hold := range []bool{false, ls[0].hold} {
		plan := ls[0].plan
		plan.Hold = hold
		c.guard, c.shut = &plan, closes(plan)
		if e.proveBlock(ctx, ls[0], plan) == nil {
			return
		}
	}
	c.shut = false
}

func (e *Engine) request(t target) {
	if e.owner() != t.by {
		defer e.keepOwner()
	}
	e.update(func(m *model) {
		m.requestedProfile, m.requestedExit, m.desired, m.owner = t.profile.ProfileID, t.exit, t.mode(), t.by
	})
}

// targetOf finds what the journal names, or says why it cannot be used again.
// Only the profile as it is stored now counts.
func (e *Engine) targetOf(d journal.Desired) (t target, lost string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d.Mode == ModeFilters && d.ProfileID == "" {
		t = filtersOnly
		t.by = e.m.owner
		t.resolver = val(e.m.prefs.ResolverID)
		return t, ""
	}
	p := e.m.profiles[d.ProfileID]
	if p == nil {
		return target{}, ReasonExitGone
	}
	if e.below(p.Profile, false) != "" {
		return target{}, ReasonManaged
	}
	// Earlier versions did not write down whose it was.
	t = target{profile: p.Profile, exit: d.ExitID, resolver: val(e.m.prefs.ResolverID), by: orElse(e.m.owner, orElse(p.Owner, byAdmin))}
	if t.mode() == ModeDirect && e.m.exits[d.ExitID] == nil {
		return t, ReasonExitGone
	}
	return t, ""
}

func (e *Engine) inspect(ctx context.Context) ([]platform.ResourceState, error) {
	return e.o.Adapter.Inspect(ctx, e.jn().Resources())
}

// leftovers finds what carries our mark although no journal names it. What
// another program changed is theirs now, except for a guard: as long as one is
// there, traffic may be stopped, and nobody may be told that all is off.
func (e *Engine) leftovers(ctx context.Context) ([]platform.ResourceState, error) {
	states, err := adapterCalls{e}.Inspect(ctx, nil)
	return slices.DeleteFunc(states, func(s platform.ResourceState) bool {
		return s.State == "missing" || s.State != "owned" && s.Resource.Kind != "firewall"
	}), err
}

func (e *Engine) freeze() { e.update(func(m *model) { m.frozen = true }) }

// frozen reports whether a foreign change has to be decided on first.
func (e *Engine) frozen() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.frozen
}

// report says what is on the system and what to do about it.
func (e *Engine) report(ctx context.Context) (contracts.RecoveryReport, *agentapi.Error) {
	r := contracts.RecoveryReport{PendingOperations: []contracts.Operation{}, OwnedResources: []contracts.RecoveryReportOwnedResourcesItem{}, Conflicts: []string{}}
	e.mu.Lock()
	phase, frozen := e.m.f.phase, e.m.frozen
	for _, id := range e.m.opOrder {
		if o := e.m.ops[id]; o.Result == "pending" && e.m.private[id] == "" { // a measurement changes nothing
			r.PendingOperations = append(r.PendingOperations, o)
		}
	}
	e.mu.Unlock()
	var states []platform.ResourceState
	var err error
	if e.jn() == nil {
		r.Conflicts = append(r.Conflicts, ReasonJournal)
	} else {
		states, err = e.inspect(ctx)
	}
	if err == nil && len(states) == 0 && phase != phaseActive {
		states, err = e.o.Adapter.Inspect(ctx, nil) // by the marks alone
	}
	if err != nil {
		var ae *agentapi.Error
		if errors.As(err, &ae) {
			return r, ae
		}
		return r, refuse("INTERNAL")
	}
	items, conflicts, guard := rescue.Items(states, phase != phaseIdle && phase != phaseFailed && !frozen)
	r.OwnedResources, r.Conflicts, r.GuardActive = items, append(r.Conflicts, conflicts...), &guard
	left := slices.ContainsFunc(states, func(s platform.ResourceState) bool { return s.State != "missing" })
	r.Needed = e.jn() == nil || frozen || left && (phase == phaseFailed || phase == phaseIdle)
	return r, nil
}

func (e *Engine) announceRecovery() {
	ctx, cancel := context.WithTimeout(e.ctx, probeLimit)
	defer cancel()
	r, err := e.report(ctx)
	if err != nil {
		return
	}
	e.mu.Lock()
	e.publish(nil, "recovery.needed", r)
	e.mu.Unlock()
}

// restore undoes what a person chose, or everything. Afterwards nothing is
// wanted any more, so a restart does not bring the guard back.
func (e *Engine) restore(op string, ids []string, override bool) func() {
	return func() {
		c := &e.co
		e.replaceOp(op)
		c.want, c.cur, c.back, c.retryAt, c.pauseEnd = nil, nil, nil, 0, 0
		e.stage(op, "DISCONNECTING")
		e.update(func(m *model) { m.f.phase, m.f.reason = phaseRecovering, "" })
		ctx, done := e.begin(false)
		defer done()
		f := e.undo(ctx, op, ids, override)
		if f != nil {
			if !f.interrupted {
				e.stuck(f)
			}
			e.settled("error", f.exact())
			return
		}
		c.last, c.guard, c.shut, c.theirs, c.rule = nil, nil, false, false, ""
		e.stopResolver()
		e.update(func(m *model) { m.frozen = false })
		e.idle(nil)
		e.settled("ok", "")
	}
}

// adapterCalls sends every call through the queue of the coordinator.
type adapterCalls struct{ e *Engine }

func (a adapterCalls) Inspect(ctx context.Context, rs []platform.Resource) ([]platform.ResourceState, error) {
	return ask(ctx, a.e, func(ctx context.Context) ([]platform.ResourceState, error) { return a.e.o.Adapter.Inspect(ctx, rs) })
}

func (a adapterCalls) Restore(ctx context.Context, rs []platform.Resource, override bool, rec platform.Recorder) ([]platform.ResourceState, error) {
	return ask(ctx, a.e, func(ctx context.Context) ([]platform.ResourceState, error) {
		return a.e.o.Adapter.Restore(ctx, rs, override, rec)
	})
}

func (a adapterCalls) RemoveOwned(ctx context.Context) error {
	return a.e.system(ctx, a.e.o.Adapter.RemoveOwned)
}

func (e *Engine) undo(ctx context.Context, op string, ids []string, override bool) *failure {
	unrecorded := e.jn() == nil || len(e.jn().Resources()) == 0
	if unrecorded && len(ids) > 0 {
		// Without a record there is only all or nothing, and a person who chose
		// something else did not ask to open the network.
		left, err := e.leftovers(ctx)
		if err != nil || slices.ContainsFunc(left, func(s platform.ResourceState) bool { return !slices.Contains(ids, s.Resource.ID) }) {
			return &failure{reason: ReasonNoRecord}
		}
	}
	if len(ids) == 0 || unrecorded {
		if _, err := rescue.Undo(ctx, adapterCalls{e}, e.jn(), override, op); err != nil {
			switch {
			case errors.Is(err, rescue.ErrStillThere):
				return broken("INTERNAL", "STILL_THERE")
			case errors.Is(err, journal.ErrFull):
				return &failure{reason: "STORAGE_FULL"}
			}
			return failedWith(ctx, err)
		}
		if e.jn() == nil {
			jn, err := journal.Renew(filepath.Join(e.o.Dir, JournalFile), e.now(), journal.Options{})
			if err != nil {
				return &failure{reason: "STORAGE_FULL"}
			}
			e.record.Store(jn)
		}
		return nil
	}
	e.forget()
	rs := slices.DeleteFunc(e.jn().Resources(), func(r platform.Resource) bool { return !slices.Contains(ids, r.ID) })
	if _, err := (adapterCalls{e}).Restore(ctx, rs, override, e.recorder(op)); err != nil {
		return failedWith(ctx, err)
	}
	if len(e.jn().Owned()) > 0 {
		return &failure{reason: ReasonConflict}
	}
	if !e.forget() { // with nothing left to undo this needs no room
		return &failure{reason: "STORAGE_FULL"}
	}
	e.settle()
	return nil
}

const backupEvery = 24 * time.Hour

// upkeep removes what has outlived its use and keeps one checked copy of the
// database. A person can go back to it when the original is damaged.
func (e *Engine) upkeep() {
	if e.db == nil {
		return
	}
	file := filepath.Join(e.o.Dir, BackupFile)
	old := func(path string) bool {
		st, err := os.Stat(path)
		return err == nil && e.now().Sub(st.ModTime()) >= backupEvery
	}
	for {
		_ = e.store(func(tx *storage.Tx) error { tx.Prune(e.now()); return nil })
		_ = e.db.Scrub(e.ctx)
		e.tidyJournal()
		e.copies.Lock()
		if _, err := os.Stat(file); err != nil || old(file) {
			_ = e.db.Backup(file)
		}
		if before := e.db.CopyBeforeUpdate(); old(before) {
			_ = os.Remove(before) // the new version has run for a day
		}
		e.copies.Unlock()
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(storage.PruneEvery):
		}
	}
}

// tidyJournal removes finished connections from the record of what is in place.
// It does that by itself only when the file has grown, which can take months.
func (e *Engine) tidyJournal() {
	if jn := e.jn(); jn != nil {
		_ = jn.Tidy()
	}
}

// erased makes sure that what a person has deleted does not live on next to the
// database: in its journal file, in a copy from before, or in the record of what
// is in place.
func (e *Engine) erased() {
	if !e.erasing.Swap(true) { // one run covers everything deleted until it begins
		e.bg(e.eraseCopies)
	}
}

func (e *Engine) eraseCopies() {
	e.copies.Lock()
	defer e.copies.Unlock()
	e.erasing.Store(false)
	if e.db == nil {
		return
	}
	_ = e.db.Scrub(e.ctx)
	e.tidyJournal()
	// By now the new version has opened the database and answered a person.
	_ = os.Remove(e.db.CopyBeforeUpdate())
	if file := filepath.Join(e.o.Dir, BackupFile); e.db.Backup(file) != nil {
		_ = os.Remove(file) // better no copy than one that still has it
	}
}
