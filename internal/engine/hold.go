package engine

import (
	"context"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// shut is the guard that keeps applications from going anywhere while a
// connection is not proven. Our own questions still get through where the system
// can tell them apart. Where it cannot, everything stops.
func shut(l *link) platform.Plan {
	plan := l.plan
	if l.canHold {
		plan.Hold = true
		return plan
	}
	plan.Tunnel, plan.DNS = nil, platform.DNS{}
	return plan
}

// closes reports whether a guard lets no application out.
func closes(p platform.Plan) bool {
	return p.Hold || p.Strict && p.Tunnel == nil && !p.DNS.Manage
}

// mustStop decides who waits when a connection is lost or an attempt fails. A
// strict profile always does. In manual mode a tunnel that still works for some
// things stays open for them, but one that carries nothing is closed: nobody
// loses anything by that, and nothing slips through half checked when it comes
// back.
func (e *Engine) mustStop(l *link, f *failure) bool {
	if l == nil || l.mode() == ModeFilters {
		return false
	}
	return l.strict() || l.needsIP() || e.co.was && l.canHold && (f.reason == ReasonTunnel || f.reason == ReasonRoute)
}

// stop holds applications back until a connection is proven again. Neither a
// newer request nor another network is a reason to leave them a way out until
// then, so nothing interrupts it. What it returns shows the guard. The caller
// shows that together with the reason, because half of it would be read as a
// connection that works.
func (e *Engine) stop(l *link) (show func(m *model)) {
	c := &e.co
	if c.theirs {
		return func(*model) {}
	}
	c.last = l
	plan := shut(l)
	e.fasten(plan)
	ctx, cancel := context.WithTimeout(e.ctx, probeLimit)
	defer cancel()
	b, ok := e.askBlock(ctx, plan)
	e.planChecks()
	if !ok || !c.shut {
		c.nextCheck = e.mono() + time.Second // looks again, and mends what did not work
	}
	return func(m *model) { m.f.set(CheckBlock, b) }
}

// askBlock looks at the guard alone. ok is false when no answer came in time.
func (e *Engine) askBlock(ctx context.Context, plan platform.Plan) (p proof, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, blockLimit)
	defer cancel()
	v, _ := e.verify(ctx, plan)
	return e.blockProof(plan, v.Block), v.Block.Status != ""
}

// blockProof is what a look at the guard proves. The system can only say that
// the guard is the one it was given last. Whether that one holds applications
// back is known here.
func (e *Engine) blockProof(plan platform.Plan, b platform.Finding) proof {
	return proof{status: orElse(b.Status, unknown), detail: b.ReasonCode, shut: e.co.shut && closes(plan), wall: e.now(), at: e.mono(), ttl: localTTL}
}
