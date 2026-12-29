package engine

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/speed"
)

const (
	speedLook   = 100 * time.Millisecond // how often the way is looked at during a test
	speedKept   = 7 * 24 * time.Hour     // like the hours of the history
	speedWays   = 32                     // results for one account
	speedBeside = 2_000_000              // after so many bytes it is looked whether the tunnel carries them
	counterTime = 2 * time.Second
)

// SpeedArchive keeps results together with the history, so that both expire and
// are deleted together. rows is asked while nobody can delete anything: a result
// that somebody just deleted must not come back.
type SpeedArchive interface {
	KeepSpeed(ctx context.Context, rows func() []speed.Kept) error
	Speed(ctx context.Context) ([]speed.Kept, error)
}

// speedTests is the running test and the last result of every way. A result
// belongs to the account that asked. It names a server, and somebody else has no
// business with that.
type speedTests struct {
	// under mu of the engine
	owner   string
	running *contracts.SpeedProgress
	unasked bool                     // it was stopped before it began
	results map[string][]speedResult // by account, newest first
	loaded  bool

	loading sync.Mutex
}

type speedResult struct {
	contracts.SpeedResult
	stored bool // history was on when it was measured
}

// sealedSpeed is what one row of the archive holds.
type sealedSpeed struct {
	Owner  string                `json:"owner"`
	Result contracts.SpeedResult `json:"result"`
}

// way is how the traffic of applications leaves the computer. A number counts
// only when this was the same from the first to the last byte.
type way struct {
	tunnel              bool
	mode, exit, profile string
	network             string
	generation          uint64
	moves               uint64
	phase               phase
}

// wayOut is the way at this moment, or false while there is none that can be
// named. The caller holds mu.
func (m *model) wayOut() (way, bool) {
	w := way{network: m.network.ID, generation: m.generation, moves: m.moves, phase: m.f.phase}
	switch {
	case m.f.phase == phaseIdle || m.f.phase == phasePaused || m.f.phase == phaseActive && m.f.mode == ModeFilters:
		return w, true
	case m.f.phase == phaseActive:
		w.tunnel, w.mode, w.exit, w.profile = true, m.f.mode, m.activeExit, m.activeProfile
		return w, true
	}
	return w, false
}

func (e *Engine) speedRun(c *call) (*change, *agentapi.Error) {
	state := e.current().snap.State
	e.mu.Lock()
	defer e.mu.Unlock()
	server := e.m.own[c.who.UID].Speed
	w, ok := e.m.wayOut()
	switch {
	case server == nil:
		return nil, because("CONFLICT", "SPEED_NO_SERVER")
	case state == StateBlocked || state == StateError:
		return nil, because("CONFLICT", "SPEED_NOT_NOW")
	case !ok || state == StateChecking || e.speed.running != nil:
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	}
	e.jobs.generation++
	op := contracts.Operation{OperationID: randomID("op"), Type: "speed-test", Stage: "PREFLIGHT", Generation: int64(e.jobs.generation), StartedAt: stamp(e.now()), Result: "pending"}
	uid, id, s := c.who.UID, op.OperationID, speed.Server{Kind: server.Kind, URL: server.URL, Far: !w.tunnel}
	end := func() { e.speed.running, e.speed.owner, e.speed.unasked = nil, "", false }
	// Taken here, so that a second request finds it running.
	e.speed.running, e.speed.owner = &contracts.SpeedProgress{OperationID: id, Phase: speed.Latency}, uid
	return &change{op: &op, private: true,
		undo: func() { e.mu.Lock(); defer e.mu.Unlock(); end() },
		after: func() {
			e.background(id, func(ctx context.Context) string {
				e.mu.Lock()
				if e.speed.unasked {
					e.jobs.background[id]()
				}
				e.tellSpeed(uid, e.speed.running, nil)
				e.mu.Unlock()
				r, reason := e.measureSpeed(ctx, uid, id, s, w)
				if r != nil {
					e.keepSpeed(uid, *r)
				}
				e.mu.Lock()
				end()
				e.tellSpeed(uid, nil, r)
				e.mu.Unlock()
				return reason
			})
		}}, nil
}

// tellSpeed tells the one account that may know. The caller holds mu.
func (e *Engine) tellSpeed(uid string, running *contracts.SpeedProgress, r *contracts.SpeedResult) {
	ev := contracts.SpeedChangedEvent{Running: running, Result: r}
	e.publish(nil, "speed.changed", personal(func(to string) any {
		if to != uid {
			return nil
		}
		return ev
	}))
}

var (
	errWayChanged = errors.New("the way out changed")
	errBeside     = errors.New("the server is not behind the tunnel")
)

