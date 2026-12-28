package enginetest

import (
	"slices"
	"testing"
	"time"
)

// send lets programs use the tunnel for a while. back is what they get.
func (w *world) send(d time.Duration, out, back uint64) {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Second) {
		w.os.set(func(o *fakeOS) { o.tx, o.rx = o.tx+out, o.rx+back })
	}
}

func TestDeadExitIsNoticedByItsSilence(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.wantOp(a.connect("p1"), "ok", "")
		w.send(40*time.Second, 900, 9000)
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		began := time.Now()
		over := make(chan struct{})
		go func() { w.send(20*time.Second, 120, 0); close(over) }()
		for say(a.snap()) == "EXIT_ACTIVE" {
			time.Sleep(100 * time.Millisecond)
		}
		if took := time.Since(began); took < 9*time.Second || took > 14*time.Second {
			t.Errorf("noticed after %v", took)
		}
		a.until("BLOCKED TUNNEL_LOST")
		<-over
		w.os.set(func(o *fakeOS) { o.dead[athens] = false })
		a.until("EXIT_ACTIVE")
	})
}

func TestQuietTunnelIsLeftAlone(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		a.watch(false)
		n := w.os.count("Verify")
		for range 40 { // ten minutes in which the tunnel only keeps itself open
			time.Sleep(15 * time.Second)
			w.os.set(func(o *fakeOS) { o.tx += 32 })
		}
		if got := w.os.count("Verify") - n; got > 12 || slices.Contains(a.states(), "CHECKING TUNNEL_SILENT") {
			t.Errorf("%d checks in ten quiet minutes, %v", got, a.states())
		}
		// Programs that send and need no answer cause one look, not one after
		// the other.
		n = w.os.count("Verify")
		w.os.set(func(o *fakeOS) { o.tx += 5000 })
		time.Sleep(50 * time.Second)
		if got := w.os.count("Verify") - n; got < 1 || got > 2 {
			t.Errorf("%d checks after one silence", got)
		}
		if s := a.states(); !slices.Contains(s, "CHECKING TUNNEL_SILENT") || s[len(s)-1] != "EXIT_ACTIVE" {
			t.Errorf("states %v", s)
		}
	})
}
