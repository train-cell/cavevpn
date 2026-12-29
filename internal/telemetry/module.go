package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/speed"
)

// Options are the parts of the agent that telemetry reads. Every one of them
// may be missing; the values that need it are then "not measured".
type Options struct {
	Counters agentapi.CounterSource
	// ClearAudit empties the list of administrative changes, which the engine
	// owns.
	ClearAudit func(context.Context) error
	// ForgetSpeed removes the results of speed tests from the memory of the
	// engine. The ones in the file are removed with the file.
	ForgetSpeed func()
	// Began is the reading that the engine took when the present tunnel came
	// into use, with the time of Host.Mono. It is false when there is none.
	Began func() (agentapi.Counters, bool)
	// FilterAge is the age of the oldest filter list in use.
	FilterAge func() (time.Duration, bool)
	Status    func() contracts.ServiceStatus
}

// Module answers metrics.*, history.* and diagnostics.*.
//
// Nothing here can stop or delay a connection: the engine hands over events
// without waiting, readings have a deadline, and a fault inside switches
// telemetry off instead of ending the agent.
type Module struct {
	options Options
	host    agentapi.Host
	events  chan func()
	wake    chan struct{}
	broken  atomic.Bool
	reading atomic.Bool
	cancel  context.CancelFunc
	done    chan struct{}
	fresh   bool // only for run: a tunnel is new, so a reading is due now

	mu       sync.Mutex
	recorder *recorder
	previews previews

	// disk guards the file, so that slow storage never holds up a summary of
	// the current session or an event.
	disk    sync.Mutex
	store   *store
	limit   int64
	trouble bool      // the last attempt to use the file failed
	expired time.Time // when old rows were last removed
}

var (
	_ agentapi.Module   = (*Module)(nil)
	_ agentapi.Observer = (*Module)(nil)
	_ agentapi.Waker    = (*Module)(nil)
)

// New prepares the module. It touches nothing before Start.
func New(options Options) *Module {
	return &Module{
		options: options, limit: quota, recorder: newRecorder(),
		events: make(chan func(), 256), wake: make(chan struct{}, 1),
	}
}

// Name implements agentapi.Module.
func (m *Module) Name() string { return "telemetry" }

// Start implements agentapi.Module. It never fails: a connection matters more
// than its numbers.
func (m *Module) Start(ctx context.Context, host agentapi.Host) error {
	m.host = host
	ctx, m.cancel = context.WithCancel(ctx)
	m.done = make(chan struct{})
	snapshot := host.Snapshot()
	m.safely(func() {
		m.followHistory()
		m.locked(func() { m.recorder.observe(&snapshot, m.now()) })
		// The agent may have been off for weeks. What expired meanwhile goes
		// before anybody can ask for it.
		m.flush(ctx, false)
	})
	go func() {
		defer close(m.done)
		m.run(ctx)
	}()
	return nil
}

// Stop implements agentapi.Module. It keeps what was measured so far.
func (m *Module) Stop() error {
	if m.cancel == nil {
		return nil
	}
	m.cancel()
	<-m.done
	m.safely(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		m.flush(ctx, true)
	})
	m.disk.Lock()
	defer m.disk.Unlock()
	if m.store != nil {
		m.store.close()
		m.store = nil
	}
	return nil
}

// Wake implements agentapi.Waker. It takes a reading soon, so that the numbers
// in a window that just appeared are not half a minute old.
func (m *Module) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Module) now() moment { return moment{m.host.Mono(), m.host.Now()} }

func (m *Module) locked(f func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f()
}

// safely keeps a fault in telemetry away from the agent, which holds the
// connection.
func (m *Module) safely(f func()) {
	if m.broken.Load() {
		return
	}
	defer func() {
		if recover() != nil {
			m.broken.Store(true)
		}
	}()
	f()
}

func (m *Module) later(f func()) {
	select {
	case m.events <- f:
	default:
		// A lost number is better than an engine that waits.
	}
}