// measureSpeed runs one test and says why there is no result.
func (e *Engine) measureSpeed(ctx context.Context, uid, op string, s speed.Server, w way) (*contracts.SpeedResult, string) {
	const changed, beside = "SPEED_WAY_CHANGED", "SPEED_BESIDE_VPN"
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	same := func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		now, ok := e.m.wayOut()
		return ok && now == w
	}
	before := e.tunnelCount(ctx, w)
	if !same() || w.tunnel && before == nil {
		return nil, changed
	}
	var arrived atomic.Int64
	e.bg(func() {
		t := time.NewTicker(speedLook)
		defer t.Stop()
		looked := !w.tunnel
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !same() {
					cancel(errWayChanged)
					return
				}
				// A server at home or on this computer is reached beside the tunnel,
				// every time. The rest of the data would be spent for nothing.
				if n := arrived.Load(); !looked && n >= speedBeside {
					now := e.tunnelCount(ctx, w)
					if looked = before.carried(now, speed.Numbers{Received: n}); !looked && before.goesOn(now) {
						cancel(errBeside)
						return
					}
				}
			}
		}
	})
	e.stage(op, "MONITORING")
	n, err := e.o.Speed(ctx, s, func(p speed.Progress) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if ctx.Err() != nil {
			return // it is over, and this would say that it goes on
		}
		if p.Phase == speed.Download {
			arrived.Store(p.Bytes)
		}
		e.speed.running = &contracts.SpeedProgress{OperationID: op, Phase: p.Phase, Percent: int64(p.Percent), Mbps: p.Mbps, LatencyMs: p.Ms, BytesUsed: p.Bytes}
		e.tellSpeed(uid, e.speed.running, nil)
	})
	switch {
	case errors.Is(context.Cause(ctx), errWayChanged):
		return nil, changed
	case errors.Is(context.Cause(ctx), errBeside):
		return nil, beside
	case ctx.Err() != nil:
		return nil, "CANCELLED"
	case err != nil:
		return nil, speedReason(err)
	}
	// What was measured has to have gone through the tunnel. If it did not, the
	// number belongs to another way, whatever the state says.
	switch after := e.tunnelCount(ctx, w); {
	case !same() || w.tunnel && !before.goesOn(after):
		return nil, changed
	case w.tunnel && !before.carried(after, n):
		return nil, beside
	}
	r := contracts.SpeedResult{
		ResultID: randomID("speed"), At: stamp(e.now()), Way: "direct", ServerKind: s.Kind, ServerHost: s.Host(), NetworkID: opt(w.network),
		DownMbps: n.Down, UpMbps: n.Up, IdleMs: n.Idle, JitterMs: n.Jitter, DownLoadedMs: n.DownLoaded, UpLoadedMs: n.UpLoaded, BytesUsed: n.Received + n.Sent,
	}
	if w.tunnel {
		r.Way, r.Mode, r.ExitID, r.ProfileID = "tunnel", ptr(w.mode), opt(w.exit), opt(w.profile)
	}
	if n.Why != nil {
		r.ReasonCode = ptr(speedReason(n.Why))
	}
	return &r, ""
}

func speedReason(err error) string {
	switch {
	case errors.Is(err, speed.ErrBusy):
		return "SPEED_SERVER_BUSY"
	case errors.Is(err, speed.ErrLimit):
		return "SPEED_LIMIT"
	case errors.Is(err, speed.ErrOffline):
		return ReasonOffline
	case errors.Is(err, speed.ErrNear):
		return "SPEED_OWN_NETWORK"
	}
	return "SPEED_SERVER_FAILED"
}

// tunnelCount reads what went through the tunnel so far. It is nil when nobody
// can tell.
func (e *Engine) tunnelCount(ctx context.Context, w way) *traffic {
	if !w.tunnel {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, counterTime)
	defer cancel()
	r, err := e.o.Adapter.ReadCounters(ctx)
	if err != nil || r.RxBytes == nil || r.TxBytes == nil {
		return nil
	}
	return &traffic{session: r.SessionID, in: *r.RxBytes, out: *r.TxBytes}
}

type traffic struct {
	session string
	in, out uint64
}

// goesOn reports whether both readings are of the same tunnel.
func (t *traffic) goesOn(now *traffic) bool {
	return t != nil && now != nil && now.session == t.session
}

// carried reports whether this tunnel moved at least what was measured since
// then.
func (t *traffic) carried(now *traffic, n speed.Numbers) bool {
	return t.goesOn(now) && now.in >= t.in+uint64(n.Received) && now.out >= t.out+uint64(n.Sent)
}

func (e *Engine) speedCancel(c *call) (*change, *agentapi.Error) {
	return &change{result: struct{}{}, after: func() { e.stopSpeed(c.who.UID) }}, nil
}

// stopSpeed ends the test of one account.
func (e *Engine) stopSpeed(uid string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.speed.running == nil || e.speed.owner != uid {
		return
	}
	// The request to begin may still be on its way to the disk. Whoever begins
	// the test then finds this.
	e.speed.unasked = true
	if stop := e.jobs.background[e.speed.running.OperationID]; stop != nil {
		stop()
	}
}

