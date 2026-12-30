package nethelper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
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
// Those addresses are never edited in place: they come with the file of the
// exit, and another file makes another exit. So no answer is lost by it.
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
	right4, right6 time.Duration // when a right answer came, zero for none that counts
	code           string        // why nothing is known
	at             time.Time     // of the last answer, or of the last try without one
	heard          time.Duration // the same for answers only, and no clock change moves it
	next           time.Duration // when to ask again, zero for at once
	service        string        // who was asked
}

func (a verdict) wrong() bool { return a.wrong4 || a.wrong6 }

// missing lists the families that still need a right answer of their own. An
// address that nothing was declared for is only shown.
func (a verdict) missing() (out []string) {
	if a.Want4.IsValid() && a.right4 == 0 {
		out = append(out, "ipv4")
	}
	if a.Want6.IsValid() && a.right6 == 0 {
		out = append(out, "ipv6")
	}
	return out
}

func (a verdict) finding() Finding {
	declared := a.Want4.IsValid() || a.Want6.IsValid()
	missing := a.missing()
	switch {
	case a.wrong():
		return Finding{Status: "fail", Code: "EXIT_MISMATCH", At: a.at}
	case declared && len(missing) == 0:
		return Finding{Status: "pass", At: a.at}
	case a.at.IsZero() || a.code != "":
		missing = nil // nobody has answered yet, so there is none to single out
	}
	return Finding{Status: "unknown", Code: a.code, At: a.at, Missing: missing}
}

// take compares an answer with what the exit declared.
func (a *verdict) take(got ExitIP, mono time.Duration) {
	for _, f := range []struct {
		want, got netip.Addr
		wrong     *bool
		right     *time.Duration
	}{{a.Want4, got.V4, &a.wrong4, &a.right4}, {a.Want6, got.V6, &a.wrong6, &a.right6}} {
		if !f.want.IsValid() || !f.got.IsValid() {
			continue
		}
		if *f.wrong, *f.right = f.want != f.got, 0; !*f.wrong {
			*f.right = max(mono, 1)
		}
	}
	a.code = ""
}

// age forgets right answers that are too old. A family can be silent for a long
// time while the other one answers every time.
func (a *verdict) age(mono time.Duration) {
	for _, right := range []*time.Duration{&a.right4, &a.right6} {
		if *right > 0 && mono-*right >= addressStale {
			*right = 0
		}
	}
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
//
// It does not write a wrong address to the disk. The caller does that with
// saveWrong, after the gate has followed.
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
	began := e.clock.Mono()
	got, err := e.sys.ExitAddress(ctx, v, x, service)
	at, mono := e.clock.Now().UTC(), e.clock.Mono()

	e.mu.Lock()
	defer e.mu.Unlock()
	if cur, ok := e.st.Exits[x.ID]; !ok || questionOf(cur) != was.question {
		return Finding{Status: "unknown"} // somebody replaced the exit in the meantime
	}
	if e.running.Verifier != service {
		return e.addressLocked(p) // the owner has left this service, so it has no say any more
	}
	a := e.verdictLocked(x)
	if a.heard > began {
		// Another question was asked later and answered earlier. Which of the
		// two is true now, only a new one can tell.
		a.next = 0
		e.verdicts[x.ID] = a
		return e.addressLocked(p)
	}
	before := a
	a.age(mono)
	switch {
	case err == nil && (got.V4.IsValid() || got.V6.IsValid()):
		a.take(got, mono)
		a.at, a.heard = at, mono
		// A wrong address stays on show for as long as it counts, also when
		// only the other family answers. Else nobody could see what is wrong.
		if last := e.seen[x.ID]; a.wrong4 && !got.V4.IsValid() {
			got.V4 = last.V4
		} else if a.wrong6 && !got.V6.IsValid() {
			got.V6 = last.V6
		}
		e.seen[x.ID] = got
	case a.wrong() || a.right4 > 0 || a.right6 > 0:
		// The last real answer still counts.
	default:
		a.code, a.at = "VERIFIER_UNREACHABLE", at
	}
	a.service, a.next = service, mono+addressRetry
	if !a.wrong() && (a.right4 > 0 || a.right6 > 0) {
		// Asking more often would not make a silent family speak.
		a.next = mono + addressEvery
	}
	e.verdicts[x.ID] = a
	if a.wrong4 != before.wrong4 || a.wrong6 != before.wrong6 {
		e.unsaved.Store(true)
	}
	return a.finding()
}

