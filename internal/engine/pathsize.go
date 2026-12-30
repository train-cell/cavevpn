package engine

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/policy"
)

// CheckPathSize is made only when somebody asks for it. It is no proof of the
// connection, so it changes no state: a tunnel that loses large packets protects
// all the same.
const CheckPathSize = "pathSize"

const (
	pathFits     = "PATH_SIZE_FITS"
	pathLess     = "PATH_SIZE_TOO_LARGE"
	pathLittle   = "PATH_SIZE_VERY_SMALL"
	pathSilent   = "PATH_SIZE_NO_ANSWER"
	pathNobody   = "PATH_SIZE_NOBODY_TO_ASK"
	pathNoTunnel = "PATH_SIZE_NO_TUNNEL"

	leastMTU = 1280 // the file of an exit cannot say less, and IPv6 needs it
	pathRest = 30 * time.Second
	pathWait = time.Second // a good line has answered by then
)

// sizeCheck is the last answer, or the question that is still on its way.
type sizeCheck struct {
	mu   sync.Mutex
	link *link
	done chan struct{} // closed when the answer is there
	at   time.Duration
	said contracts.HealthRunResponsePathSize
}

// pathSize asks the other end of the tunnel how large a packet may be. Where
// some get lost that takes seconds, longer than an app waits for an answer. Then
// this says "pending", and whoever asks again gets the result.
func (e *Engine) pathSize(ctx context.Context) *contracts.HealthRunResponsePathSize {
	l := e.linkNow(ctx)
	switch {
	case l == nil || l.plan.Tunnel == nil:
		return &contracts.HealthRunResponsePathSize{Status: unknown, ReasonCode: ptr(pathNoTunnel)}
	case !l.inside.IsValid() || e.o.PathSize == nil:
		return &contracts.HealthRunResponsePathSize{Status: unknown, ReasonCode: ptr(pathNobody)}
	}
	s := &e.size
	s.mu.Lock()
	if s.link != l || s.at != 0 && e.mono()-s.at >= pathRest {
		s.link, s.at, s.done = l, 0, make(chan struct{})
		done := s.done
		e.bg(func() { defer close(done); e.askSize(l) })
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.link == l && s.at != 0 {
			said := s.said
			return &said
		}
	case <-time.After(pathWait):
	case <-ctx.Done():
	}
	return &contracts.HealthRunResponsePathSize{Status: pending}
}

func (e *Engine) askSize(l *link) {
	r, err := e.o.PathSize(e.ctx, l.inside, l.plan.Tunnel.Addresses)
	said := contracts.HealthRunResponsePathSize{Status: unknown, ReasonCode: ptr(pathSilent)}
	if err == nil {
		said = contracts.HealthRunResponsePathSize{Status: pass, ReasonCode: ptr(pathFits), Largest: ptr(int64(r.Largest)), Tunnel: ptr(int64(r.Tunnel))}
		switch {
		case r.Largest < min(leastMTU, r.Tunnel):
			said.Status, said.ReasonCode = failed, ptr(pathLittle)
		case r.Largest < r.Tunnel:
			said.Status, said.ReasonCode = failed, ptr(pathLess)
		}
	}
	e.size.mu.Lock()
	defer e.size.mu.Unlock()
	if e.size.link == l { // otherwise it says nothing about the connection of now
		e.size.at, e.size.said = e.mono(), said
	}
}

// linkNow is the connection that is up.
func (e *Engine) linkNow(ctx context.Context) *link {
	got := make(chan *link, 1)
	e.later(func() { got <- e.co.cur })
	select {
	case l := <-got:
		return l
	case <-ctx.Done():
		return nil
	}
}

var shared4 = netip.MustParsePrefix("100.64.0.0/10")

// insideOf is an address of the exit itself: the name server that its file names,
// when it is a private address behind the tunnel. A public one can belong to
// anybody.
func insideOf(s exits.Spec) netip.Addr {
	for _, a := range s.DNS {
		own := policy.IsLocalPrefix(netip.PrefixFrom(a, a.BitLen())) || shared4.Contains(a)
		if own && slices.ContainsFunc(s.AllowedIPs, func(p netip.Prefix) bool { return p.Contains(a) }) {
			return a
		}
	}
	return netip.Addr{}
}
