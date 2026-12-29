package engine

import (
	"context"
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
	e.recheck("", false)
}