// Observe implements agentapi.Observer.
func (m *Module) Observe(event string, data any) {
	switch event {
	case "connection.state":
		if s, ok := asObject[contracts.Snapshot](data); ok {
			now := m.now()
			m.later(func() {
				fresh := false
				m.locked(func() {
					fresh = newTunnel(m.recorder.snapshot, &s)
					m.recorder.observe(&s, now)
				})
				m.fresh = m.fresh || fresh
			})
		}
	case "operation.progress":
		if op, ok := asObject[contracts.Operation](data); ok && op.Result != "pending" {
			now := m.now()
			m.later(func() { m.locked(func() { m.recorder.finish(&op, now) }) })
		}
	case "policy.settled":
		if p, ok := asObject[contracts.PolicySettledEvent](data); ok && p.Outcome == "rolled-back" {
			now := m.now()
			m.later(func() { m.locked(func() { m.recorder.rolledBack(now) }) })
		}
	case "preferences.changed":
		m.later(m.followHistory)
	}
}

// newTunnel reports whether counters start over with this state.
func newTunnel(old, s *contracts.Snapshot) bool {
	exit := func(s *contracts.Snapshot) string {
		if s.ActiveExitID == nil {
			return ""
		}
		return *s.ActiveExitID
	}
	return active(s.State) && (old == nil || !active(old.State) || exit(old) != exit(s))
}

// ObserveProbe implements agentapi.Observer.
func (m *Module) ObserveProbe(p agentapi.Probe) {
	now := m.now()
	m.later(func() { m.locked(func() { m.recorder.probe(p, now) }) })
}

func (m *Module) watched() bool {
	a, ok := m.host.(agentapi.Attention)
	return !ok || a.Watched()
}

// run waits for events and readings. While nothing is connected no timer runs,
// apart from one an hour that lets old history expire.
func (m *Module) run(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	next := time.Duration(-1) // due time of the next reading, or none
	for {
		running := false
		m.locked(func() { running = m.recorder.session != nil })
		pause := time.Hour
		if running && !m.broken.Load() {
			every := slow
			if m.watched() {
				every = fast
			}
			now := m.host.Mono()
			if next < 0 || next > now+every {
				next = now
			}
			pause = max(0, next-now)
		} else {
			next = -1
		}
		timer.Reset(pause)
		select {
		case <-ctx.Done():
			return
		case f := <-m.events:
			m.safely(f)
			if m.fresh {
				m.fresh, next = false, -1 // what the next readings are compared with
			}
		case <-m.wake:
			next = -1
		case <-timer.C:
			if running {
				every := slow
				if m.watched() {
					every = fast
				}
				next = m.host.Mono() + every
				m.safely(func() { m.sample(ctx) })
			}
			m.safely(func() { m.flush(ctx, false) })
		}
	}
}

// sample takes one reading and tells the window about it.
func (m *Module) sample(ctx context.Context) {
	counters := m.read(ctx)
	var age *time.Duration
	if m.options.FilterAge != nil {
		if d, ok := m.options.FilterAge(); ok {
			age = &d
		}
	}
	var began *agentapi.Counters
	if m.options.Began != nil {
		if c, ok := m.options.Began(); ok {
			began = &c
		}
	}
	use, watched, now := ownUse(), m.watched(), m.now()
	tick := contracts.MetricsTickEvent{At: stamp(now.wall)}
	running := false
	m.locked(func() {
		m.recorder.began = began
		m.recorder.sample(counters, use, age, now, watched)
		if s := m.recorder.session; s != nil && s.class == "vpn" {
			running = true
			if s.moved {
				tick.RxBytes, tick.TxBytes = ptr(int64(s.rx)), ptr(int64(s.tx))
			}
			if s.age != nil {
				tick.HandshakeAgeSeconds = ptr(tidy(*s.age))
			}
		}
	})
	if running && watched {
		m.host.Publish("metrics.tick", tick)
	}
}

// read asks for the counters and gives up after two seconds, also when the
// source ignores its deadline. It never asks twice at once.
func (m *Module) read(ctx context.Context) *agentapi.Counters {
	if m.options.Counters == nil || !m.reading.CompareAndSwap(false, true) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	answer := make(chan *agentapi.Counters, 1)
	go func() {
		defer m.reading.Store(false)
		defer func() {
			if recover() != nil {
				answer <- nil
			}
		}()
		c, err := m.options.Counters.ReadCounters(ctx)
		if err != nil {
			answer <- nil
			return
		}
		answer <- &c
	}()
	select {
	case c := <-answer:
		return c
	case <-ctx.Done():
		return nil
	}
}

