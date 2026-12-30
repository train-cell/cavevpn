package gatewayclient

import (
	"context"
	"hash/maphash"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// A window hears within two seconds, and a gateway may need longer: the first
// word over SSH, an exit that is tried out, a question that stays open until
// something happens. So the work goes on here. Whoever asks again with the same
// words gets the answer of the same work, and nothing else waits for it.
const (
	patience  = 1500 * time.Millisecond // the agent gives up after 1.9 seconds
	longest   = 100 * time.Second       // a gateway ends a change after 90
	unclaimed = time.Minute
	maxWork   = 16
)

type work struct {
	mark uint64
	done chan struct{}
	v    any
	err  *agentapi.Error
	over time.Time
}

// Only this process can tell which words belong to a mark. They may hold a
// password.
var marks = maphash.MakeSeed()

func mark(body []byte, parts ...string) uint64 {
	var h maphash.Hash
	h.SetSeed(marks)
	for _, p := range parts {
		_, _ = h.WriteString(p + "\x00")
	}
	_, _ = h.Write(body)
	return h.Sum64()
}

// working says that the answer is not there yet. Asking again is right.
var working = &agentapi.Error{Code: "TIMEOUT", Retryable: true}

// share does something once for everybody who asks for it under this name, until
// somebody has the answer.
func (m *Module) share(ctx context.Context, name string, of uint64, do func(context.Context) (any, *agentapi.Error)) (any, *agentapi.Error) {
	a := &m.admin
	a.mu.Lock()
	for n, w := range a.work {
		if !w.over.IsZero() && time.Since(w.over) > unclaimed {
			delete(a.work, n)
		}
	}
	w := a.work[name]
	switch {
	case w != nil && w.mark != of:
		a.mu.Unlock()
		return nil, because("CONFLICT", "KEY_REUSED")
	case w == nil && (len(a.work) >= maxWork || m.run.Err() != nil):
		a.mu.Unlock()
		return nil, again(agentapi.Fail("BUSY"))
	case w == nil:
		w = &work{mark: of, done: make(chan struct{})}
		if a.work == nil {
			a.work = map[string]*work{}
		}
		a.work[name] = w
		m.jobs.Add(1)
		go func() {
			defer m.jobs.Done()
			ctx, cancel := context.WithTimeout(m.run, longest)
			defer cancel()
			v, err := do(ctx)
			a.mu.Lock()
			w.v, w.err, w.over = v, err, time.Now()
			a.mu.Unlock()
			close(w.done)
		}()
	}
	a.mu.Unlock()
	t := time.NewTimer(m.patience)
	defer t.Stop()
	select {
	case <-w.done:
		a.mu.Lock()
		if a.work[name] == w {
			delete(a.work, name)
		}
		a.mu.Unlock()
		return w.v, w.err
	case <-t.C:
	case <-ctx.Done():
	}
	return nil, working
}
