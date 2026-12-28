// Package rescue takes everything Cave VPN put on a computer away again. The
// agent uses it when a person asks for that, and the console program uses it
// when no agent runs.
package rescue

import (
	"context"
	"errors"
	"slices"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/platform"
)

// System is the part of an adapter that is needed to undo things.
type System interface {
	Inspect(ctx context.Context, recorded []platform.Resource) ([]platform.ResourceState, error)
	Restore(ctx context.Context, rs []platform.Resource, override bool, rec platform.Recorder) ([]platform.ResourceState, error)
	RemoveOwned(ctx context.Context) error
}

// ErrStillThere means that something of ours could not be removed.
var ErrStillThere = errors.New("something of ours is still on the system")

const (
	missing = "missing"
	foreign = "changed-by-other"
)

// Undo gives the network back. It follows the journal where there is one and
// the marks on the system for everything else, so it also works after the
// journal was lost. What another program put in place stays, and left names it.
// Running it again does no harm.
//
// Before anything else it records that no connection is wanted. A start in the
// middle of this must not bring the guard back.
func Undo(ctx context.Context, s System, jn *journal.Journal, override bool, op string) (left []platform.Resource, err error) {
	var recorded []platform.Resource
	var full error
	if jn != nil {
		full = jn.SetDesired(journal.Desired{Mode: "OFF"})
		if recorded = jn.Resources(); len(recorded) > 0 {
			// An error here is not the end: the marks below find the rest.
			_, _ = s.Restore(ctx, recorded, override, jn.Recorder(op))
			recorded = jn.Resources()
		}
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	found, err := s.Inspect(ctx, recorded)
	if err != nil || slices.ContainsFunc(found, func(r platform.ResourceState) bool { return r.State != missing }) {
		var ae *agentapi.Error
		if err := s.RemoveOwned(ctx); err != nil && !(errors.As(err, &ae) && ae.Code == "RESTORE_CONFLICT") {
			return nil, err
		}
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	// Look again. Only the system can say that something is gone.
	if found, err = s.Inspect(ctx, recorded); err != nil {
		return nil, err
	}
	for _, r := range found {
		switch r.State {
		case missing:
		case foreign:
			left = append(left, r.Resource)
		default:
			return nil, ErrStillThere
		}
	}
	if jn != nil {
		rec := jn.Recorder(op)
		for _, r := range jn.Resources() {
			_ = rec.Released(r.ID) // gone, or somebody else's now
		}
		for _, p := range jn.Pending() {
			_ = jn.End(p.ID)
		}
		if full != nil {
			// There is room now that the notes about the resources are gone.
			full = jn.SetDesired(journal.Desired{Mode: "OFF"})
		}
	}
	return left, full
}

// Items describes what is on the system. active is true while a connection
// wants these things to be there.
func Items(states []platform.ResourceState, active bool) (items []contracts.RecoveryReportOwnedResourcesItem, conflicts []string, guard bool) {
	items, conflicts = []contracts.RecoveryReportOwnedResourcesItem{}, []string{}
	for _, s := range states {
		it := contracts.RecoveryReportOwnedResourcesItem{ID: s.Resource.ID, Kind: s.Resource.Kind, State: s.State, RecommendedAction: "restore"}
		switch {
		case s.State == foreign:
			it.RecommendedAction = "ask"
			conflicts = append(conflicts, s.Resource.ID)
		case active:
			it.RecommendedAction = "keep"
		}
		guard = guard || s.Resource.Kind == "firewall" && s.State != missing
		items = append(items, it)
	}
	return items, conflicts, guard
}
