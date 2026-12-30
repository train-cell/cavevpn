// Package changes carries a policy change from a preview to its end.
//
// The privileged helper applies a change, watches the time and goes back by
// itself. This package decides what the change is, shows its effect first and
// records how it ended. When the two disagree, the helper is right: it knows
// what the machine really does.
package changes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/enrollment"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	// PreviewLife is how long a preview can be applied.
	PreviewLife = 5 * time.Minute
	// ConfirmWithin is how long the machine waits before it goes back.
	ConfirmWithin = time.Minute
)

// Helper is the part of the privileged helper that concerns policies.
type Helper interface {
	Hello(ctx context.Context) (nethelper.Hello, error)
	Status(ctx context.Context) (nethelper.Status, error)
	Check(ctx context.Context, p netstate.Policy) error
	Apply(ctx context.Context, a nethelper.ApplyArgs) (nethelper.ApplyResult, error)
	Confirm(ctx context.Context, id string) (nethelper.Settled, error)
	Rollback(ctx context.Context, id string) (nethelper.Settled, error)
	Reopen(ctx context.Context, group string) error
}

// Preview has the shape of the shared contract.
type Preview struct {
	ChangeID          string    `json:"changeId"`
	Kind              string    `json:"kind"`
	DraftHash         string    `json:"draftHash"`
	BaseRevision      uint64    `json:"baseRevision"`
	Lines             []Line    `json:"lines"`
	Warnings          []string  `json:"warnings"`
	AffectedDevices   int       `json:"affectedDevices"`
	Affected          []string  `json:"affected,omitempty"` // the same devices, so that a screen can name them
	ExpiresAt         time.Time `json:"expiresAt"`
	NeedsConfirmation bool      `json:"needsConfirmation"`
}

// Critical reports whether the change weakens somebody's protection. The
// person who applies it has to give the password again.
func (p Preview) Critical() bool {
	return slices.ContainsFunc(p.Lines, func(l Line) bool { return l.Risk == riskLess })
}

// State is a change as the screen shows it.
type State struct {
	Preview Preview `json:"preview"`
	Stage   string  `json:"stage"`
	Reason  string  `json:"reason"`
	// RemainingMs comes from the helper's own clock.
	RemainingMs int64      `json:"remainingMs"`
	AppliedAt   *time.Time `json:"appliedAt"`
	SettledAt   *time.Time `json:"settledAt"`
}

// By is who asks for a change.
type By struct {
	Role  string
	Login string // empty on the console
	// Fresh means that the password was given a moment ago.
	Fresh bool
}

// Service runs changes.
type Service struct {
	Store   *gatewaystore.Store
	Helper  Helper
	Host    netstate.Host
	Changed func()

	// The event and the answer to a request may arrive together, and what the
	// helper said a moment ago must not be recorded over what it says now.
	settle sync.Mutex

	mu     sync.Mutex
	flying string // the change this process is handing to the helper right now
	waiting
}

// waiting is since when a change of this process waits for its confirmation. The
// store keeps whole milliseconds, in which a connection from just before the
// change would look newer than it. No connection outlives this process, so after
// a restart the time in the store is enough.
type waiting struct {
	change string
	since  time.Time
}

func (s *Service) waits(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = waiting{id, time.Now()}
}

// newer reports whether a connection was made after a change took effect.
func (s *Service) newer(opened time.Time, st State, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waiting.change == id {
		return opened.After(s.waiting.since)
	}
	return st.AppliedAt != nil && opened.After(*st.AppliedAt)
}

func (s *Service) fly(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flying = id
}

func (s *Service) landed(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flying == id {
		s.flying = ""
	}
}

func (s *Service) isFlying(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flying == id
}

func (s *Service) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}

func translate(err error) error {
	switch {
	case errors.Is(err, gatewaystore.ErrNoPolicy):
		return refuse("AGENT_UNREACHABLE", "helper")
	case errors.Is(err, gatewaystore.ErrNotFound):
		return refuse("NOT_FOUND", "change")
	case errors.Is(err, gatewaystore.ErrConflict):
		return refuse("CONFLICT", "change")
	case errors.Is(err, gatewaystore.ErrFull):
		return refuse("STORAGE_FULL", "")
	}
	return err
}

