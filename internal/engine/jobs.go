package engine

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/platform"
)

// Why work was interrupted.
var (
	errSuperseded = errors.New("something newer was asked for")
	errMoved      = errors.New("the network changed")
	errRules      = errors.New("an exception was taken back")
	errLimit      = errors.New("it took too long")
)

// job is something a person asked for. There is room for one that waits,
// because only the latest request counts.
type job struct {
	op  string
	gen uint64
	run func()
}

// jobs is how the rest of the engine reaches the coordinator. Engine.mu guards
// the fields.
type jobs struct {
	generation uint64
	next       *job
	stop       context.CancelCauseFunc // ends the running work
	roams      bool                    // the running work starts over on another network
	events     []platform.Event
	moved      bool     // one of events is a different network
	todo       []func() // small things that do not interrupt anything
	wake       chan struct{}
	request    request                       // the latest connection asked for
	quiet      bool                          // the person disconnected, so no rule connects again
	arrivals   []string                      // people whose app opened
	background map[string]context.CancelFunc // operations beside the coordinator
}

func (j *jobs) init() {
	j.wake = make(chan struct{}, 1)
	j.background = map[string]context.CancelFunc{}
}

func (j *jobs) poke() {
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

// submit hands work to the coordinator and interrupts what it does now. The
// caller holds mu.
func (e *Engine) submit(j *job) {
	if old := e.jobs.next; old != nil {
		e.endLocked(old.op, "cancelled", "")
	}
	e.jobs.next = j
	e.m.generation = max(e.m.generation+1, j.gen)
	e.jobs.generation = max(e.jobs.generation, e.m.generation)
	if e.jobs.stop != nil {
		e.jobs.stop(errSuperseded)
	}
	e.jobs.poke()
}

// endLocked finishes an operation for a caller that holds mu.
func (e *Engine) endLocked(id, result, reason string) {
	o, ok := e.m.ops[id]
	if !ok || o.Result != "pending" {
		return
	}
	endOp(&o, result, reason, e.now())
	e.m.putOp(o)
	e.tellOp(nil, o)
	e.bg(func() { e.keepOp(o) })
}

func endOp(o *contracts.Operation, result, reason string, now time.Time) {
	o.Result, o.ReasonCode, o.FinishedAt = result, opt(reason), ptr(stamp(now))
	o.Stage = map[string]string{"ok": "done", "error": "failed", "cancelled": "cancelled"}[result]
}

// later lets the coordinator do something as soon as it has time.
func (e *Engine) later(f func()) {
	e.mu.Lock()
	e.jobs.todo = append(e.jobs.todo, f)
	e.mu.Unlock()
	e.jobs.poke()
}

// atOnce is later for what must not wait until an attempt or a check has ended.
// That work starts over afterwards.
func (e *Engine) atOnce(f func()) {
	e.mu.Lock()
	e.jobs.todo = append(e.jobs.todo, f)
	if e.jobs.stop != nil && e.jobs.roams {
		e.m.generation++
		e.jobs.stop(errRules)
	}
	e.mu.Unlock()
	e.jobs.poke()
}

func (e *Engine) takeTodo() []func() {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := e.jobs.todo
	e.jobs.todo = nil
	return t
}

func (e *Engine) take() *job {
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.jobs.next
	e.jobs.next = nil
	return j
}

// begin starts a piece of work that a newer request may interrupt. When one is
// waiting already, the work ends before it does anything.
func (e *Engine) begin(roams bool) (context.Context, func()) {
	ctx, stop := context.WithCancelCause(e.ctx)
	e.mu.Lock()
	if e.jobs.next != nil {
		stop(errSuperseded)
	}
	e.jobs.stop, e.jobs.roams = stop, roams
	e.mu.Unlock()
	return ctx, func() {
		e.mu.Lock()
		e.jobs.stop, e.jobs.roams = nil, false
		e.mu.Unlock()
		stop(nil)
	}
}

// interrupted reports whether ctx ended because of something newer. Then the
// caller leaves everything as it is: whatever comes next knows what it needs.
func interrupted(ctx context.Context) bool {
	return ctx.Err() != nil && !errors.Is(context.Cause(ctx), errLimit)
}

// observe keeps what the system reports until the coordinator has time. Events
// of one kind merge, so a burst cannot pile up.
func (e *Engine) observe() {
	for e.ctx.Err() == nil {
		in, err := e.o.Adapter.Observe(e.ctx)
		if err == nil {
			for ev := range in {
				e.noted(ev)
			}
		}
		select {
		case <-e.ctx.Done():
		case <-time.After(5 * time.Second): // the source broke; try again
		}
	}
}

const keptNetworks = 32

func (e *Engine) noted(ev platform.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	moved := false
	// The first event only says where we are.
	known, before := e.m.networkKnown, e.m.network.ID
	if old := e.m.network; ev.Network.CaptivePortal == nil && old.CaptivePortal != nil && *old.CaptivePortal &&
		ev.Network.ID == old.ID && (e.m.f.phase == phaseBlocked || e.m.f.phase == phaseConnecting) {
		// The system asks a server to find out, and nothing gets out now. That it
		// does not know any more does not mean that somebody signed in.
		ev.Network.CaptivePortal = old.CaptivePortal
	}
	e.m.networkKnown = known || ev.Kind == platform.EventNetworkChanged
	if n := ev.Network; n.ID != "" {
		moved = ev.Kind == platform.EventNetworkChanged && known && n.ID != e.m.network.ID
		e.m.network = n
		e.m.networks = slices.DeleteFunc(e.m.networks, func(o platform.NetworkInfo) bool { return o.ID == n.ID })
		e.m.networks = append(e.m.networks, n)
		if len(e.m.networks) > keptNetworks {
			e.m.networks = e.m.networks[1:]
		}
	} else if ev.Kind == platform.EventNetworkChanged {
		// No network at all, or one that has not told who it is. Two of those are
		// different ones when at least their names differ.
		old := e.m.network
		moved = known && (old.ID != "" || old.Kind != n.Kind || old.Label != n.Label)
		e.m.network = n
	}
	if e.m.network.ID != before { // some rules belong to one network only
		e.publish(nil, "networks.changed", nil)
	}
	if moved || ev.Kind == platform.EventSuspend {
		e.m.moves++
	}
	e.jobs.moved = e.jobs.moved || moved
	e.jobs.events = slices.DeleteFunc(e.jobs.events, func(o platform.Event) bool { return o.Kind == ev.Kind })
	e.jobs.events = append(e.jobs.events, ev)
	if e.jobs.stop != nil && e.jobs.roams && (moved || ev.Kind == platform.EventSuspend) {
		e.m.generation++
		e.jobs.stop(errMoved)
	}
	e.jobs.poke()
}

func (e *Engine) takeEvents() (evs []platform.Event, moved bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	evs, moved = e.jobs.events, e.jobs.moved
	e.jobs.events, e.jobs.moved = nil, false
	return evs, moved
}

// limit is a time limit that stands still while the system waits for a person.
type limit struct {
	parent *limit
	mu     sync.Mutex
	timer  *time.Timer
	left   time.Duration
	since  time.Time
	holds  int
	over   bool
}

func withLimit(ctx context.Context, parent *limit, d time.Duration) (context.Context, *limit, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	l := &limit{parent: parent, left: d, since: time.Now()}
	l.timer = time.AfterFunc(d, func() { cancel(errLimit) })
	return ctx, l, func() {
		l.mu.Lock()
		l.over = true
		l.timer.Stop()
		l.mu.Unlock()
		cancel(nil)
	}
}

func (l *limit) hold(open bool) {
	if l == nil {
		return
	}
	l.parent.hold(open)
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.over:
	case open:
		if l.holds++; l.holds == 1 && l.timer.Stop() {
			l.left -= time.Since(l.since)
		}
	case l.holds > 0:
		if l.holds--; l.holds == 0 {
			l.since = time.Now()
			l.timer.Reset(l.left)
		}
	}
}

// system makes one call to the adapter at a time. A call that does not come
// back keeps its place, so nothing newer runs into it, and nothing that was
// still waiting starts after its time is over.
func (e *Engine) system(ctx context.Context, f func(ctx context.Context) error) error {
	select {
	case e.co.busy <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	if ctx.Err() != nil {
		<-e.co.busy
		return context.Cause(ctx)
	}
	done := make(chan error, 1)
	go func() {
		defer func() { <-e.co.busy }()
		defer crash.Report()
		done <- f(ctx)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	// It was asked to stop. Give it a moment to do that in an orderly way.
	select {
	case <-done:
	case <-time.After(graceful):
	}
	return context.Cause(ctx)
}

// ask is system for a call with an answer. An answer that comes after the
// caller stopped waiting goes nowhere.
func ask[T any](ctx context.Context, e *Engine, f func(ctx context.Context) (T, error)) (T, error) {
	got := make(chan T, 1)
	err := e.system(ctx, func(ctx context.Context) error {
		v, err := f(ctx)
		got <- v
		return err
	})
	select {
	case v := <-got:
		return v, err
	default:
		var none T
		return none, err
	}
}

const graceful = 2 * time.Second
