package enginetest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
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

// filtered is a strict connection whose names are filtered on this computer.
func (w *world) filtered() *app {
	w.t.Helper()
	a, _ := w.ready(set{"failureMode": "strict", "dnsPolicy": "local-filter"})
	a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
	a.wantOp(a.connect("p1"), "ok", "")
	w.send(20*time.Second, 900, 9000)
	return a
}

// The last handshake counts for minutes, so a dead exit first shows as a name
// that nobody looks up. When not one byte comes back, the exit is the cause.
func TestSilenceIsTheTunnelAndNotTheDNS(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtered()
		n, began := len(a.states()), time.Now()
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrUnreachable })
		w.send(12*time.Second, 120, 0)
		a.cutFor("TUNNEL_LOST", n, 30*time.Second)
		if took := time.Since(began); took < 19*time.Second || took > 26*time.Second {
			t.Errorf("decided after %v", took)
		}
		if got := a.check("tunnel"); got != "fail NO_HANDSHAKE" {
			t.Errorf("the check of the tunnel says %q", got)
		}
		if w.os.now() != "closed" {
			t.Errorf("applications can reach %q", w.os.now())
		}
	})
}

// The handshake from before still counts in the attempts that follow, so they
// find everything in order but the names. The reason is the silence all the same.
func TestAttemptsKeepTheSilenceAsTheReason(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtered()
		n := len(a.states())
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrUnreachable })
		w.send(12*time.Second, 120, 0)
		a.cutFor("TUNNEL_LOST", n, 30*time.Second)
		n = len(a.states())
		time.Sleep(50 * time.Second)
		if got := a.states()[n:]; slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "DNS") }) {
			t.Errorf("states %v", got)
		}
		if got := a.check("tunnel"); got != "fail NO_HANDSHAKE" {
			t.Errorf("the check of the tunnel says %q", got)
		}
		// Now the exit answers, and the provider still does not.
		over := make(chan struct{})
		go func() { w.send(2*time.Minute, 120, 90); close(over) }()
		a.within(2*time.Minute, "BLOCKED DNS_UNAVAILABLE")
		w.dns.set(func(d *fakeDNS) { d.checkErr = nil })
		a.within(2*time.Minute, "EXIT_ACTIVE")
		<-over
	})
}

// cutFor waits for the first state after n that is not the connection any more.
// Before it the silence was named, and earlier than that only what was known: no
// name was answered. A check takes no time here, so that comes first at times.
func (a *app) cutFor(reason string, n int, d time.Duration) {
	a.w.t.Helper()
	for end := time.Now().Add(d); ; time.Sleep(50 * time.Millisecond) {
		silent := false
		for _, s := range a.states()[n:] {
			switch {
			case s == "BLOCKED "+reason && silent:
				return
			case s == "CHECKING TUNNEL_SILENT":
				silent = true
			case strings.HasPrefix(s, "DEGRADED DNS_") && !silent:
			default:
				a.w.t.Fatalf("it said %s in %v", s, a.states()[n:])
			}
		}
		if time.Now().After(end) {
			a.w.t.Fatalf("not cut: %v", a.states()[n:])
		}
	}
}

// check is what the evidence says about one check.
func (a *app) check(name string) string {
	for _, e := range a.snap().Evidence {
		if e.Check == name {
			return strings.TrimSpace(e.Status + " " + val(e.ReasonCode))
		}
	}
	return ""
}

// An exit that lives answers at least a handshake. Then only the names are
// missing, and the connection stays as it is for as long as that takes.
func TestMissingNamesDoNotCutALivingTunnel(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		back uint64 // what comes through the tunnel every 6 seconds
		want string
	}{
		"slow line in use":      {resolver.ErrNoAnswer, 9000, "DNS_NO_ANSWER"},
		"now and then a little": {resolver.ErrUnreachable, 30, "DNS_PROVIDER_UNREACHABLE"},
		"provider is silent":    {resolver.ErrUnreachable, 9000, "DNS_PROVIDER_UNREACHABLE"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a := w.filtered()
				n, flows, built := len(a.states()), len(w.os.flows()), w.os.count("Activate")
				w.dns.set(func(d *fakeDNS) { d.checkErr = tc.err })
				stop, over := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(over)
					for {
						select {
						case <-stop:
							return
						default:
							w.send(6*time.Second, 900, 0)
							w.os.set(func(o *fakeOS) { o.rx += tc.back })
						}
					}
				}()
				a.ask("health.run", set{"checks": []string{"dns"}, "revealExitIp": false})
				a.until("DEGRADED " + tc.want)
				if got := a.check("dns"); got != "fail "+tc.want {
					t.Errorf("the check of the names says %q", got)
				}
				time.Sleep(10 * time.Minute)
				a.until("DEGRADED " + tc.want)
				if !w.strict() || w.os.now() != "tunnel "+athens {
					t.Errorf("strict %v, applications reach %q", w.strict(), w.os.now())
				}
				w.dns.set(func(d *fakeDNS) { d.checkErr = nil })
				a.within(time.Minute, "EXIT_ACTIVE")
				for _, s := range a.states()[n:] {
					if s != "DEGRADED "+tc.want && s != "EXIT_ACTIVE" {
						t.Errorf("it said %s", s)
					}
				}
				if len(w.os.flows()) != flows || w.os.count("Activate") != built {
					t.Errorf("the connection was touched: %q", w.os.flows()[flows:])
				}
				close(stop)
				<-over
			})
		})
	}
}

