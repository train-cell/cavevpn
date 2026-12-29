package enginetest

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func (w *world) handshakes() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.measured)
}

func (a *app) exits() map[string]map[string]any {
	a.w.t.Helper()
	out := map[string]map[string]any{}
	for _, i := range a.ask("exits.list", set{})["items"].([]any) {
		m := i.(map[string]any)
		out[m["exitId"].(string)] = m
	}
	return out
}

func TestMeasuring(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		y, z := a.addExit("Berlin", berlin), a.addExit("Oslo", "203.0.113.3:51820")
		if e := a.exits()[x]; e["rttMs"] != nil || e["rank"] != nil || e["health"] != "unknown" {
			t.Errorf("numbers that nobody measured: %v", e)
		}
		w.handshake = func(ctx context.Context, at netip.AddrPort) (time.Duration, error) {
			switch at.String() {
			case berlin:
				return 12 * time.Millisecond, nil
			case athens:
				return 48 * time.Millisecond, nil
			}
			<-ctx.Done()
			return 0, ctx.Err()
		}
		a.wantOp(a.op(a.ask("exits.measure", set{})), "ok", "")
		es := a.exits()
		if es[y]["rank"] != 1.0 || es[x]["rank"] != 2.0 || es[y]["rttMs"] != 12.0 || es[z]["health"] != "down" || es[z]["rank"] != nil {
			t.Errorf("%v", es)
		}
		// The fastest one is the first choice now.
		a.connect("p1")
		if s := a.until("EXIT_ACTIVE"); *s.ActiveExitID != y {
			t.Error("not the fastest exit")
		}
	})
}

func TestLimitsOfMeasuring(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		y := a.addExit("Berlin", berlin)
		// Never by itself.
		time.Sleep(time.Hour)
		if n := len(w.handshakes()); n != 0 {
			t.Fatalf("%d handshakes nobody asked for", n)
		}
		// Not more than now and then.
		a.wantOp(a.op(a.ask("exits.measure", set{"exitIds": []string{x}})), "ok", "")
		a.refused("exits.measure", set{"exitIds": []string{y}}, "BUSY", "TOO_SOON")
		if got := slices.Compact(w.handshakes()); !slices.Equal(got, []string{athens}) {
			t.Errorf("measured %v", got)
		}
		time.Sleep(31 * time.Second)
		a.op(a.ask("exits.measure", set{"exitIds": []string{y}}))
		time.Sleep(31 * time.Second)

		// Never the exit in use, and never behind a guard.
		n := len(w.handshakes())
		a.ask("connection.connect", set{"profileId": "p1", "exitId": x})
		a.until("EXIT_ACTIVE")
		a.refused("exits.measure", set{}, "CONFLICT", "GUARD_ACTIVE")
		if len(w.handshakes()) != n {
			t.Error("a second handshake with the exit in use")
		}
	})
}

func TestMeasuringStopsForAConnection(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		w.handshake = func(ctx context.Context, _ netip.AddrPort) (time.Duration, error) { <-ctx.Done(); return 0, ctx.Err() }
		op := a.ask("exits.measure", set{})
		a.wantOp(a.connect("p1"), "ok", "")
		a.wantOp(a.op(op), "cancelled", "")
		if h := a.exits()[x]["health"]; h != "up" {
			t.Errorf("an interrupted measurement says %v", h)
		}
	})
}

func TestMeasuringCanBeCancelled(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		w.handshake = func(ctx context.Context, _ netip.AddrPort) (time.Duration, error) { <-ctx.Done(); return 0, ctx.Err() }
		op := a.ask("exits.measure", set{})
		a.wantOp(a.op(a.ask("connection.cancel", set{"operationId": op["operationId"]})), "ok", "")
		a.wantOp(a.op(op), "cancelled", "")
		if h := a.exits()[x]["health"]; h != "unknown" {
			t.Errorf("an interrupted measurement says %v", h)
		}
		a.until("OFF")
	})
}
