package nethelper

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Asking outside is rare on purpose: each question tells the chosen service
// that this exit is in use.
const (
	addressEvery = 5 * time.Minute
	addressRetry = time.Minute
	addressStale = 15 * time.Minute
)

// question is what an answer belongs to: one exit with its key, and the
// addresses it should have. An answer to another one says nothing about it.
type question struct {
	PublicKey string     `json:"publicKey"`
	Want4     netip.Addr `json:"want4,omitzero"`
	Want6     netip.Addr `json:"want6,omitzero"`
}

func questionOf(x netstate.Exit) question {
	return question{PublicKey: x.PublicKey, Want4: x.Expected4, Want6: x.Expected6}
}

// verdict is what the answers so far say about one exit. A wrong address stays
// wrong until the same question gets the right answer. Silence never clears it,
// and neither does a right answer for the other address family.
type verdict struct {
	question
	wrong4, wrong6 bool
	right          bool          // the last answer was right, and it still counts
	code           string        // why nothing is known
	at             time.Time     // of the last answer, or of the last try without one
	heard          time.Duration // the same for answers only, and no clock change moves it
	next           time.Duration // when to ask again, zero for at once
	service        string        // who was asked
}

func (a verdict) wrong() bool { return a.wrong4 || a.wrong6 }

func (a verdict) finding() Finding {
	switch {
	case a.wrong():
		return Finding{Status: "fail", Code: "EXIT_MISMATCH", At: a.at}
	case a.right:
		return Finding{Status: "pass", At: a.at}
	}
	return Finding{Status: "unknown", Code: a.code, At: a.at}
}

// take compares an answer with what the exit declared.
func (a *verdict) take(got ExitIP) {
	compared := false
	for _, f := range []struct {
		want, got netip.Addr
		wrong     *bool
	}{{a.Want4, got.V4, &a.wrong4}, {a.Want6, got.V6, &a.wrong6}} {
		if f.want.IsValid() && f.got.IsValid() {
			compared, *f.wrong = true, f.want != f.got
		}
	}
	// An address that nothing was declared for is only shown.
	a.right, a.code = compared && !a.wrong(), ""
}

// verdictLocked is what is known about an exit, as it is now.
func (e *Engine) verdictLocked(x netstate.Exit) verdict {
	if a, ok := e.verdicts[x.ID]; ok && a.question == questionOf(x) {
		return a
	}
	return verdict{question: questionOf(x)}
}

// addressLocked is the result that counts for a profile right now. It belongs
// to the exit and not to the profile, because a profile can change its exit.
func (e *Engine) addressLocked(p netstate.Profile) Finding {
	switch {
	case p.Mode != netstate.ModeExit:
		return Finding{Status: "unsupported"}
	case e.running.Verifier == "":
		return Finding{Status: "unknown"}
	}
	return e.verdictLocked(e.st.Exits[p.ExitID]).finding()
}

