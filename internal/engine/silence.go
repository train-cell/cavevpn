package engine

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// An exit that dies says nothing, and until the next regular check nobody would
// notice. The counters of the tunnel tell earlier: programs keep sending and
// nothing comes back. Reading them costs no traffic, and a tunnel that nobody
// uses never looks suspicious.
const (
	flowGap      = 3 * time.Second  // between readings, unless telemetry has just made one
	silenceLimit = 10 * time.Second // without a single byte in return
	// silentBytes is more than the tunnel sends on its own in that time: one
	// message that keeps it open and one handshake.
	silentBytes = 256
)

// flow is what the last readings of the counters say.
type flow struct {
	mu      sync.Mutex
	session string
	rx      uint64
	rxAt    time.Duration // when rx last moved
	sent    []reading     // the last one is the newest
}

type reading struct {
	at time.Duration
	tx uint64
}

// saw takes a reading from whoever made it.
func (f *flow) saw(c agentapi.Counters, now time.Duration) {
	if c.RxBytes == nil || c.TxBytes == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.sent)
	if n > 0 && (c.SessionID != f.session || *c.TxBytes < f.sent[n-1].tx) {
		f.sent, n = nil, 0
	}
	if n == 0 || *c.RxBytes != f.rx {
		f.session, f.rx, f.rxAt = c.SessionID, *c.RxBytes, now
	}
	f.sent = append(f.sent, reading{now, *c.TxBytes})
	// One reading from before the time that counts stays, to compare with.
	for len(f.sent) > 2 && now-f.sent[1].at >= silenceLimit {
		f.sent = f.sent[1:]
	}
}

// silent looks only at what was sent lately. The few bytes a quiet tunnel sends
// on its own would otherwise add up.
func (f *flow) silent(now time.Duration) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.sent)
	return n > 1 && now-f.rxAt >= silenceLimit && f.sent[n-1].tx-f.sent[0].tx > silentBytes
}

// again starts the measurement over, so that one silence leads to one check.
func (f *flow) again(now time.Duration) {
	f.mu.Lock()
	f.rxAt, f.sent = now, f.sent[max(0, len(f.sent)-1):]
	f.mu.Unlock()
}

func (f *flow) age(now time.Duration) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		return flowGap
	}
	return now - f.sent[len(f.sent)-1].at
}

// listen looks whether the tunnel still brings answers.
func (e *Engine) listen() {
	c := &e.co
	c.nextFlow = e.mono() + flowGap
	if e.flow.age(e.mono()) >= flowGap {
		ctx, cancel := context.WithTimeout(e.ctx, blockLimit)
		r, err := ask(ctx, e, e.o.Adapter.ReadCounters)
		cancel()
		if err != nil {
			return
		}
		e.flow.saw(r, e.mono())
	}
	if !e.flow.silent(e.mono()) {
		return
	}
	e.flow.again(e.mono())
	e.update(func(m *model) {
		m.f.set(CheckTunnel, proof{status: pending, wall: e.now(), at: e.mono(), ttl: localTTL})
		m.f.reason = ReasonSilent
	})
	e.co.silence = true
	e.recheck("", false)
}

const (
	lateGap  = 2 * time.Second  // between looks at first, while names are not answered
	lateFast = 30 * time.Second // and for how long
	// deadLimit is longer than a living exit can stay silent. Without an answer
	// WireGuard asks for a new handshake after 15 seconds, and gets one.
	deadLimit = 20 * time.Second
)

// received is how much the tunnel has brought so far.
func (e *Engine) received(ctx context.Context) (n uint64, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, blockLimit)
	defer cancel()
	r, err := ask(ctx, e, e.o.Adapter.ReadCounters)
	if err != nil || r.RxBytes == nil {
		return 0, false
	}
	return *r.RxBytes, true
}

// unanswered reports whether a check failed only because no name was answered.
// A wrong answer is something else.
func unanswered(f *failure) bool {
	return f != nil && f.reason == ReasonDNS && (f.detail == "DNS_NO_ANSWER" || f.detail == "DNS_PROVIDER_UNREACHABLE")
}

// quiet is how long the tunnel has brought nothing, when before was the counter
// at began. It goes on from one attempt to the next, until something comes back.
func (e *Engine) quiet(ctx context.Context, began time.Duration, before uint64, counted bool) time.Duration {
	c := &e.co
	now, ok := e.received(ctx)
	if !counted || !ok || now != before {
		return 0
	}
	if c.quietSince == 0 || now != c.quietAt || began < c.quietSince {
		c.quietSince, c.quietAt = began, now // it may have moved between two checks as well
	}
	return e.mono() - c.quietSince
}

func (e *Engine) noHandshake(f findings) *failure {
	const detail = "NO_HANDSHAKE"
	f.proofs[CheckTunnel] = proof{status: failed, detail: detail, wall: e.now(), at: e.mono(), ttl: localTTL}
	return broken(ReasonTunnel, detail)
}

// withoutNames decides what it means that no name was answered. The last
// handshake counts for minutes and does not tell a dead exit from a slow line,
// but the counters do. A connection that works is not cut because answers are
// late: that would not make them faster, and would end everything else as well.
// Nothing gets out beside the tunnel in the meantime.
//
// began and before are the time and the counter when the check began. It
// returns a failure only when the tunnel itself is silent.
func (e *Engine) withoutNames(ctx context.Context, l *link, f findings, bad *failure, silence bool, began time.Duration, before uint64, counted bool) *failure {
	c := &e.co
	if silence {
		began -= silenceLimit // that long the counters had stood still already
	}
	quiet := e.quiet(ctx, began, before, counted)
	if quiet >= deadLimit {
		return e.noHandshake(f)
	}
	p := proof{status: failed, wall: e.now(), at: e.mono(), ttl: localTTL}
	if c.lateSince == 0 {
		c.lateSince = began
	}
	e.planChecks()
	if quiet > 0 || e.mono()-c.lateSince < lateFast {
		c.nextCheck = e.mono() + lateGap
	}
	if quiet >= silenceLimit {
		e.update(func(m *model) {
			p.status = pending
			m.f.set(CheckTunnel, p)
			m.f.reason = ReasonSilent
		})
		return nil
	}
	p.detail, p.reason = bad.detail, bad.detail
	f.proofs[CheckDNS] = p
	f.required = slices.DeleteFunc(slices.Clone(f.required), func(c string) bool { return c == CheckDNS })
	e.update(func(m *model) { e.adopt(m, l, f) })
	return nil
}
