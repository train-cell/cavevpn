package pathsize

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

// line is a way that carries packets up to a size.
type line struct {
	carries int
	round   time.Duration
	lose    func(n int) bool // the packets that get lost whatever their size
	sent    int
}

func (l *line) echo(ctx context.Context, size int, wait time.Duration) (time.Duration, bool) {
	l.sent++
	if size <= l.carries && l.round <= wait && (l.lose == nil || !l.lose(l.sent)) {
		time.Sleep(l.round)
		return l.round, ctx.Err() == nil
	}
	select {
	case <-time.After(wait):
	case <-ctx.Done():
	}
	return 0, false
}

func TestFind(t *testing.T) {
	const mtu = 1420
	for name, c := range map[string]struct {
		line  line
		least int // of what it says
		most  int
		err   error
	}{
		"everything fits":         {line{carries: 9000}, mtu, mtu, nil},
		"just the tunnel":         {line{carries: mtu}, mtu, mtu, nil},
		"one byte less":           {line{carries: mtu - 1}, mtu - 1 - step, mtu - 1, nil},
		"another tunnel outside":  {line{carries: 1332, round: 30 * time.Millisecond}, 1332 - step, 1332, nil},
		"far away":                {line{carries: 1380, round: 240 * time.Millisecond}, 1380 - step, 1380, nil},
		"less than IPv6 needs":    {line{carries: 576}, 576 - step, 576, nil},
		"every third gets lost":   {line{carries: 9000, lose: func(n int) bool { return n%3 == 0 }}, mtu, mtu, nil},
		"a moment without a line": {line{carries: 9000, lose: func(n int) bool { return n > 1 && n < 9 }}, mtu, mtu, nil},
		"no echo at all":          {line{}, 0, 0, ErrNoAnswer},
		"it goes silent":          {line{carries: 9000, lose: func(n int) bool { return n > 1 }}, 0, 0, ErrNoAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				r, err := find(t.Context(), mtu, c.line.echo)
				if !errors.Is(err, c.err) {
					t.Fatalf("%v instead of %v", err, c.err)
				}
				if err == nil && (r.Tunnel != mtu || r.Largest < c.least || r.Largest > c.most) {
					t.Errorf("%+v is not between %d and %d", r, c.least, c.most)
				}
				if d := time.Since(began); d > limit {
					t.Errorf("it took %v", d)
				}
			})
		})
	}
}

func TestFindEndsWhenAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		began := time.Now()
		if _, err := find(ctx, 1420, (&line{}).echo); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > time.Second {
			t.Errorf("after %v: %v", time.Since(began), err)
		}
	})
}

// A real echo, to this computer itself.
func TestEcho(t *testing.T) {
	for _, at := range []string{"127.0.0.1", "::1"} {
		p, err := open(netip.MustParseAddr(at))
		if err != nil {
			t.Logf("%s: this account may send none, or there is no such address: %v", at, err)
			continue
		}
		defer p.conn.Close()
		for _, size := range []int{small, 1280, 1500} {
			if _, ok := p.echo(t.Context(), size, 5*time.Second); !ok {
				t.Errorf("%s: %d bytes do not come back", at, size)
			}
		}
	}
	if n, err := sizeOf([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}); err != nil || n < common {
		t.Errorf("the size of this card is %d (%v)", n, err)
	}
	if _, err := sizeOf([]netip.Prefix{netip.MustParsePrefix("203.0.113.9/32")}); !errors.Is(err, ErrNoTunnel) {
		t.Errorf("a card that is not there: %v", err)
	}
}
