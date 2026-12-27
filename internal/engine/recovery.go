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
		left := e.leftovers(ctx)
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
	states, err := e.inspect(ctx)
	done()
	foreign := err == nil && slices.ContainsFunc(states, func(s platform.ResourceState) bool { return s.State == "changed-by-other" })
	t, known := e.targetOf(want)
	switch {
	case !on && !foreign:
		e.release(nil)
	case foreign:
		e.freeze()
		e.stay(t, known && want.Strict, ReasonConflict)
		e.announceRecovery()
	case !known && want.Strict:
		reason := ReasonExitGone
		if e.db == nil {
			reason = ReasonDatabase
		}
		e.stay(t, false, reason)
	case !known:
		e.release(&failure{reason: ReasonExitGone})
	case crashes >= crashLimit && want.Strict:
		e.stay(t, true, ReasonInterrupted)
	case crashes >= crashLimit:
		e.release(&failure{reason: ReasonInterrupted})
	case want.Strict || want.Boot == e.o.Boot:
		c.want, c.was = &t, true
		e.replaceOp(e.startOp("connect").OperationID)
		e.request(t)
		e.try()
	default:
		// The computer was started again. A manual connection ends with that.
		e.release(nil)
	}
}

// stay leaves the guard where it is and says why nothing else happens. With a
// known target the block is checked, otherwise nobody can claim it.
func (e *Engine) stay(t target, known bool, reason string) {
	c := &e.co
	c.was = true
	e.update(func(m *model) {
		m.f = facts{phase: phaseBlocked, reason: reason, mode: ModeDirect, exitIP: ipNotConfigured}
		m.desired = e.jn().Desired().Mode
	})
	if !known {
		return
	}
	c.want = &t
	e.request(t)
	ctx, done := e.begin(true)
	defer done()
	if ls, f := e.links(ctx, t); f == nil {
		// Nobody knows whether applications were let through before the agent
		// ended, so either form of the guard counts.
		c.last = ls[0]
		for _, hold := range []bool{false, ls[0].hold} {
			plan := ls[0].plan
			plan.Hold = hold
			c.guard = &plan
			if e.proveBlock(ctx, ls[0], plan) == nil {
				break
			}
		}
	}
	e.planChecks()
}

func (e *Engine) request(t target) {
	e.update(func(m *model) {
		m.requestedProfile, m.requestedExit, m.desired = t.profile.ProfileID, t.exit, t.mode()
	})
}

// targetOf finds what the journal names. Only the profile as it is stored now
// counts.
func (e *Engine) targetOf(d journal.Desired) (target, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d.Mode == ModeFilters && d.ProfileID == "" {
		t := filtersOnly
		t.resolver = val(e.m.prefs.ResolverID)
		return t, true
	}
	p := e.m.profiles[d.ProfileID]
	if p == nil {
		return target{}, false
	}
	t := target{profile: p.Profile, exit: d.ExitID, resolver: val(e.m.prefs.ResolverID)}
	if t.mode() == ModeDirect && e.m.exits[d.ExitID] == nil {
		return t, false
	}
	return t, true
}

func (e *Engine) inspect(ctx context.Context) ([]platform.ResourceState, error) {
	return e.o.Adapter.Inspect(ctx, e.jn().Resources())
}