var contractKind = map[string]string{
	"rule.add": "firewall-rule", "rule.remove": "firewall-rule", "exception.add": "filters", "exception.remove": "filters",
	"block.add": "filters", "block.remove": "filters", "resolver.set": "resolver", "verifier.set": "exit",
}

// Preview works out what a request would do, lets the machine test it and
// keeps it for a few minutes. Nothing changes.
func (s *Service) Preview(ctx context.Context, by By, base uint64, r Request) (Preview, error) {
	st, err := s.state(ctx)
	if err != nil {
		return Preview{}, err
	}
	if st.policy.Revision != base {
		return Preview{}, refuse("STALE_REVISION", "")
	}
	next, n, err := r.next(st)
	if err != nil {
		return Preview{}, err
	}
	kind := contractKind[r.Kind]
	if kind == "" {
		kind = "profile"
		if r.Kind == "profile.update" && r.Mode == "" && r.ExitID == "" && r.Combined == nil && r.Filters != nil {
			kind = "filters"
		}
	}
	return s.keep(ctx, by, st, kind, next, n, nil)
}

func (s *Service) state(ctx context.Context) (state, error) {
	st := state{host: s.Host}
	err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		st.now = t.Now()
		if st.policy, err = t.ActivePolicy(); err != nil {
			return err
		}
		if st.devices, err = t.Devices(); err != nil {
			return err
		}
		if st.profileNames, err = t.ProfileNames(); err != nil {
			return err
		}
		groups, err := t.Groups()
		st.groupNames = map[string]string{}
		for _, g := range groups {
			st.groupNames[g.ID] = g.Name
		}
		return err
	})
	return st, translate(err)
}

func (s *Service) keep(ctx context.Context, by By, st state, kind string, next netstate.Policy, n names, notes []string) (Preview, error) {
	if err := s.Helper.Check(ctx, next); err != nil {
		return Preview{}, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return Preview{}, err
	}
	sum := sha256.Sum256(raw)
	p := Preview{
		ChangeID: gatewaystore.NewID("ch"), Kind: kind, DraftHash: hex.EncodeToString(sum[:]), BaseRevision: st.policy.Revision,
		Lines: append(people(st, next, n), compare(st.policy, next)...), Warnings: []string{}, ExpiresAt: st.now.Add(PreviewLife),
	}
	if a, b := upstreamOf(s.Host, st.policy), upstreamOf(s.Host, next); a != b {
		p.Lines = append(p.Lines, Line{"resolver", text(a), text(b), riskNone})
	}
	if st.policy.Verifier != next.Verifier {
		p.Lines = append(p.Lines, Line{"verifier", text(st.policy.Verifier), text(next.Verifier), riskNone})
	}
	var peers []netstate.Peer
	for _, d := range st.devices {
		if peer, ok := enrollment.PeerOf(s.Host, d); ok {
			peers = append(peers, peer)
			if peer.State == netstate.PeerActive && touched(st.policy, next, peer) {
				p.AffectedDevices++
				p.Affected = append(p.Affected, d.ID)
			}
		}
	}
	p.NeedsConfirmation = nethelper.NeedsConfirmation(st.policy, next, peers)
	p.Warnings = append(warnings(st, next, p), notes...)
	preview, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	extra, err := json.Marshal(n)
	if err != nil {
		return p, err
	}
	return p, translate(s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		return t.AddOperation(gatewaystore.Operation{ID: p.ChangeID, Kind: kind, Login: by.Login, BaseRevision: p.BaseRevision, Policy: next, Preview: preview, Names: extra, CreatedAt: st.now, ExpiresAt: p.ExpiresAt})
	}))
}

func upstreamOf(h netstate.Host, p netstate.Policy) string {
	if p.Upstream != nil {
		return p.Upstream.ProviderID
	}
	return h.Upstream.ProviderID
}

