package enginetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

// lookups counts the questions to the DNS provider.
func (w *world) lookups() func() int {
	n := 0
	w.mu.Lock()
	defer w.mu.Unlock()
	w.told = func(question string, _ verdict) {
		if question == "names" {
			w.mu.Lock()
			n++
			w.mu.Unlock()
		}
	}
	return func() int { w.mu.Lock(); defer w.mu.Unlock(); return n }
}

// A program that asks for a check again and again. The services it is made with
// belong to others and hear of it only now and then.
func TestManyRequestsForACheck(t *testing.T) {
	in(t, func(w *world) {
		names := w.lookups()
		a, x := w.ready(nil)
		a.known(x)
		a.wantOp(a.connect("p1"), "ok", "")
		time.Sleep(time.Minute)
		questions, asked := w.questions(), names()
		began := time.Now()
		for range 200 {
			r := a.ask("health.run", set{"checks": []string{"exitIp", "dns"}, "revealExitIp": true})
			if r["exitIpV4"] != "198.51.100.7" {
				t.Fatalf("it shows %v", r["exitIpV4"])
			}
			time.Sleep(100 * time.Millisecond)
		}
		took := time.Since(began)
		if n, most := w.questions()-questions, int(took/(10*time.Second))+2; n == 0 || n > most {
			t.Errorf("%d questions to the address service in %v", n, took)
		}
		if n, most := names()-asked, int(took/(2*time.Second))+3; n == 0 || n > most {
			t.Errorf("%d questions to the DNS provider in %v", n, took)
		}
	})
}

// Many at the same moment, from more than one window.
func TestRequestsForACheckTogether(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.known(x)
		a.wantOp(a.connect("p1"), "ok", "")
		time.Sleep(time.Minute)
		questions, done := w.questions(), make(chan string)
		rev := a.snap().Revision
		for i := range 20 {
			b := w.app([]string{ann, bob}[i%2])
			go func() {
				f, _ := b.c.Do(context.Background(), contracts.Envelope{Command: "health.run", IdempotencyKey: fmt.Sprintf("together-%04d", i), ExpectedRevision: &rev, Payload: []byte(`{"checks":["exitIp"]}`)})
				if f.Error != nil {
					done <- f.Error.ReasonCode
					return
				}
				done <- ""
			}()
		}
		for range 20 {
			if code := <-done; code != "" && code != "BUSY" {
				t.Errorf("a check ends with %s", code)
			}
		}
		if n := w.questions() - questions; n != 1 {
			t.Errorf("%d questions", n)
		}
	})
}

// Somebody who waits a moment gets a new answer, and the state says so.
func TestARequestAfterTheGapLooksAgain(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.known(x)
		a.wantOp(a.connect("p1"), "ok", "")
		check := func() string {
			a.ask("health.run", set{"checks": []string{"exitIp"}})
			return say(a.snap())
		}
		if s := check(); s != "EXIT_ACTIVE" {
			t.Fatal(s)
		}
		w.says(ofSomebody, nil)
		if s := check(); s != "EXIT_ACTIVE" {
			t.Errorf("asked again at once: %s", s)
		}
		time.Sleep(10 * time.Second)
		if s := check(); s == "EXIT_ACTIVE" {
			t.Error("the wrong address is not noticed")
		}
	})
}

// A new service has not been asked yet, whatever the old one said a moment ago.
func TestAnotherAddressServiceIsAskedAtOnce(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.known(x)
		a.wantOp(a.connect("p1"), "ok", "")
		reveal := set{"checks": []string{"exitIp"}, "revealExitIp": true}
		a.ask("health.run", reveal)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
		if r := a.ask("health.run", reveal); r["exitIpV4"] != nil {
			t.Errorf("nobody may be asked, and it shows %v", r["exitIpV4"])
		}
		a.ask("preferences.patch", set{"exitIpVerifierUrl": "https://other.example"})
		n := w.questions()
		if r := a.ask("health.run", reveal); r["exitIpV4"] != "198.51.100.7" || w.questions() == n {
			t.Errorf("it shows %v after %d questions", r["exitIpV4"], w.questions()-n)
		}
	})
}

// The same for a connection that is closed: every look could begin an attempt.
func TestRequestsForAClosedConnection(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		w.says(ofSomebody, nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		time.Sleep(time.Minute)
		questions, began := w.questions(), time.Now()
		for range 100 {
			a.ask("health.run", set{"checks": []string{"exitIp"}})
			time.Sleep(100 * time.Millisecond)
		}
		if n, most := w.questions()-questions, 2*(int(time.Since(began)/(10*time.Second))+2); n > most {
			t.Errorf("%d questions in %v", n, time.Since(began))
		}
	})
}