// followHistory applies the preference. Stopping and deleting are separate
// choices: off means that nothing more is written, while the stored points
// stay readable until they expire or the person deletes them.
func (m *Module) followHistory() {
	on, now := m.host.Preferences().HistoryEnabled, m.now()
	m.locked(func() { m.recorder.setHistory(on, now) })
}

func (m *Module) erase() error {
	if m.store != nil {
		err := m.store.erase()
		m.store = nil
		return err
	}
	return eraseHistory(m.host.DataDir())
}

// flush writes finished minutes, or all of them at the end, and lets old rows
// expire. The latter goes on while history is off.
func (m *Module) flush(ctx context.Context, everything bool) {
	// Locked before any row leaves memory. A summary would otherwise miss the
	// minutes that are on their way to the file.
	m.disk.Lock()
	defer m.disk.Unlock()
	now := m.host.Now()
	var rows []*row
	// Asked again here: the switch may have moved a moment ago.
	if m.host.Preferences().HistoryEnabled {
		m.locked(func() { rows = m.recorder.finished(now, everything) })
	}
	if since := now.Sub(m.expired); len(rows) == 0 && since >= 0 && since < time.Hour {
		return
	}
	if m.store == nil {
		open := openStore
		if len(rows) == 0 {
			open = existing
		}
		var err error
		if m.store, err = open(m.host.DataDir(), m.limit); err != nil || m.store == nil {
			m.trouble = err != nil
			m.locked(func() { m.recorder.putBack(rows) })
			return
		}
	}
	// A stop in the middle of a write must not lose the minute.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	m.trouble = m.store.write(ctx, rows, now) != nil
	if m.trouble {
		m.locked(func() { m.recorder.putBack(rows) })
		return
	}
	m.expired = now
}

// Handlers implements agentapi.Module.
func (m *Module) Handlers() map[string]agentapi.Handler {
	return map[string]agentapi.Handler{
		"metrics.summary": handle(m, func(ctx context.Context, q contracts.MetricsSummaryRequest) (any, *agentapi.Error) {
			switch q.Window {
			case "session", "24h", "7d":
				return m.summary(ctx, q.Window), nil
			}
			return nil, agentapi.Fail("INVALID_REQUEST")
		}),
		"history.clear": handle(m, func(ctx context.Context, q contracts.HistoryClearRequest) (any, *agentapi.Error) {
			return m.clear(ctx, q.Scope)
		}),
		"diagnostics.preview": handle(m, func(_ context.Context, q contracts.DiagnosticsPreviewRequest) (any, *agentapi.Error) {
			return m.preview(q.IncludeRecentCodes != nil && *q.IncludeRecentCodes, m.now()), nil
		}),
		"diagnostics.save": handle(m, func(_ context.Context, q contracts.DiagnosticsSaveRequest) (any, *agentapi.Error) {
			out, err := m.saved(q.PreviewID, m.now())
			if err != nil {
				return nil, err
			}
			return out, nil
		}),
	}
}

func handle[Q any](m *Module, f func(context.Context, Q) (any, *agentapi.Error)) agentapi.Handler {
	return func(ctx context.Context, c agentapi.Call) (out any, fail *agentapi.Error) {
		var q Q
		if err := json.Unmarshal(c.Payload, &q); err != nil {
			return nil, agentapi.Fail("INVALID_REQUEST")
		}
		out, fail = nil, agentapi.Fail("INTERNAL")
		m.safely(func() { out, fail = f(ctx, q) })
		return out, fail
	}
}

func (m *Module) summary(ctx context.Context, window string) contracts.MetricSummary {
	history := m.host.Preferences().HistoryEnabled
	now := m.now()
	out := contracts.MetricSummary{Window: window, HistoryEnabled: history}
	if window == "session" {
		m.locked(func() { m.recorder.sessionChart().fill(&out) })
		m.Wake()
	} else {
		m.stored(ctx, window, history, now).fill(&out)
	}
	m.locked(func() {
		r := m.recorder
		if r.session != nil {
			out.SessionStartedAt = ptr(stamp(r.session.started.wall))
			out.Events = eventsOf(r.session.events)
		}
		if !r.lastSample.IsZero() {
			out.LastSampleAt = ptr(stamp(r.lastSample))
		}
	})
	if out.Events == nil {
		out.Events = []contracts.MetricSummaryEventsItem{}
	}
	return out
}