func touched(from, to netstate.Policy, p netstate.Peer) bool {
	a, b := from.ProfileOf(p), to.ProfileOf(p)
	if a == nil || b == nil || !a.SamePath(*b) || !slices.Equal(a.Filters, b.Filters) {
		return true
	}
	if len(from.Exceptions) != len(to.Exceptions) || !slices.Equal(from.Blocked, to.Blocked) || (from.Upstream == nil) != (to.Upstream == nil) || from.Upstream != nil && from.Upstream.ProviderID != to.Upstream.ProviderID {
		return true
	}
	mine := func(list []netstate.Rule, group string) (out []string) {
		for _, r := range list {
			if r.GroupID == group {
				out = append(out, r.ID)
			}
		}
		return out
	}
	return !slices.Equal(mine(from.Rules, from.GroupOf(p)), mine(to.Rules, to.GroupOf(p)))
}

// warnings name consequences that the lines alone do not make clear.
func warnings(st state, to netstate.Policy, p Preview) []string {
	from := st.policy
	out := []string{}
	add := func(w string) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	path := func(a, b *netstate.Profile) {
		if b == nil || a != nil && a.SamePath(*b) {
			return
		}
		if a != nil {
			add("open-connections-end")
		}
		switch {
		case b.Mode == netstate.ModeExit:
			add("offline-when-exit-is-down")
		case a != nil && a.Mode == netstate.ModeExit:
			add("home-address-becomes-visible")
		}
		if b.Mode == netstate.ModeDNSOnly {
			add("no-internet-for-group")
		}
	}
	profile := func(p netstate.Policy, group string) *netstate.Profile {
		if g := p.GroupByID(group); g != nil {
			return p.ProfileByID(g.ProfileID)
		}
		return nil
	}
	for _, g := range to.Groups {
		path(profile(from, g.ID), profile(to, g.ID))
	}
	for _, d := range st.devices {
		if live(d) && groupOf(from, d) != groupOf(to, d) {
			path(profile(from, groupOf(from, d)), profile(to, groupOf(to, d)))
		}
	}
	if len(to.Rules) > len(from.Rules) {
		add("local-device-becomes-reachable")
	}
	for _, r := range to.Rules {
		if r.ExpiresAt == nil && !slices.ContainsFunc(from.Rules, func(x netstate.Rule) bool { return x.ID == r.ID }) {
			add("rule-stays-until-you-end-it")
		}
	}
	if len(to.Exceptions) > len(from.Exceptions) {
		add("exception-applies-to-every-profile")
	}
	if p.NeedsConfirmation {
		add("returns-by-itself-without-confirmation")
	}
	return out
}

// Get returns one change with the time the helper still waits.
func (s *Service) Get(ctx context.Context, id string) (State, error) {
	var o gatewaystore.Operation
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) { o, err = t.Operation(id); return err }); err != nil {
		return State{}, translate(err)
	}
	return s.view(ctx, o)
}

// Current returns the change being applied, or the last one that ended.
func (s *Service) Current(ctx context.Context) (*State, error) {
	var o gatewaystore.Operation
	err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if o, err = t.CurrentOperation(); errors.Is(err, gatewaystore.ErrNotFound) {
			o, err = t.LastOperation()
		}
		return err
	})
	if errors.Is(err, gatewaystore.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, translate(err)
	}
	st, err := s.view(ctx, o)
	return &st, err
}

func (s *Service) view(ctx context.Context, o gatewaystore.Operation) (State, error) {
	st := State{Stage: o.Stage, Reason: o.Reason, AppliedAt: o.AppliedAt, SettledAt: o.SettledAt}
	if err := json.Unmarshal(o.Preview, &st.Preview); err != nil {
		return st, err
	}
	if o.Stage == gatewaystore.Waiting {
		h, err := s.Helper.Status(ctx)
		if err != nil {
			return st, err
		}
		if h.Pending != nil && h.Pending.ChangeID == o.ID {
			st.RemainingMs = h.Pending.Remaining.Milliseconds()
		}
	}
	return st, nil
}

