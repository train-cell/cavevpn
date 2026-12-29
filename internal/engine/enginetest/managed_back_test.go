package enginetest

import (
	"testing"
	"testing/synctest"
	"time"
)

// raised is a profile that somebody made stronger while it was in use. The way
// back leads to what it was before.
type raised struct {
	limit         string
	before, after set
}

var raises = map[string]raised{
	"failureMode": {strictTunnel, set{"failureMode": "manual"}, set{"failureMode": "strict"}},
	"lanAccess": {`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"tunnel","failureMode":"strict","lanAccess":false}`,
		set{"failureMode": "strict", "lanAccess": true}, set{"failureMode": "strict", "lanAccess": false}},
	"dnsPolicy": {`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"local-filter","failureMode":"manual"}`,
		set{"dnsPolicy": "tunnel"}, set{"dnsPolicy": "local-filter"}},
	"blockWithoutExitIp": {`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"tunnel","failureMode":"manual","blockWithoutExitIp":true}`,
		set{"blockWithoutExitIp": false}, set{"blockWithoutExitIp": true}},
}

// raise makes the change and leaves it waiting for its confirmation.
func (w *world) raise(r raised) (a *app, change any) {
	w.t.Helper()
	w.says("192.0.2.80", nil)
	a, x := w.ready(r.before)
	a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
	a.known(x)
	p := set{"revision": a.profile("p1")["revision"]}
	for k, v := range r.after {
		p[k] = v
	}
	pv := a.ask("policy.preview", set{"kind": "profile", "profile": profile("p1", p)})
	a.wantOp(a.op(a.apply(pv)), "ok", "")
	return a, pv["changeId"]
}

// confirms says that the change works. Closing the local network needs no answer.
func (a *app) confirms(field string, change any) {
	a.w.t.Helper()
	if field != "lanAccess" {
		a.ask("policy.confirm", set{"changeId": change})
	}
}

// keeps checks that the stronger profile is stored and in use.
func (a *app) keeps(field string, r raised) {
	a.w.t.Helper()
	a.until("EXIT_ACTIVE")
	if got := a.profile("p1")[field]; got != r.after[field] {
		a.w.t.Errorf("%s of the stored profile is %v", field, got)
	}
	if field == "failureMode" && !a.w.strict() {
		a.w.t.Error("the guard is not strict any more")
	}
	if flows := a.w.os.flows(); flows[len(flows)-1] == "open" {
		a.w.t.Errorf("a gap: %q", flows)
	}
}

func (w *world) strict() bool {
	w.os.mu.Lock()
	defer w.os.mu.Unlock()
	return w.os.c.Guard != nil && w.os.c.Guard.Strict
}

func TestNoWayBackBelowTheLimit(t *testing.T) {
	for field, r := range raises {
		t.Run(field, func(t *testing.T) {
			in(t, func(w *world) {
				a, change := w.raise(r)
				a.confirms(field, change)
				w.stop()
				w.limit(r.limit)
				w.start()
				a = w.app(ann)
				a.keeps(field, r)
				a.refused("policy.rollback", set{"changeId": change}, "POLICY_MANAGED", field)
				a.keeps(field, r)
				// The way back is not kept for later either.
				w.managed = nil
				w.restart()
				a = w.app(ann)
				a.refused("policy.rollback", set{"changeId": change}, "NOT_FOUND")
				a.keeps(field, r)
			})
		})
	}
}

// Without the limit the same change can be taken back, so the test above proves
// something.
func TestWayBackWithoutALimit(t *testing.T) {
	for field, r := range raises {
		t.Run(field, func(t *testing.T) {
			in(t, func(w *world) {
				a, change := w.raise(r)
				a.confirms(field, change)
				w.restart()
				a = w.app(ann)
				a.until("EXIT_ACTIVE")
				a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": change})), "ok", "")
				if got := a.profile("p1")[field]; got == r.after[field] {
					t.Errorf("%s is still %v", field, got)
				}
			})
		})
	}
}

// Nobody confirmed the change before the service ended, and with the next start
// the limit is there. The old profile is no way out any more.
func TestUnconfirmedChangeMeetsTheLimit(t *testing.T) {
	for field, r := range raises {
		t.Run(field, func(t *testing.T) {
			in(t, func(w *world) {
				a, change := w.raise(r)
				w.stop()
				w.limit(r.limit)
				w.start()
				a = w.app(ann)
				a.keeps(field, r)
				a.refused("policy.confirm", set{"changeId": change}, "NOT_FOUND")
				a.refused("policy.rollback", set{"changeId": change}, "POLICY_MANAGED", field)
				w.restart()
				a = w.app(ann)
				a.keeps(field, r)
			})
		})
	}
}

// The minute runs out while the old profile is below the limit. The connection
// stays as it is, and nobody waits for an answer any more.
func TestTheMinuteEndsAboveTheLimit(t *testing.T) {
	r := raises["failureMode"]
	in(t, func(w *world) {
		w.limit(`{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"tunnel","failureMode":"manual"}`)
		a, change := w.raise(r)
		synctest.Wait()
		w.managed.FailureMode = "strict" // in the product only a start brings another limit
		changes, attempts := len(w.os.flows()), w.os.count("Activate")
		time.Sleep(2 * time.Minute)
		a.keeps("failureMode", r)
		if n := len(w.os.flows()); n != changes || w.os.count("Activate") != attempts {
			t.Errorf("the connection was touched: %q", w.os.flows()[changes:])
		}
		if s := a.snap(); s.Operation.Type != "policy-rollback" || s.Operation.Result != "error" || val(s.Operation.ReasonCode) != "POLICY_MANAGED" {
			t.Errorf("the operation says %+v", s.Operation)
		}
		if ev := a.events("policy.settled"); len(ev) != 1 {
			t.Errorf("settled %d times: %s", len(ev), ev)
		}
		a.refused("policy.confirm", set{"changeId": change}, "NOT_FOUND")
		a.refused("policy.rollback", set{"changeId": change}, "POLICY_MANAGED", "failureMode")
		// The next start finds nothing that waits.
		w.managed.FailureMode = "manual"
		w.restart()
		w.app(ann).keeps("failureMode", r)
	})
}
