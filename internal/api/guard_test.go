package api

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// crowd sends n wrong guesses at the same moment and counts the ones that were
// compared with the password.
func crowd(g *guard, n int) int {
	var in atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range n {
		wg.Go(func() {
			<-start
			if g.enter() > 0 {
				return
			}
			defer g.leave()
			in.Add(1)
			time.Sleep(2 * time.Millisecond) // a comparison takes its time
			g.result(false)
		})
	}
	close(start)
	wg.Wait()
	return int(in.Load())
}

func TestGuessesAtTheSameMoment(t *testing.T) {
	now := time.Now()
	g := &guard{now: func() time.Time { return now }}
	total := 0
	for g.until.IsZero() {
		total += crowd(g, 30)
	}
	if total != 5 {
		t.Fatalf("%d guesses were compared before the first wait", total)
	}
	for i := range 12 {
		wait := g.until.Sub(now)
		if want := min(15*time.Minute, 15*time.Second<<i); wait != want {
			t.Fatalf("wait %d is %v and not %v", i, wait, want)
		}
		now = now.Add(wait - time.Millisecond)
		if n := crowd(g, 30); n != 0 {
			t.Fatalf("%d guesses came in during a wait", n)
		}
		now = now.Add(time.Millisecond)
		if n := crowd(g, 30); n != 1 {
			t.Fatalf("%d of 30 guesses were compared after wait %d", n, i)
		}
	}
	if g.inside != 0 {
		t.Errorf("%d never left", g.inside)
	}
}

func TestNobodyWaitsBehindACrowd(t *testing.T) {
	g := &guard{}
	if g.enter() > 0 {
		t.Fatal("the first one has to wait")
	}
	// Nobody failed yet: a second window waits for its turn.
	second := make(chan time.Duration)
	go func() {
		away := g.enter()
		if away == 0 {
			g.leave()
		}
		second <- away
	}()
	select {
	case <-second:
		t.Fatal("two passwords are compared at once")
	case <-time.After(20 * time.Millisecond):
	}
	g.result(false)
	third := make(chan time.Duration, 1)
	go func() { third <- g.enter() }()
	select {
	case away := <-third: // while the first one is still inside
		if away <= 0 {
			t.Errorf("behind a wrong guess: %v", away)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("waits behind a wrong guess")
	}
	g.leave()
	if away := <-second; away != 0 {
		t.Errorf("the second window was sent away for %v", away)
	}
	// The right password forgets the failure.
	if g.enter() > 0 {
		t.Fatal("not free again")
	}
	g.result(true)
	g.leave()
	if g.fails != 0 || g.inside != 0 {
		t.Errorf("%d failures, %d inside", g.fails, g.inside)
	}
}