// Apply carries out a preview once, for the sign-in that saw it. Whoever signs
// in again looks at a new preview first.
func (s *Service) Apply(ctx context.Context, by By, id string) (State, error) {
	var o gatewaystore.Operation
	var p Preview
	err := s.Store.Do(ctx, func(t *gatewaystore.Tx) (err error) {
		if o, err = t.Operation(id); err != nil {
			return err
		}
		if err := json.Unmarshal(o.Preview, &p); err != nil {
			return err
		}
		switch {
		case o.Stage != gatewaystore.Previewed:
			return refuse("CONFLICT", "change-used")
		case !t.Now().Before(o.ExpiresAt), o.Login != by.Login:
			return refuse("CONFLICT", "preview-expired")
		case p.Critical() && !by.Fresh:
			return refuse("PERMISSION_DENIED", "password-again")
		}
		active, err := t.ActivePolicy()
		if err != nil {
			return err
		}
		if active.Revision != o.BaseRevision {
			return refuse("STALE_REVISION", "")
		}
		if err := t.Advance(id, []string{gatewaystore.Previewed}, gatewaystore.Applying, ""); err != nil {
			if errors.Is(err, gatewaystore.ErrConflict) {
				return refuse("BUSY", "change-waiting")
			}
			return err
		}
		s.fly(id) // in here, so that nobody finds the change without its owner
		return nil
	})
	if err != nil {
		s.landed(id)
		return State{}, translate(err)
	}
	defer s.landed(id)
	s.changed()
	// Whoever asked may leave. The change still has to end properly.
	ctx = context.WithoutCancel(ctx)
	wait := time.Duration(0)
	if p.NeedsConfirmation {
		wait = ConfirmWithin
	}
	if _, err := s.Helper.Apply(ctx, nethelper.ApplyArgs{ChangeID: id, Policy: o.Policy, ConfirmWithin: wait}); err != nil {
		if serr := s.failed(ctx, id, by.Role, err); serr != nil {
			return State{}, serr
		}
		return State{}, err
	}
	if !p.NeedsConfirmation {
		if err := s.fromHelper(ctx, id); err != nil {
			return State{}, err
		}
		return s.Get(ctx, id)
	}
	s.waits(id)
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		if err := t.Audit(gatewaystore.Event{Type: "change.applied", Role: by.Role, Result: "waiting", Revision: &o.Policy.Revision}); err != nil {
			return err
		}
		return t.Advance(id, []string{gatewaystore.Applying}, gatewaystore.Waiting, "")
	}); err != nil && !errors.Is(err, gatewaystore.ErrConflict) { // it may have ended meanwhile
		return State{}, translate(err)
	}
	s.changed()
	return s.Get(ctx, id)
}

// failed records a change that did not happen. The helper has gone back
// already, and may have a new number for the old version.
func (s *Service) failed(ctx context.Context, id, role string, cause error) error {
	h, err := s.Helper.Status(ctx)
	if err == nil && h.LastSettled != nil && h.LastSettled.ChangeID == id {
		return s.Settled(ctx, *h.LastSettled, nethelper.Code(cause))
	}
	defer s.changed()
	return translate(s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		if err := t.Audit(gatewaystore.Event{Type: "change.applied", Role: role, Result: nethelper.Code(cause)}); err != nil {
			return err
		}
		return t.Advance(id, []string{gatewaystore.Applying}, gatewaystore.Failed, nethelper.Code(cause))
	}))
}

func (s *Service) fromHelper(ctx context.Context, id string) error {
	h, err := s.Helper.Status(ctx)
	if err != nil {
		return err
	}
	if h.LastSettled == nil || h.LastSettled.ChangeID != id {
		return refuse("INTERNAL", "change-lost")
	}
	return s.Settled(ctx, *h.LastSettled, "")
}

// Confirm keeps a change. opened is when the caller's connection began: only
// one that was made after the change proves that the gateway can still be
// reached.
func (s *Service) Confirm(ctx context.Context, id string, opened time.Time) (State, error) {
	st, err := s.Get(ctx, id)
	if err != nil {
		return st, err
	}
	switch st.Stage {
	case gatewaystore.Confirmed:
		return st, nil
	case gatewaystore.Waiting:
	default:
		return st, refuse("CONFLICT", "change-over")
	}
	if !s.newer(opened, st, id) {
		return st, refuse("CONFLICT", "same-connection")
	}
	settled, err := s.Helper.Confirm(ctx, id)
	if err != nil && nethelper.Code(err) != "CONFLICT" {
		return st, err
	}
	if serr := s.Settled(ctx, settled, ""); serr != nil {
		return st, serr
	}
	if err != nil {
		return st, refuse("CONFLICT", "change-over")
	}
	return s.Get(ctx, id)
}

