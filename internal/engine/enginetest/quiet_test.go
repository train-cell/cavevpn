package enginetest

import (
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// quiet is a system whose services do not answer within the time, for example
// right after a start or on a very busy computer.
func (w *world) quiet(on bool) {
	silent := "SYSTEM_SILENT"
	w.os.set(func(o *fakeOS) {
		for _, n := range []string{"dns", "strict-killswitch"} {
			o.caps[n] = contracts.CapabilitiesItemsItem{Name: n, Supported: !on}
			if on {
				o.caps[n] = contracts.CapabilitiesItemsItem{Name: n, ReasonCode: &silent}
			}
		}
	})
	if !on {
		w.os.hook(nil)
		return
	}
	w.refuse(&agentapi.Error{Code: "TIMEOUT", Retryable: true, Params: map[string]any{"reason": silent}}, "Prepare")
}

// Nobody knows whether everything is there. That is no reason to say that
// something is missing: it is asked again, and then it works.
func TestSystemThatDoesNotAnswer(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.quiet(true)
		op := a.ask("connection.connect", set{"profileId": "p1"})
		time.Sleep(5 * time.Second)
		if s := a.snap(); s.State != "CONNECTING" || w.os.now() != "open" {
			t.Errorf("%s %v, applications reach %q", s.State, s.ReasonCode, w.os.now())
		}
		w.quiet(false)
		a.wantOp(a.op(op), "ok", "")
		a.until("EXIT_ACTIVE")
	})
}

// It never answers. The person hears exactly that, and nothing was changed.
func TestSystemThatNeverAnswers(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.quiet(true)
		began := time.Now()
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1"})), "error", "SYSTEM_SILENT")
		if d := time.Since(began); d < 30*time.Second || d > 3*time.Minute {
			t.Errorf("given up after %v", d)
		}
		if a.until("OFF SYSTEM_SILENT"); w.os.now() != "open" || w.os.count("Guard") != 0 {
			t.Errorf("applications reach %q, guard set %d times", w.os.now(), w.os.count("Guard"))
		}
		// Something that is really missing is still named, and at once.
		w.os.set(func(o *fakeOS) {
			o.caps["wireguard"] = contracts.CapabilitiesItemsItem{Name: "wireguard", Requirements: []string{"kernel-wireguard"}}
		})
		a.refused("connection.connect", set{"profileId": "p1"}, "PROFILE_UNSUPPORTED", "kernel-wireguard")
	})
}

// Nobody is there who would press the button again.
func TestRuleOnASystemThatDoesNotAnswer(t *testing.T) {
	for mode, while := range map[string]string{"strict": "closed", "manual": "open"} {
		t.Run(mode, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": mode, "autoConnect": alone(true, false)})
				a.known(x)
				a.op(a.ask("connection.disconnect", set{}))
				w.quiet(true)
				w.reboot()
				a = w.app(ann)
				a.watch(true)
				time.Sleep(6 * time.Second)
				if w.os.now() != while {
					t.Errorf("applications reach %q while nobody answers", w.os.now())
				}
				w.quiet(false)
				a.within(time.Minute, "EXIT_ACTIVE")
			})
		})
	}
}

// If it is not known whether applications can be made to wait, a strict profile
// does not go on without that.
func TestNoConnectionWithoutKnowingTheHold(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		silent := "SYSTEM_SILENT"
		w.os.set(func(o *fakeOS) {
			o.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified", ReasonCode: &silent}
		})
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1"})), "error", "SYSTEM_SILENT")
		if a.until("OFF SYSTEM_SILENT"); w.os.count("Prepare") != 0 {
			t.Error("it went on")
		}
	})
}
