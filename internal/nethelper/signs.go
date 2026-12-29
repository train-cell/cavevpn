package nethelper

import (
	"encoding/binary"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// falseSignatures finds the reason a resolver gives when answers did arrive and
// their signatures were false. Such a provider is not silent, it is wrong. A
// missing key is not in the list, because silence may be the reason for it.
func falseSignatures(r dnsmessage.Resource) bool {
	o, ok := r.Body.(*dnsmessage.OPTResource)
	if !ok {
		return false
	}
	for _, x := range o.Options {
		if x.Code != 15 || len(x.Data) < 2 {
			continue
		}
		switch binary.BigEndian.Uint16(x.Data) {
		case 6, 7, 8, 10, 12: // false, expired, not valid yet, removed, no proof of absence
			return true
		}
	}
	return false
}

// proof is what two questions to the provider showed.
type proof struct {
	answered, validated bool
	alive               bool // something came out of the second tunnel
}

// askProvider asks again at once when an answer is missing, because one lost or
// late packet says nothing. In the meantime knock puts a question into the
// second tunnel, for the case that the provider stays silent. An answer without
// a record is an answer: asking again would only bring the same.
func askProvider(ask func() (records, validated bool, err error), knock func() func() bool) proof {
	records, validated, err := ask()
	var heard func() bool
	if err != nil || !records {
		heard = knock()
	}
	if err != nil {
		records, validated, err = ask()
	}
	p := proof{answered: err == nil && records}
	p.validated = p.answered && validated
	p.alive = heard != nil && heard() // always called, it also cleans up
	return p
}

// signLimit is how long a sign of life counts. WireGuard confirms a packet that
// nobody answered after ten seconds, and looks are five seconds apart then.
const signLimit = 16 * time.Second

// signs tells an exit that is gone from a name service that is silent. While
// names are answered through the tunnel, nobody needs this. When they are not,
// one question is put into the tunnel and only one thing matters: whether
// anything at all comes out of it afterwards.
type signs struct {
	mu   sync.Mutex
	last map[string]sign
}

type sign struct {
	rx uint64    // received by the tunnel at the last look
	at time.Time // when something was last seen to come in, zero for never
}

// heard takes what the tunnel had received before the question and after it.
// What came before the first question of an outage proves nothing: the exit may
// have been gone since then.
func (s *signs) heard(exit string, before, after uint64, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, known := s.last[exit]
	if after > before || known && before > last.rx {
		last.at = now
	}
	last.rx = after
	if s.last == nil {
		s.last = map[string]sign{}
	}
	s.last[exit] = last
	return !last.at.IsZero() && now.Sub(last.at) < signLimit
}

// forget ends an outage.
func (s *signs) forget(exit string) {
	s.mu.Lock()
	delete(s.last, exit)
	s.mu.Unlock()
}