// Rollback goes back now.
func (s *Service) Rollback(ctx context.Context, id string) (State, error) {
	st, err := s.Get(ctx, id)
	if err != nil || st.Stage == gatewaystore.RolledBack {
		return st, err
	}
	if st.Stage != gatewaystore.Waiting {
		return st, refuse("CONFLICT", "change-over")
	}
	settled, err := s.Helper.Rollback(ctx, id)
	if err != nil {
		return st, err
	}
	if err := s.Settled(ctx, settled, ""); err != nil {
		return st, err
	}
	return s.Get(ctx, id)
}

// Settled records how a change ended. It may be called more than once for the
// same end.
func (s *Service) Settled(ctx context.Context, e nethelper.Settled, code string) error {
	s.settle.Lock()
	defer s.settle.Unlock()
	return s.settled(ctx, e, code)
}

func (s *Service) settled(ctx context.Context, e nethelper.Settled, code string) error {
	defer s.changed()
	return translate(s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		o, err := t.Operation(e.ChangeID)
		if errors.Is(err, gatewaystore.ErrNotFound) {
			return nil // made on the console, the new policy is adopted instead
		}
		if err != nil {
			return err
		}
		if o.Stage != gatewaystore.Applying && o.Stage != gatewaystore.Waiting {
			return nil
		}
		rev := e.Revision
		if e.Outcome == "confirmed" {
			if err := t.SavePolicy(o.Policy); err != nil {
				return err
			}
			if err := adoptNames(t, o); err != nil {
				return err
			}
			if err := t.Audit(gatewaystore.Event{Type: "change.confirmed", Role: "admin", Result: "ok", Revision: &rev}); err != nil {
				return err
			}
			return t.Advance(o.ID, []string{gatewaystore.Applying, gatewaystore.Waiting}, gatewaystore.Confirmed, e.Reason)
		}
		old, err := t.ActivePolicy()
		if err != nil {
			return err
		}
		old.Revision = rev
		if err := t.SavePolicy(old); err != nil {
			return err
		}
		if err := t.Audit(gatewaystore.Event{Type: "change.undone", Role: "gateway", Result: e.Reason, Revision: &rev}); err != nil {
			return err
		}
		stage, reason := gatewaystore.RolledBack, e.Reason
		if code != "" {
			stage, reason = gatewaystore.Failed, code
		}
		return t.Advance(o.ID, []string{gatewaystore.Applying, gatewaystore.Waiting}, stage, reason)
	}))
}

