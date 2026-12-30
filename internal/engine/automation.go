package engine

import (
	"cmp"
	"encoding/json"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/storage"
)

// arrived notes that somebody opened the app. The first time after the computer
// was started counts as signing in.
func (e *Engine) arrived(uid string) {
	e.later(func() { e.firstSeen(uid) })
}

func (e *Engine) firstSeen(uid string) {
	e.mu.Lock()
	first := e.m.logins[uid] != e.o.Boot
	if first {
		e.m.logins[uid] = e.o.Boot
	}
	b, _ := json.Marshal(e.m.logins)
	e.mu.Unlock()
	if !first {
		return
	}
	e.bg(func() {
		_ = e.store(func(tx *storage.Tx) error { tx.PutSetting("logins", json.RawMessage(b)); return nil })
	})
	e.startRule(func(p *storage.Profile) bool { return p.Owner == uid && p.AutoConnect.OnLogin })
}

// automate connects by itself where a person asked for that beforehand.
func (e *Engine) automate(evs []platform.Event, moved bool) {
	if moved {
		// Another network is a new situation, so an earlier "disconnect" does not
		// speak for it.
		e.mu.Lock()
		e.jobs.quiet = false
		e.mu.Unlock()
	}
	for _, ev := range evs {
		if ev.Kind == platform.EventNetworkChanged {
			e.awaitName(moved)
		}
	}
	for _, ev := range evs {
		switch ev.Kind {
		case platform.EventNetworkChanged, platform.EventPowerChanged, platform.EventResume:
			e.retryRule()
			e.startRule(untrusted(e.network(), e.co.nameless))
			return
		}
	}
}

// nameTime is enough for a router to answer who it is.
const nameTime = 5 * time.Second

// awaitName begins to wait when a Wi-Fi network has no identity yet. Right
// after joining that is normal. Some networks never have one, because they hand
// out no router that could be recognised.
func (e *Engine) awaitName(moved bool) {
	c := &e.co
	n := e.network()
	switch {
	case n.Kind != "wifi" || n.ID != "":
		c.nameBy, c.nameless = 0, false
	case moved || c.nameBy == 0 && !c.nameless:
		c.nameBy, c.nameless = e.mono()+nameTime, false
	}
}

// noName treats the network as unknown from now on.
func (e *Engine) noName() {
	e.co.nameBy, e.co.nameless = 0, true
	e.startRule(untrusted(e.network(), true))
}

func (e *Engine) network() platform.NetworkInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.network
}

// untrusted matches profiles that protect on a Wi-Fi network the person did
// not mark as trusted. The mark belongs to the network's ID, which covers more
// than its name: anybody can call a network the same. A network without an ID
// can be no trusted one, once it had the time to get one.
func untrusted(n platform.NetworkInfo, nameless bool) func(*storage.Profile) bool {
	return func(p *storage.Profile) bool {
		return p.AutoConnect.OnUntrustedWifi && n.Kind == "wifi" && (n.ID != "" || nameless) && !slices.Contains(p.AutoConnect.TrustedNetworkIDs, n.ID)
	}
}

// startRule connects the first profile that matches, unless a connection is up
// or on its way, or the person just disconnected. Filters without a VPN stop no
// traffic, so a rule that asks for protection goes above them, also while they
// are lost and made again: on another network that is what happens first.
func (e *Engine) startRule(match func(*storage.Profile) bool) {
	c := &e.co
	e.mu.Lock()
	filters := c.want != nil && c.want.mode() == ModeFilters && c.pauseEnd == 0
	idle := (filters || c.want == nil && (e.m.f.phase == phaseIdle || e.m.f.phase == phaseFailed || c.rule != "")) &&
		(c.op == "" || filters && c.was && !c.asked) && e.jobs.next == nil && !e.m.frozen && !e.jobs.quiet && e.jn() != nil
	n := e.m.network
	var found []*storage.Profile
	for _, p := range e.m.profiles {
		if match(p) && !(p.AutoConnect.OnlyOnAcPower && n.OnBattery != nil && *n.OnBattery) && !(filters && p.RoutingMode == profileFilters) {
			found = append(found, p)
		}
	}
	e.mu.Unlock()
	if !idle {
		return
	}
	if filters { // of somebody who is still there, they stay
		found = slices.DeleteFunc(found, func(p *storage.Profile) bool {
			return e.control(agentapi.Caller{UID: p.Owner, Root: p.Owner == ""}) != nil
		})
	}
	if len(found) == 0 {
		return
	}
	// Nobody is there who could choose. The one that stays closed when it does not
	// work goes first.
	last := func(p *storage.Profile) int {
		if (target{profile: p.Profile}).strict() {
			return 0
		}
		return 1
	}
	slices.SortFunc(found, func(a, b *storage.Profile) int {
		return cmp.Or(cmp.Compare(last(a), last(b)), a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ProfileID, b.ProfileID))
	})
	p := found[0]
	t, err := e.aim(p, "", false)
	t.by = orElse(p.Owner, byAdmin)
	if err != nil && t.strict() {
		e.refused(t, err.Code)
		return
	}
	why := ""
	if err != nil {
		why = err.Code
	} else if e.portal() && !t.strict() {
		// The sign-in page of the network has to open first. In strict mode the
		// person chose to stay blocked instead.
		why = ReasonPortal
	}
	if why != "" {
		if !filters { // they stay as they are
			e.idle(&failure{reason: why})
		}
		return
	}
	op := e.startOp("connect")
	e.request(t)
	e.bring(op.OperationID, t, false)()
}

// byItself closes everything before a strict profile tries to connect without
// anybody having asked. Nobody is there who would see that it does not work, so
// it ends closed and not open, and nothing gets out while it tries.
func (e *Engine) byItself(op string, t target) {
	e.co.was = true
	e.update(func(m *model) { m.f.phase, m.f.mode = phaseConnecting, t.mode() })
	_ = e.intend(op, t) // the attempt says it when this does not work
	e.secure(t, true)
}

// refused is the same when something is missing and no attempt can begin.
func (e *Engine) refused(t target, reason string) {
	c := &e.co
	if c.rule == t.profile.ProfileID && e.reason() == reason {
		return // nothing has changed since the last time
	}
	op := e.startOp("connect").OperationID
	e.replaceOp(op)
	e.request(t)
	c.want, c.cur, c.back = nil, nil, nil // filters at most, and they stop nothing
	e.byItself(op, t)
	c.rule = t.profile.ProfileID
	e.stay(t, false, reason, func() {})
	e.settle()
	e.settled("error", reason)
}

// retryRule tries again what a rule wanted and could not begin.
func (e *Engine) retryRule() {
	if id := e.co.rule; id != "" {
		e.startRule(func(p *storage.Profile) bool { return p.ProfileID == id })
	}
}

const confirmTime = 60 * time.Second