// askAgainLocked is for an exit that begins to carry traffic. That its address
// was right some time ago is worth nothing then, that it was wrong still is.
func (e *Engine) askAgainLocked(exit string) {
	if a, ok := e.verdicts[exit]; ok {
		if a.right4 > 0 || a.right6 > 0 {
			a.right4, a.right6, a.at = 0, 0, time.Time{}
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

// wrongList is the file about them. Damage can leave it readable, for example
// with one other character in a key, and that entry would be gone without a
// word. The sum notices it.
type wrongList struct {
	Exits json.RawMessage `json:"exits"`
	Sum   string          `json:"sum"`
}

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func packWrong(list []wrongAddress) (wrongList, error) {
	b, err := json.Marshal(list)
	return wrongList{Exits: b, Sum: sumOf(b)}, err
}

// unpackWrong reads the file. A plain list comes from a version that did not
// write the sum yet.
func unpackWrong(raw []byte) (list []wrongAddress, plain bool, err error) {
	if plain = bytes.HasPrefix(raw, []byte("[")); !plain {
		var f wrongList
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, false, err
		}
		if f.Sum != sumOf(f.Exits) {
			return nil, false, errors.New("the sum does not fit the list")
		}
		raw = f.Exits
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, plain, err
	}
	if slices.ContainsFunc(list, func(w wrongAddress) bool { return w.ExitID == "" }) {
		return nil, plain, errors.New("an entry without an exit")
	}
	return list, plain, nil
}

// saveWrong writes down which exits have a wrong address, when that changed. A
// disk that is full now may have room later, so every check tries again.
func (e *Engine) saveWrong() {
	if !e.unsaved.Load() {
		return
	}
	e.wrongs.Lock() // so that an older list never replaces a newer one
	defer e.wrongs.Unlock()
	e.unsaved.Store(false) // what changes from here on is another writing
	list := []wrongAddress{}
	e.mu.RLock()
	for id, x := range e.st.Exits {
		if a := e.verdictLocked(x); a.wrong() {
			list = append(list, wrongAddress{ExitID: id, question: a.question, Wrong4: a.wrong4, Wrong6: a.wrong6, Seen: e.seen[id]})
		}
	}
	e.mu.RUnlock()
	slices.SortFunc(list, func(a, b wrongAddress) int { return strings.Compare(a.ExitID, b.ExitID) })
	file, err := packWrong(list)
	if err == nil {
		err = e.files.write(fileWrong, file)
	}
	if err != nil {
		e.unsaved.Store(true)
		if !e.full {
			// The path is closed all the same, only a restart would not know why.
			e.log.Error("that an exit has a wrong address could not be saved, every check tries it again", "cause", cause(storage(err)))
		}
	}
	e.full = err != nil
}

// loadWrong reads that list. When it is damaged, nobody knows any more which
// exits were wrong, so all of them count as wrong until their address is seen
// right. Everything else on the machine starts as always.
func (e *Engine) loadWrong() {
	raw, err := os.ReadFile(e.files.path(fileWrong))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var list []wrongAddress
	plain := false
	if err == nil {
		list, plain, err = unpackWrong(raw)
	}
	if err == nil {
		// An exit that is gone may still be named here, when the power was cut
		// while it was removed. That is no damage, and it says nothing any more.
		for _, w := range list {
			e.verdicts[w.ExitID] = verdict{question: w.question, wrong4: w.Wrong4, wrong6: w.Wrong6, at: w.Seen.ObservedAt}
			e.seen[w.ExitID] = w.Seen
		}
		if plain {
			e.unsaved.Store(true)
			e.saveWrong() // with a sum from now on
		}
		return
	}
	name := strings.TrimSuffix(fileWrong, ".json") + ".damaged-" + e.clock.Now().UTC().Format("20060102-150405")
	// A second name for the same file needs no space on the disk.
	if kept := os.Link(e.files.path(fileWrong), e.files.path(name)); kept != nil && !errors.Is(kept, fs.ErrExist) {
		if kept = WriteFile(e.files.path(name), raw, 0o600); kept != nil {
			e.log.Error("the damaged file could not be kept", "cause", cause(storage(kept)))
		}
	}
	e.log.Error("the list of exits with a wrong address is damaged, so every exit counts as wrong until its address is seen right", "kept", name, "cause", cause(storage(err)))
	for id, x := range e.st.Exits {
		if q := questionOf(x); q.Want4.IsValid() || q.Want6.IsValid() {
			e.verdicts[id] = verdict{question: q, wrong4: q.Want4.IsValid(), wrong6: q.Want6.IsValid()}
		}
	}
	e.unsaved.Store(true)
	e.saveWrong() // so the next start reads a whole list again
}

// setAside lists the damaged files that are kept, for "cavectl doctor".
func (e *Engine) setAside() []string {
	list, _ := filepath.Glob(e.files.path("*.damaged-*"))
	for i, f := range list {
		list[i] = filepath.Base(f)
	}
	return list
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
		if err := e.take(); err != nil {
			return h, err
		}
		err := error(nil)
		if e.gateWaits() {
			err = e.openProven(ctx)
		}
		e.change.Unlock()
		e.publish(Event{Kind: "health"})
		e.saveWrong()
		if err != nil {
			e.poke()
			return h, err
		}
		e.mu.RLock()
		defer e.mu.RUnlock()
		return e.health[p.ID], nil
	}
	return Health{}, fail("NOT_FOUND", "profile")
}
