package nethelper

import (
	"errors"
	"testing"
	"time"
)

// wire is a tunnel whose other end behaves like WireGuard: it answers a
// question at once when it runs a resolver, and otherwise confirms a packet
// after ten seconds, once for all that came until then.
type wire struct {
	rx      uint64
	answers bool
	dead    bool
	confirm time.Duration // when the confirmation is due, zero for none
}

func (w *wire) pass(now time.Duration) {
	if w.confirm != 0 && now >= w.confirm {
		if !w.dead {
			w.rx += 32
		}
		w.confirm = 0
	}
}

func (w *wire) look(s *signs, start time.Time, now time.Duration) bool {
	w.pass(now)
	before := w.rx
	switch {
	case w.dead:
	case w.answers:
		w.rx += 100
	case w.confirm == 0:
		w.confirm = now + 10*time.Second + 20*time.Millisecond
	}
	const looking = 3 * time.Second // both questions to the silent provider
	w.pass(now + looking)
	return s.heard("x", before, w.rx, start.Add(now+looking))
}

func TestSilentProviderIsNoDeadExit(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	const pause = 5 * time.Second

	// A server of the same owner answers inside the tunnel, so the first look is enough.
	own := &wire{rx: 1000, answers: true}
	s := &signs{}
	for i := range 20 {
		if !own.look(s, start, time.Duration(i)*8*time.Second) {
			t.Fatalf("look %d: an exit that answers counts as gone", i)
		}
	}
	// It dies in the middle of the outage. Its last signs count only for a while.
	own.dead = true
	died := 160 * time.Second
	for now := died; own.look(s, start, now); now += 8 * time.Second {
		if now-died > signLimit {
			t.Fatal("a dead exit still counts as alive")
		}
	}

	// Somebody else's server does not answer. WireGuard speaks for it, and once
	// it was heard no later look may doubt it.
	other, s, heard := &wire{rx: 1000}, &signs{}, false
	for now := time.Duration(0); now < 5*time.Minute; now += 3*time.Second + pause {
		got := other.look(s, start, now)
		if heard && !got {
			t.Fatalf("after %s a living exit counts as gone again", now)
		}
		heard = heard || got
		if !heard && now > 20*time.Second {
			t.Fatal("a living exit is never noticed")
		}
	}

	// An exit that is gone is noticed at the first look, whatever it had sent before.
	gone, s := &wire{rx: 5_000_000, dead: true}, &signs{}
	for i := range 5 {
		if gone.look(s, start, time.Duration(i)*8*time.Second) {
			t.Fatalf("look %d: a dead exit counts as alive", i)
		}
	}

	// After an outage nothing is left of it.
	s = &signs{}
	s.heard("x", 1, 2, start)
	s.forget("x")
	if s.heard("x", 9, 9, start.Add(time.Second)) {
		t.Fatal("a sign from before the outage counts")
	}
	if s.heard("y", 5, 5, start) {
		t.Fatal("one exit speaks for another")
	}
}

func TestOneLateAnswerIsNoSilence(t *testing.T) {
	type reply struct {
		records, validated bool
		err                error
	}
	late, good, bare := reply{err: errors.New("timeout")}, reply{records: true, validated: true}, reply{records: true}
	for name, c := range map[string]struct {
		replies        []reply
		comesBack      bool
		asked, knocked int
		want           proof
	}{
		"in time":                      {[]reply{good}, true, 1, 0, proof{answered: true, validated: true}},
		"one late":                     {[]reply{late, good}, true, 2, 1, proof{answered: true, validated: true, alive: true}},
		"silent, the exit lives":       {[]reply{late, late}, true, 2, 1, proof{alive: true}},
		"silent, nothing comes back":   {[]reply{late, late}, false, 2, 1, proof{}},
		"refused, the exit lives":      {[]reply{{}}, true, 1, 1, proof{alive: true}},
		"without proof":                {[]reply{bare}, true, 1, 0, proof{answered: true}},
		"late, and then without proof": {[]reply{late, bare}, true, 2, 1, proof{answered: true, alive: true}},
		"late, and then nothing in it": {[]reply{late, {validated: true}}, false, 2, 1, proof{}},
	} {
		t.Run(name, func(t *testing.T) {
			asked, knocked, cleaned := 0, 0, 0
			got := askProvider(func() (bool, bool, error) {
				r := c.replies[asked]
				asked++
				return r.records, r.validated, r.err
			}, func() func() bool {
				knocked++
				return func() bool { cleaned++; return c.comesBack }
			})
			if got != c.want || asked != c.asked || knocked != c.knocked || cleaned != knocked {
				t.Fatalf("%+v after %d questions, %d knocks, %d of them cleaned up", got, asked, knocked, cleaned)
			}
		})
	}
	if got := askProvider(func() (bool, bool, error) { return false, false, late.err }, func() func() bool { return nil }); got != (proof{}) {
		t.Fatalf("a path without a second tunnel: %+v", got)
	}
}