// stored builds the longer windows from the file and the minutes that are not
// in it yet.
func (m *Module) stored(ctx context.Context, window string, on bool, now moment) chart {
	width, shown, keep := int64(60), int64(300), keepMinute
	if window == "7d" {
		width, shown, keep = 3600, 3600, keepHour
	}
	c := chart{width: shown, when: utc}
	m.disk.Lock()
	defer m.disk.Unlock()
	if m.store == nil {
		// Only an existing file is opened here; reading creates none.
		if s, err := existing(m.host.DataDir(), m.limit); err == nil {
			m.store = s
		} else {
			m.trouble = true
		}
	}
	var rows []*row
	if m.store != nil {
		var err error
		if rows, err = m.store.read(ctx, width, now.wall.Add(-keep), now.wall); err != nil {
			m.trouble = true
			rows = nil
		}
	}
	m.locked(func() {
		if t := m.recorder.history; t != nil {
			for _, r := range t.rows {
				waiting := newRow(r.start)
				waiting.absorb(r)
				rows = append(rows, waiting)
			}
		}
	})
	c.rows = regroup(rows, shown)
	switch {
	case len(c.rows) > 0:
	case m.trouble:
		c.why = HistoryMissing
	case !on:
		c.why = HistoryOff
	}
	return c
}

// KeepSpeed stores results of speed tests while history is on. The engine
// encrypts them: they name a server, and nothing in this file names anything.
// rows is asked while the file is locked, so what was deleted a moment ago is
// not written again.
func (m *Module) KeepSpeed(ctx context.Context, rows func() []speed.Kept) (err error) {
	err = errNoHistory
	m.safely(func() {
		m.disk.Lock()
		defer m.disk.Unlock()
		if !m.host.Preferences().HistoryEnabled {
			return
		}
		if m.store == nil {
			if m.store, err = openStore(m.host.DataDir(), m.limit); err != nil {
				m.trouble = true
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		err = m.store.writeSpeed(ctx, rows())
	})
	return err
}

// Speed reads the results that have not expired. It creates no file.
func (m *Module) Speed(ctx context.Context) (rows []speed.Kept, err error) {
	err = errNoHistory
	m.safely(func() {
		m.disk.Lock()
		defer m.disk.Unlock()
		if m.store == nil {
			if m.store, err = existing(m.host.DataDir(), m.limit); err != nil || m.store == nil {
				return
			}
		}
		rows, err = m.store.readSpeed(ctx, m.host.Now())
	})
	return rows, err
}

var errNoHistory = errors.New("there is no history")

// clear deletes and nothing else. A history that is on goes on afterwards.
func (m *Module) clear(ctx context.Context, scope string) (any, *agentapi.Error) {
	out := contracts.HistoryClearResponse{Cleared: []string{}}
	if scope != "metrics" && scope != "audit" && scope != "all" {
		return nil, agentapi.Fail("INVALID_REQUEST")
	}
	var errs []error
	if scope != "audit" {
		m.disk.Lock()
		now := m.now()
		m.locked(func() { m.recorder.startOver(now) })
		if m.options.ForgetSpeed != nil {
			m.options.ForgetSpeed()
		}
		err := m.erase()
		m.trouble = err != nil
		m.disk.Unlock()
		if errs = append(errs, err); err == nil {
			out.Cleared = append(out.Cleared, "metrics")
		}
	}
	if scope != "metrics" {
		err := errors.New("no audit log")
		if m.options.ClearAudit != nil {
			err = m.options.ClearAudit(ctx)
		}
		if errs = append(errs, err); err == nil {
			out.Cleared = append(out.Cleared, "audit")
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, &agentapi.Error{
			Code: "INTERNAL", Params: map[string]any{"cleared": out.Cleared}, Retryable: true, Cause: err,
		}
	}
	return out, nil
}