// address asks which address websites see and compares it with the one the
// exit declared. A service that does not answer proves nothing, so it never
// interrupts anybody. A different address does.
func (e *Engine) address(ctx context.Context, v netstate.View, p netstate.Profile, now bool) Finding {
	x, service := v.Exits[p.ExitID], v.Policy.Verifier
	e.mu.RLock()
	was, known := e.verdictLocked(x), e.addressLocked(p)
	e.mu.RUnlock()
	if p.Mode != netstate.ModeExit || service == "" || !now && was.service == service && e.clock.Mono() < was.next {
		return known
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	got, err := e.sys.ExitAddress(ctx, v, x, service)
	at, mono := e.clock.Now().UTC(), e.clock.Mono()

	e.mu.Lock()
	if cur, ok := e.st.Exits[x.ID]; !ok || questionOf(cur) != was.question {
		e.mu.Unlock()
		return Finding{Status: "unknown"} // somebody replaced the exit in the meantime
	}
	a := e.verdictLocked(x)
	before := a
	switch {
	case err == nil && (got.V4.IsValid() || got.V6.IsValid()):
		a.take(got)
		a.at, a.heard = at, mono
		e.seen[x.ID] = got
	case a.wrong() || a.right && mono-a.heard < addressStale:
		// The last real answer still counts.
	default:
		a.right, a.code, a.at = false, "VERIFIER_UNREACHABLE", at
	}
	a.service, a.next = service, mono+addressRetry
	if a.finding().Status == "pass" {
		a.next = mono + addressEvery
	}
	e.verdicts[x.ID] = a
	e.mu.Unlock()
	if a.wrong4 != before.wrong4 || a.wrong6 != before.wrong6 {
		e.keepWrong()
	}
	return a.finding()
}

// askAgainLocked is for an exit that begins to carry traffic. That its address
// was right some time ago is worth nothing then, that it was wrong still is.
func (e *Engine) askAgainLocked(exit string) {
	if a, ok := e.verdicts[exit]; ok {
		if a.right {
			a.right, a.at = false, time.Time{}
		}
		a.next = 0
		e.verdicts[exit] = a
	}
}

// wrongAddress is a wrong answer on disk. Without it a restart would open the
// path of an exit that was wrong, whenever the service is silent just then.
type wrongAddress struct {
	ExitID string `json:"exitId"`
	question
	Wrong4 bool   `json:"wrong4,omitempty"`
	Wrong6 bool   `json:"wrong6,omitempty"`
	Seen   ExitIP `json:"seen"`
}

// keepWrong writes down which exits have a wrong address now.
func (e *Engine) keepWrong() {
	e.wrongs.Lock() // so that an older list never replaces a newer one
	defer e.wrongs.Unlock()
	list := []wrongAddress{}
	e.mu.RLock()
	for id, x := range e.st.Exits {
		if a := e.verdictLocked(x); a.wrong() {
			list = append(list, wrongAddress{ExitID: id, question: a.question, Wrong4: a.wrong4, Wrong6: a.wrong6, Seen: e.seen[id]})
		}
	}
	e.mu.RUnlock()
	slices.SortFunc(list, func(a, b wrongAddress) int { return strings.Compare(a.ExitID, b.ExitID) })
	if err := e.files.write(fileWrong, list); err != nil {
		// The path is closed all the same, only a restart would not know why.
		e.log.Error("that an exit has a wrong address could not be saved", "cause", cause(storage(err)))
	}
}

func (e *Engine) loadWrong() error {
	var list []wrongAddress
	if err := e.files.read(fileWrong, &list); err != nil {
		return err
	}
	for _, w := range list {
		e.verdicts[w.ExitID] = verdict{question: w.question, wrong4: w.Wrong4, wrong6: w.Wrong6, at: w.Seen.ObservedAt}
		e.seen[w.ExitID] = w.Seen
	}
	return nil
}

// CheckAddress asks now, because somebody pressed the button.
func (e *Engine) CheckAddress(ctx context.Context, profile string) (Health, error) {
	v := e.view()
	if v.Policy.Verifier == "" {
		return Health{}, fail("INVALID_REQUEST", "no-address-service")
	}
	for _, p := range v.Policy.InUse() {
		if p.ID != profile {
			continue
		}
		if p.Mode != netstate.ModeExit {
			return Health{}, fail("PROFILE_UNSUPPORTED", "")
		}
		f := e.address(ctx, v, p, true)
		e.mu.Lock()
		h := e.health[p.ID]
		h.Address = f
		e.health[p.ID] = h
		e.mu.Unlock()
		// Any profile on the same exit may have to follow, not only this one,
		// but nothing opens on a machine that is not built.
		e.change.Lock()
		err := error(nil)
		if e.gateWaits() {
			err = e.openProven(ctx)
		}
		e.change.Unlock()
		if err != nil {
			e.poke()
			return h, err
		}
		e.mu.RLock()
		h = e.health[p.ID]
		e.mu.RUnlock()
		e.publish(Event{Kind: "health"})
		return h, nil
	}
	return Health{}, fail("NOT_FOUND", "profile")
}
