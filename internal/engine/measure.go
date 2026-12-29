package engine

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/crash"
)

const (
	measureGap     = 30 * time.Second // between two rounds somebody asks for
	measureSamples = 3
	measureAtOnce  = 4
	measureLimit   = 3 * time.Second // for one handshake
	// WireGuard drops a handshake that follows another one of the same key within
	// 20 ms, and would only be asked again five seconds later.
	measurePause = 100 * time.Millisecond
)

// exitsMeasure times a real handshake with the exits a person wants to compare.
// Nothing else ever calls it, so an exit only hears from us when somebody
// asked.
func (e *Engine) exitsMeasure(c *call) (*change, *agentapi.Error) {
	var req contracts.ExitsMeasureRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	mono := e.mono()
	// A guard drops every packet that is not for the exit in use. The others
	// would all look unreachable, which is not true.
	guarded := e.m.link.strict() && e.m.f.phase != phaseIdle || e.m.f.proofs[CheckBlock].now(mono) == pass && e.m.f.phase != phaseIdle
	switch {
	case guarded:
		return nil, because("CONFLICT", "GUARD_ACTIVE")
	case e.m.f.phase == phaseConnecting || e.m.f.phase == phaseChecking || e.m.f.phase == phaseRecovering:
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	case e.m.measuredAt != 0 && mono-e.m.measuredAt < measureGap:
		left := measureGap - (mono - e.m.measuredAt)
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true, Params: map[string]any{"reason": "TOO_SOON", "seconds": int((left + time.Second - 1) / time.Second)}}
	}
	var ids []string
	for id, x := range e.m.exits {
		wanted := len(req.ExitIDs) == 0 || slices.Contains(req.ExitIDs, id)
		// A second handshake with the same key would disturb the connection.
		if wanted && mine(x.Owner, c.who) && x.Enabled && id != e.m.activeExit && id != e.m.requestedExit {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, because("CONFLICT", "NOTHING_TO_MEASURE")
	}
	slices.Sort(ids)
	e.jobs.generation++
	op := contracts.Operation{OperationID: randomID("op"), Type: "exit-measure", Stage: "VERIFYING", Generation: int64(e.jobs.generation), StartedAt: stamp(e.now()), Result: "pending"}
	return &change{op: &op, private: true, apply: func(m *model) { m.measuredAt = mono },
		after: func() {
			e.background(op.OperationID, func(ctx context.Context) string { return e.measure(ctx, ids) })
		}}, nil
}

func (e *Engine) measure(ctx context.Context, ids []string) string {
	slots := make(chan struct{}, measureAtOnce)
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer crash.Report()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
				e.measureOne(ctx, id)
			case <-ctx.Done():
			}
		}()
	}
	wg.Wait()
	e.mu.Lock()
	e.publish(nil, "exits.changed", nil)
	e.mu.Unlock()
	if ctx.Err() != nil {
		return "CANCELLED"
	}
	return ""
}

func (e *Engine) measureOne(ctx context.Context, id string) {
	e.mu.Lock()
	x := e.m.exits[id]
	e.mu.Unlock()
	if x == nil {
		return
	}
	s, f := e.spec(ctx, x.SecretRef)
	if f != nil {
		return // nothing was measured, so nothing is said about it
	}
	at, err := e.addressOf(ctx, s.Endpoint)
	if err != nil {
		return
	}
	var samples []time.Duration
	for i := range measureSamples {
		if i > 0 {
			select {
			case <-time.After(measurePause):
			case <-ctx.Done():
				return
			}
		}
		c, cancel := context.WithTimeout(ctx, measureLimit)
		d, err := e.o.Handshake(c, s, at)
		cancel()
		if ctx.Err() != nil {
			return // interrupted, which says nothing about the exit
		}
		if err != nil {
			break
		}
		samples = append(samples, d)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if x := e.m.exits[id]; x != nil {
		x.samples, x.checkedAt, x.health = samples, e.now(), "up"
		if len(samples) == 0 {
			x.health = "down"
		}
	}
}

func (e *Engine) addressOf(ctx context.Context, endpoint string) (netip.AddrPort, error) {
	if a, err := netip.ParseAddrPort(endpoint); err == nil {
		return a, nil
	}
	host, p, err := net.SplitHostPort(endpoint)
	if err != nil {
		return netip.AddrPort{}, err
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	c, cancel := context.WithTimeout(ctx, lookupLimit)
	defer cancel()
	found, err := e.o.Lookup(c, host, nil)
	if err != nil || len(found) == 0 {
		return netip.AddrPort{}, errors.New("no address")
	}
	slices.SortStableFunc(found, func(a, b netip.Addr) int { return a.Unmap().BitLen() - b.Unmap().BitLen() })
	return netip.AddrPortFrom(found[0].Unmap(), uint16(port)), nil
}

// stopMeasuring ends a comparison before a connection starts, because the
// handshakes would get in its way.
func (e *Engine) stopMeasuring() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, stop := range e.jobs.background {
		if e.m.ops[id].Type == "exit-measure" {
			stop()
		}
	}
}