// Late names excuse nothing else. What a connection needs besides them still
// ends it, and what the app says is what the guard does.
func TestLateNamesExcuseNothingElse(t *testing.T) {
	t.Run("no way out", func(t *testing.T) {
		in(t, func(w *world) {
			a := w.filtered()
			w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrNoAnswer })
			w.os.set(func(o *fakeOS) { o.broken["egressV4"] = platform.Finding{Status: "fail", ReasonCode: "NO_ANSWER"} })
			over := make(chan struct{})
			go func() { w.send(10*time.Second, 900, 9000); close(over) }()
			a.ask("health.run", set{"checks": []string{"dns"}, "revealExitIp": false})
			a.within(5*time.Second, "BLOCKED EGRESS_FAILED")
			time.Sleep(3 * time.Second) // the attempts begin, and hold everything back
			if w.os.now() != "closed" {
				t.Errorf("applications reach %q", w.os.now())
			}
			<-over
		})
	})
	t.Run("the wrong address", func(t *testing.T) {
		in(t, func(w *world) {
			a, x := w.ready(set{"failureMode": "strict", "dnsPolicy": "local-filter"})
			a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
			a.known(x)
			w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrNoAnswer })
			w.says("198.51.100.99", nil)
			stop, over := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(over)
				for {
					select {
					case <-stop:
						return
					default:
						w.send(time.Second, 900, 9000)
					}
				}
			}()
			a.ask("health.run", set{"checks": []string{"dns", "exitIp"}, "revealExitIp": false})
			a.within(15*time.Second, "BLOCKED EXIT_MISMATCH")
			if w.os.now() != "closed" {
				t.Errorf("applications reach %q", w.os.now())
			}
			close(stop)
			<-over
		})
	})
}

// Nothing but a handshake now and then. The quiet times between them do not add
// up to a dead exit.
func TestAHandshakeNowAndThenIsLife(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtered()
		n := len(a.states())
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrUnreachable })
		for range 20 {
			w.send(13*time.Second, 120, 0)
			w.os.set(func(o *fakeOS) { o.rx += 92 })
		}
		for _, s := range a.states()[n:] {
			if s != "CHECKING TUNNEL_SILENT" && s != "DEGRADED DNS_PROVIDER_UNREACHABLE" {
				t.Errorf("it said %s in %v", s, a.states()[n:])
				break
			}
		}
		if w.os.now() != "tunnel "+athens {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

// The exit dies while names are late already.
func TestExitDiesWhileNamesAreLate(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtered()
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrNoAnswer })
		over := make(chan struct{})
		go func() { w.send(time.Minute, 900, 9000); w.send(time.Minute, 120, 0); close(over) }()
		a.ask("health.run", set{"checks": []string{"dns"}, "revealExitIp": false})
		a.until("DEGRADED DNS_NO_ANSWER")
		time.Sleep(50 * time.Second)
		a.until("DEGRADED DNS_NO_ANSWER")
		time.Sleep(5 * time.Second)
		n := len(a.states())
		a.within(20*time.Second, "CHECKING TUNNEL_SILENT")
		a.cutFor("TUNNEL_LOST", n, 40*time.Second)
		<-over
	})
}

// A person who does nothing sends nothing, so only the questions of the check
// itself can tell that nobody answers.
func TestSilenceIsFoundWithoutTraffic(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtered()
		w.dns.set(func(d *fakeDNS) { d.checkErr = resolver.ErrUnreachable })
		n := len(a.states())
		a.within(2*time.Minute, "CHECKING TUNNEL_SILENT")
		a.cutFor("TUNNEL_LOST", n, 30*time.Second)
	})
}

// Patience is only for answers that do not come. A wrong one counts at once.
func TestWrongNamesCutALivingTunnel(t *testing.T) {
	for _, err := range []error{resolver.ErrValidation, resolver.ErrUntrusted, resolver.ErrFilter} {
		in(t, func(w *world) {
			a := w.filtered()
			w.dns.set(func(d *fakeDNS) { d.checkErr = err })
			over := make(chan struct{})
			go func() { w.send(10*time.Second, 900, 9000); close(over) }()
			a.ask("health.run", set{"checks": []string{"dns"}, "revealExitIp": false})
			a.within(3*time.Second, "BLOCKED DNS_UNAVAILABLE")
			<-over
		})
	}
}
