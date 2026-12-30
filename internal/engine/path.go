package engine

import (
	"bytes"
	"context"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// The owner of a home gateway can send a computer another way while it is
// connected. The tunnel then still carries packets, but it is not what the
// person chose, so only a new answer of the gateway module counts.

func viaGateway(mode string) bool { return mode == ModeHome || mode == ModeHomeExit }

// pathInQuestion may be called at any time, also from inside a question to the
// module, so it only writes down what is to be done.
func (e *Engine) pathInQuestion() {
	e.mu.Lock()
	if e.m.f.phase == phaseActive && viaGateway(e.m.f.mode) || e.m.f.phase == phaseConnecting || e.m.f.phase == phaseChecking {
		e.m.f.asking = true
		e.refresh()
	}
	e.mu.Unlock()
	e.later(e.askPath)
}

// An answer that did not come is asked for again, and not for ever.
const (
	pathTries = 5
	pathGap   = 2 * time.Second
)

func (e *Engine) askPath() {
	c := &e.co
	l := c.cur
	if l == nil || !viaGateway(l.mode()) {
		e.update(func(m *model) { m.f.asking = false })
		// An attempt asks by itself. One that was given up is worth another try.
		if l == nil && c.want != nil && viaGateway(c.want.mode()) && c.op == "" && c.pauseEnd == 0 && !e.frozen() {
			e.again()
		}
		return
	}
	ctx, done := e.begin(true)
	links, f := e.links(ctx, l.target)
	stopped := interrupted(ctx) || f != nil && f.interrupted
	done()
	switch {
	case stopped:
		e.later(e.askPath) // still in question
	case f != nil && f.retry() && c.pathTries < pathTries:
		c.pathTries++
		time.AfterFunc(pathGap, func() { e.later(e.askPath) })
	case f != nil:
		c.pathTries = 0
		e.refusedPath(l, f)
	case !slices.ContainsFunc(links, func(n *link) bool { return sameWay(n.plan, l.plan) }):
		c.pathTries = 0
		e.lost(l, &failure{reason: ReasonPath}, nil)
		e.update(func(m *model) { m.f.asking = false })
	default:
		c.pathTries = 0
		l.expect, l.filters = links[0].expect, links[0].filters
		e.update(func(m *model) { m.f.asking, m.gatewayFilters = false, l.filters })
		e.recheck(ReasonPath, true)
	}
}

func sameWay(a, b platform.Plan) bool {
	x, y := a.Tunnel, b.Tunnel
	return x != nil && y != nil && x.Endpoint == y.Endpoint && bytes.Equal(x.PublicKey, y.PublicKey) && bytes.Equal(x.PrivateKey, y.PrivateKey) &&
		bytes.Equal(x.PresharedKey, y.PresharedKey) && slices.Equal(x.Addresses, y.Addresses) && slices.Equal(x.AllowedIPs, y.AllowedIPs) &&
		slices.Equal(a.DNS.Servers, b.DNS.Servers)
}

// refusedPath ends a tunnel that still works but no longer leads where it
// should. Nobody chose to go on without one, so everything is closed, in every
// profile, until the person decides or the gateway speaks up again.
func (e *Engine) refusedPath(l *link, f *failure) {
	c := &e.co
	ctx, done := e.begin(false)
	defer done()
	plan, bare := l.plan, l.plan
	bare.Tunnel, bare.DNS = nil, platform.DNS{}
	if l.canHold && !l.strict() {
		plan.Hold = true // the tunnel stays, and only the agent may use it
	} else {
		plan, plan.Strict = bare, true
	}
	c.cur, c.was, c.retryAt, c.tries, c.made = nil, true, 0, 0, false
	// The gateway has decided, or it could not be asked, which can pass.
	c.refused = !f.retry() && f.reason != "SECRET_STORE_LOCKED"
	err := e.protect(ctx, c.op, plan)
	if err != nil && !plan.Hold && !l.strict() {
		// Not every system can do that. The guard of the connection lets everybody
		// into the tunnel and nowhere else, and the tunnel goes.
		plan = l.plan
		err = e.protect(ctx, c.op, plan)
	}
	if err == nil && !plan.Hold {
		err = e.system(ctx, func(ctx context.Context) error { return e.o.Adapter.Activate(ctx, bare, e.recorder(c.op)) })
	}
	_ = e.proveBlock(ctx, l, plan)
	e.update(func(m *model) { m.f.phase, m.f.reason, m.f.asking = phaseBlocked, f.exact(), false })
	e.planChecks()
	if err != nil {
		c.nextCheck = e.mono() + time.Second
	}
}