// leftovers finds what carries our mark although no journal names it.
func (e *Engine) leftovers(ctx context.Context) []platform.ResourceState {
	states, _ := e.o.Adapter.Inspect(ctx, nil)
	return slices.DeleteFunc(states, func(s platform.ResourceState) bool { return s.State == "missing" })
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
		if o := e.m.ops[id]; o.Result == "pending" {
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
	r.GuardActive = ptr(false)
	for _, s := range states {
		it := contracts.RecoveryReportOwnedResourcesItem{ID: s.Resource.ID, Kind: s.Resource.Kind, State: s.State, RecommendedAction: "restore"}
		switch {
		case s.State == "changed-by-other":
			it.RecommendedAction = "ask"
			r.Conflicts = append(r.Conflicts, s.Resource.ID)
		case phase != phaseIdle && phase != phaseFailed && !frozen:
			it.RecommendedAction = "keep" // it belongs to a connection somebody wants
		}
		if s.Resource.Kind == "firewall" && s.State != "missing" {
			r.GuardActive = ptr(true)
		}
		r.OwnedResources = append(r.OwnedResources, it)
	}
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

// restore undoes what a person chose. Afterwards nothing is wanted any more, so
// a restart does not bring the guard back.
func (e *Engine) restore(op string, ids []string, override bool) func() {
	return func() {
		c := &e.co
		e.replaceOp(op)
		c.want, c.cur, c.back, c.retryAt, c.pauseEnd = nil, nil, nil, 0, 0
		e.stage(op, "DISCONNECTING")
		e.update(func(m *model) { m.f.phase, m.f.reason = phaseRecovering, "" })
		ctx, done := e.begin(false)
		defer done()
		if e.jn() == nil || len(e.jn().Owned()) == 0 {
			if f := e.removeMarked(ctx); f != nil {
				if !f.interrupted {
					e.stuck(f)
				}
				e.settled("error", f.exact())
				return
			}
		} else {
			e.forget()
			if f := e.undo(ctx, op, ids, override); f != nil {
				if !f.interrupted {
					e.stuck(f)
				}
				e.settled("error", f.exact())
				return
			}
			e.settle()
			// A journal that lost something does not know about all of it.
			if left := e.leftovers(ctx); len(ids) == 0 && slices.ContainsFunc(left, func(s platform.ResourceState) bool { return s.State == "owned" }) {
				if f := e.removeMarked(ctx); f != nil {
					if !f.interrupted {
						e.stuck(f)
					}
					e.settled("error", f.exact())
					return
				}
			}
		}
		c.last, c.guard = nil, nil
		e.stopResolver()
		e.update(func(m *model) { m.frozen = false })
		e.idle(nil)
		e.settled("ok", "")
	}
}

func (e *Engine) undo(ctx context.Context, op string, ids []string, override bool) *failure {
	if len(ids) == 0 {
		return e.teardown(ctx, override)
	}
	rs := slices.DeleteFunc(e.jn().Resources(), func(r platform.Resource) bool { return !slices.Contains(ids, r.ID) })
	if err := e.system(ctx, func(ctx context.Context) error {
		_, err := e.o.Adapter.Restore(ctx, rs, override, e.recorder(op))
		return err
	}); err != nil {
		return failedWith(ctx, err)
	}
	if len(e.jn().Owned()) > 0 {
		return &failure{reason: ReasonConflict}
	}
	return nil
}

// removeMarked works without a journal, from the marks on the system alone. A
// damaged journal is kept next to the new one.
func (e *Engine) removeMarked(ctx context.Context) *failure {
	// What another program put in place stays, and that is not a failure:
	// everything of ours is gone all the same.
	if err := e.system(ctx, e.o.Adapter.RemoveOwned); err != nil {
		if f := failedWith(ctx, err); f.reason != ReasonConflict {
			return f
		}
	}
	if e.jn() == nil {
		jn, err := FreshJournal(e.o.Dir, e.now())
		if err != nil {
			return &failure{reason: "STORAGE_FULL"}
		}
		e.record.Store(jn)
	}
	if !e.forget() {
		return &failure{reason: "STORAGE_FULL"}
	}
	return nil
}

// FreshJournal puts a damaged journal aside and starts a new one.
func FreshJournal(dir string, now time.Time) (*journal.Journal, error) {
	path := filepath.Join(dir, JournalFile)
	if err := os.Rename(path, path+".damaged-"+now.UTC().Format("20060102-150405")); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return journal.Open(path, journal.Options{})
}

const backupEvery = 24 * time.Hour

// upkeep removes what has outlived its use and keeps one checked copy of the
// database. A person can go back to it when the original is damaged.
func (e *Engine) upkeep() {
	if e.db == nil {
		return
	}
	file := filepath.Join(e.o.Dir, BackupFile)
	for {
		_ = e.store(func(tx *storage.Tx) error { tx.Prune(e.now()); return nil })
		if st, err := os.Stat(file); err != nil || e.now().Sub(st.ModTime()) >= backupEvery {
			_ = e.db.Backup(file)
		}
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(backupEvery):
		}
	}
}
