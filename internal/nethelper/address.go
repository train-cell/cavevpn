package nethelper

import (
	"context"
	"net/netip"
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

// address asks which address websites see and compares it with the one the
// exit declared. A service that does not answer proves nothing, so it never
// interrupts anybody. A different address does.
func (e *Engine) address(ctx context.Context, v netstate.View, p netstate.Profile, now bool) Finding {
	if p.Mode != netstate.ModeExit {
		return Finding{Status: "unsupported"}
	}
	x := v.Exits[p.ExitID]
	if v.Policy.Verifier == "" {
		return Finding{Status: "unknown"}
	}
	e.mu.RLock()
	last, was := e.seen[x.ID], e.health[p.ID].Address
	e.mu.RUnlock()
	wait := addressEvery
	if was.Status != "pass" {
		wait = addressRetry
	}
	if t := e.clock.Now().UTC(); !now && !was.At.IsZero() && t.Sub(was.At) < wait {
		return was
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	got, err := e.sys.ExitAddress(ctx, v, x, v.Policy.Verifier)
	at := e.clock.Now().UTC()
	if err != nil || !got.V4.IsValid() && !got.V6.IsValid() {
		if was.Status == "pass" && at.Sub(last.ObservedAt) < addressStale || was.Code == "EXIT_MISMATCH" {
			was.At = at // the last real answer still counts
			return was
		}
		return Finding{Status: "unknown", Code: "VERIFIER_UNREACHABLE", At: at}
	}
	e.mu.Lock()
	e.seen[x.ID] = got
	e.mu.Unlock()
	compared := false
	for _, f := range []struct{ want, got netip.Addr }{{x.Expected4, got.V4}, {x.Expected6, got.V6}} {
		if !f.want.IsValid() || !f.got.IsValid() {
			continue
		}
		compared = true
		if f.want != f.got {
			return Finding{Status: "fail", Code: "EXIT_MISMATCH", At: at}
		}
	}
	if !compared {
		return Finding{Status: "unknown", At: at} // seen, but nothing to compare with
	}
	return Finding{Status: "pass", At: at}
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
		if p.Combined {
			e.change.Lock()
			err := e.openProven(ctx)
			e.change.Unlock()
			if err != nil {
				return h, err
			}
		}
		e.publish(Event{Kind: "health"})
		return h, nil
	}
	return Health{}, fail("NOT_FOUND", "profile")
}