func (e *Engine) speedResults(c *call) (any, *agentapi.Error) {
	e.loadSpeed(c.ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	out := contracts.SpeedResultsResponse{Results: []contracts.SpeedResult{}}
	if e.speed.owner == c.who.UID {
		out.Running = e.speed.running
	}
	for _, r := range e.speed.results[c.who.UID] {
		if e.speedFresh(r.SpeedResult) {
			out.Results = append(out.Results, r.SpeedResult)
		}
	}
	return out, nil
}

func (e *Engine) speedFresh(r contracts.SpeedResult) bool {
	at, err := time.Parse(time.RFC3339, r.At)
	return err == nil && e.now().Sub(at) < speedKept
}

// sameTest reports whether one result takes the place of the other.
func sameTest(a, b contracts.SpeedResult) bool {
	return a.Way == b.Way && val(a.Mode) == val(b.Mode) && val(a.ExitID) == val(b.ExitID) && val(a.ProfileID) == val(b.ProfileID)
}

// addSpeed puts a result before the older ones. The caller holds mu.
func (e *Engine) addSpeed(uid string, r speedResult) {
	if e.speed.results == nil {
		e.speed.results = map[string][]speedResult{}
	}
	old := slices.DeleteFunc(slices.Clone(e.speed.results[uid]), func(o speedResult) bool {
		return sameTest(o.SpeedResult, r.SpeedResult) || !e.speedFresh(o.SpeedResult)
	})
	all := append([]speedResult{r}, old...)
	e.speed.results[uid] = all[:min(len(all), speedWays)]
}

func (e *Engine) keepSpeed(uid string, r contracts.SpeedResult) {
	e.loadSpeed(e.ctx)
	e.mu.Lock()
	on, loaded := e.m.prefs.HistoryEnabled, e.speed.loaded
	e.addSpeed(uid, speedResult{r, on})
	e.mu.Unlock()
	// What is written takes the place of everything in the archive, so not before
	// the older results are here. Then this one is written with them.
	if a := e.speedArchive(); on && loaded && a != nil {
		_ = a.KeepSpeed(e.ctx, e.sealSpeed) // without room it stays in memory
	}
}

func (e *Engine) speedArchive() SpeedArchive {
	if e.o.SpeedArchive == nil {
		return nil
	}
	return e.o.SpeedArchive()
}

const speedSeal = "results of speed tests"

func (e *Engine) sealSpeed() (rows []speed.Kept) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, uid := range slices.Sorted(maps.Keys(e.speed.results)) {
		for _, r := range e.speed.results[uid] {
			at, err := time.Parse(time.RFC3339, r.At)
			if !r.stored || err != nil || !e.speedFresh(r.SpeedResult) {
				continue
			}
			b, _ := json.Marshal(sealedSpeed{uid, r.SpeedResult}) // plain data, cannot fail
			rows = append(rows, speed.Kept{At: at, Data: e.sealer(speedSeal).Seal(nil, nil, b, nil)})
		}
	}
	return rows
}

// loadSpeed reads once what the last run left.
func (e *Engine) loadSpeed(ctx context.Context) {
	e.speed.loading.Lock()
	defer e.speed.loading.Unlock()
	a := e.speedArchive()
	e.mu.Lock()
	done := e.speed.loaded || a == nil
	e.mu.Unlock()
	if done {
		return
	}
	rows, err := a.Speed(ctx)
	if err != nil {
		return // the next question tries again
	}
	if e.takeOver(rows) {
		_ = a.KeepSpeed(e.ctx, e.sealSpeed)
	}
}

// takeOver puts the results of the last run behind the ones of this run. It
// reports whether some of these still have to be written.
func (e *Engine) takeOver(rows []speed.Kept) (unwritten bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.speed.loaded {
		return false // it was deleted in the meantime
	}
	recent := e.speed.results
	e.speed.results, e.speed.loaded = nil, true
	slices.SortStableFunc(rows, func(a, b speed.Kept) int { return a.At.Compare(b.At) })
	for _, k := range rows {
		var s sealedSpeed
		if b, err := e.sealer(speedSeal).Open(nil, nil, k.Data, nil); err == nil && json.Unmarshal(b, &s) == nil {
			e.addSpeed(s.Owner, speedResult{s.Result, true})
		}
	}
	for uid, all := range recent {
		for _, r := range slices.Backward(all) {
			e.addSpeed(uid, r)
			unwritten = unwritten || r.stored
		}
	}
	return unwritten
}

// ForgetSpeed removes the results of everybody from memory. The archive calls it
// while it deletes its own.
func (e *Engine) ForgetSpeed() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.speed.results, e.speed.loaded = nil, true
}