func adoptNames(t *gatewaystore.Tx, o gatewaystore.Operation) error {
	var n names
	if err := json.Unmarshal(o.Names, &n); err != nil {
		return err
	}
	for id, name := range n.Profiles {
		var err error
		if name == "" {
			err = t.DropProfileName(id)
		} else {
			err = t.PutProfileName(id, name)
		}
		if err != nil {
			return err
		}
	}
	for id, name := range n.Groups {
		if name != "" {
			if err := t.PutGroup(id, name); err != nil {
				return err
			}
		}
	}
	if err := moveMembers(t, o.Policy); err != nil {
		return err
	}
	for id, name := range n.Groups {
		if name == "" {
			if err := t.DropGroup(id, o.Policy.Groups[0].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func moveMembers(t *gatewaystore.Tx, p netstate.Policy) error {
	for device, group := range p.Members {
		if err := t.Move(device, group); err != nil && !errors.Is(err, gatewaystore.ErrConflict) {
			return err
		}
	}
	return nil
}

// Adopt takes over what the helper has in force. It runs at start and after
// the helper was away.
func (s *Service) Adopt(ctx context.Context) error {
	s.settle.Lock()
	defer s.settle.Unlock()
	// The open change comes first. One that begins later is missing in the
	// answers of the helper, and that would say nothing about it.
	var open *gatewaystore.Operation
	flying := false
	if err := s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		o, err := t.CurrentOperation()
		if errors.Is(err, gatewaystore.ErrNotFound) {
			return nil
		}
		open, flying = &o, s.isFlying(o.ID)
		return err
	}); err != nil {
		return translate(err)
	}
	st, err := s.Helper.Status(ctx)
	if err != nil {
		return err
	}
	// The version in force comes last. It must not be older than the end of a
	// change that is recorded below.
	hello, err := s.Helper.Hello(ctx)
	if err != nil {
		return err
	}
	if open != nil {
		switch {
		case st.Pending != nil && st.Pending.ChangeID == open.ID:
			err = s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
				if open.Stage == gatewaystore.Waiting {
					return nil
				}
				return t.Advance(open.ID, []string{gatewaystore.Applying}, gatewaystore.Waiting, "")
			})
			if flying && errors.Is(err, gatewaystore.ErrConflict) {
				err = nil // whoever carries it out was faster
			}
		case st.LastSettled != nil && st.LastSettled.ChangeID == open.ID:
			err = s.settled(ctx, *st.LastSettled, "")
		case flying: // on its way
		default: // the helper never heard of it
			err = s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
				return t.Advance(open.ID, []string{gatewaystore.Applying, gatewaystore.Waiting}, gatewaystore.Failed, "AGENT_UNREACHABLE")
			})
		}
		if err != nil {
			return translate(err)
		}
	}
	return translate(s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		mine, err := t.ActivePolicy()
		if err == nil && mine.Revision == hello.Policy.Revision {
			return nil
		}
		if err != nil && !errors.Is(err, gatewaystore.ErrNotFound) {
			return err
		}
		known, err := t.Groups()
		if err != nil {
			return err
		}
		names, err := t.ProfileNames()
		if err != nil {
			return err
		}
		for _, g := range hello.Policy.Groups {
			if !slices.ContainsFunc(known, func(x gatewaystore.Group) bool { return x.ID == g.ID }) {
				if err := t.PutGroup(g.ID, g.ID); err != nil {
					return err
				}
			}
		}
		for _, p := range hello.Policy.Profiles {
			if names[p.ID] == "" {
				if err := t.PutProfileName(p.ID, p.ID); err != nil {
					return err
				}
			}
		}
		return t.SavePolicy(hello.Policy)
	}))
}

// Reopen lets a held group go on. Its devices then use the version in force,
// which hides less than the one that was undone.
func (s *Service) Reopen(ctx context.Context, group, role string) error {
	if err := s.Helper.Reopen(ctx, group); err != nil {
		return err
	}
	defer s.changed()
	return translate(s.Store.Do(ctx, func(t *gatewaystore.Tx) error {
		return t.Audit(gatewaystore.Event{Type: "group.reopened", Role: role, Result: "ok"})
	}))
}

// Replace previews a complete policy, for a restored backup. What the machine
// cannot do any more becomes stricter, never weaker: a profile whose exit is
// missing gets no way out until the owner chooses one.
func (s *Service) Replace(ctx context.Context, by By, p netstate.Policy) (Preview, error) {
	st, err := s.state(ctx)
	if err != nil {
		return Preview{}, err
	}
	h, err := s.Helper.Status(ctx)
	if err != nil {
		return Preview{}, err
	}
	notes := []string{}
	note := func(w string) {
		if !slices.Contains(notes, w) {
			notes = append(notes, w)
		}
	}
	ready := func(c string) bool {
		return slices.ContainsFunc(h.Filters, func(f nethelper.Filter) bool { return f.Category == c && f.State == "ready" })
	}
	p = p.Clone()
	p.Revision = st.policy.Revision + 1
	for i := range p.Profiles {
		x := &p.Profiles[i]
		had := len(x.Filters)
		x.Filters = slices.DeleteFunc(x.Filters, func(c string) bool { return !ready(c) })
		if len(x.Filters) < had {
			note("filter-needs-download")
		}
		exit := x.Mode != netstate.ModeExit || slices.ContainsFunc(h.Exits, func(e netstate.Exit) bool { return e.ID == x.ExitID })
		if !exit || x.Combined && len(x.Filters) < had {
			x.Mode, x.ExitID, x.Combined = netstate.ModeDNSOnly, "", false
			note("exit-missing")
		}
	}
	had := len(p.Rules)
	p.Rules = slices.DeleteFunc(p.Rules, func(r netstate.Rule) bool { return !netstate.LocalTarget(s.Host, r.Destination) })
	if len(p.Rules) < had {
		note("rule-for-another-network")
	}
	return s.keep(ctx, by, st, "profile", p.WithoutExpired(st.now), names{}, notes)
}
