package enginetest

import (
	"errors"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
)

const service = "https://ip.example.org/"

func (w *world) says(v4 string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.address, w.addrErr = map[bool]netip.Addr{}, err
	if v4 != "" {
		w.address[true] = addr(v4)
	}
}

func (w *world) questions() int { w.mu.Lock(); defer w.mu.Unlock(); return w.asked }

// known makes the address the exit has now the expected one.
func (a *app) known(exit string) {
	a.w.t.Helper()
	a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
	a.connect("p1")
	if s := a.until("EXIT_ACTIVE"); s.ExitIP.Status != "observed" {
		a.w.t.Fatalf("address %s", s.ExitIP.Status)
	}
	x := a.ask("exits.confirmIp", set{"exitId": exit})
	if x["exitIpStatus"] != "verified" || a.snap().ExitIP.Status != "verified" {
		a.w.t.Fatalf("not confirmed: %v", x)
	}
}

func TestNobodyIsAskedWithoutConsent(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.connect("p1")
		time.Sleep(time.Hour)
		if r := a.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": true}); r["exitIpV4"] != nil {
			t.Errorf("address without consent: %v", r)
		}
		if w.questions() != 0 {
			t.Errorf("the service was asked %d times", w.questions())
		}
	})
}

// A service that does not answer never stops traffic. A wrong address does.
func TestAddressServiceFailsAndThenLies(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		flow := w.os.flows()
		w.says("", errors.New("no route"))
		a.within(10*time.Minute, "DEGRADED VERIFIER_UNREACHABLE")
		if !slices.Equal(w.os.flows(), flow) {
			t.Errorf("traffic was interrupted: %q", w.os.flows())
		}
		w.says("198.51.100.99", nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
		// It opens by itself once the address is right again.
		w.says("198.51.100.7", nil)
		a.within(5*time.Minute, "EXIT_ACTIVE")
		if slices.Contains(w.os.flows()[1:], "open") {
			t.Errorf("a gap: %q", w.os.flows())
		}
	})
}

// The route into the tunnel is proven for a family long before anybody knows
// that the exit carries it. The address service answers that as well.
func TestFamilyThatNobodyHasSeenAnswer(t *testing.T) {
	in(t, func(w *world) {
		w.os.set(func(o *fakeOS) {
			o.broken["egressV4"] = platform.Finding{Status: "pass", ReasonCode: "FAMILY_NOT_ANSWERED"}
			o.broken["egressV6"] = platform.Finding{Status: "pass", ReasonCode: "FAMILY_NOT_ANSWERED"}
		})
		a, _ := w.ready(nil)
		codes := func() (v4, v6 string) {
			for _, e := range a.snap().Evidence {
				code := e.Status
				if e.ReasonCode != nil {
					code += " " + *e.ReasonCode
				}
				switch e.Check {
				case "egressV4":
					v4 = code
				case "egressV6":
					v6 = code
				}
			}
			return v4, v6
		}
		a.wantOp(a.connect("p1"), "ok", "")
		if v4, v6 := codes(); v4 != "pass FAMILY_NOT_ANSWERED" || v6 != "pass FAMILY_NOT_ANSWERED" {
			t.Errorf("nobody was asked: %q %q", v4, v6)
		}
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		a.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": false})
		if v4, v6 := codes(); v4 != "pass" || v6 != "pass FAMILY_NOT_ANSWERED" {
			t.Errorf("the service saw IPv4: %q %q", v4, v6)
		}
		time.Sleep(3 * time.Minute) // regular checks in between do not forget it
		if v4, _ := codes(); v4 != "pass" {
			t.Errorf("three minutes later: %q", v4)
		}
		w.says("", errors.New("no route"))
		time.Sleep(time.Hour)
		if v4, _ := codes(); v4 != "pass FAMILY_NOT_ANSWERED" {
			t.Errorf("the service has been silent for an hour: %q", v4)
		}
	})
}

func TestWrongAddressAtTheStart(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		t.Run(mode, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": mode})
				a.known(x)
				a.op(a.ask("connection.disconnect", set{}))
				w.says("198.51.100.99", nil)
				flow := len(w.os.flows())
				if mode == "manual" {
					a.connect("p1")
					a.until("ERROR EXIT_MISMATCH")
					return
				}
				// allowUnverifiedExitIp is about a service that does not answer. It
				// never makes a wrong address right.
				a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1", "allowUnverifiedExitIp": true})), "error", "EXIT_MISMATCH")
				a.until("BLOCKED EXIT_MISMATCH")
				if got := w.os.flows()[flow:]; !slices.Equal(got, []string{"closed"}) {
					t.Errorf("applications could reach %q", got)
				}
			})
		})
	}
}

// Where the system cannot hold back only the applications, everything stops.
func TestWrongAddressWithoutHold(t *testing.T) {
	in(t, func(w *world) {
		w.os.caps["hold-until-verified"] = contracts.CapabilitiesItemsItem{Name: "hold-until-verified"}
		a, x := w.ready(set{"failureMode": "strict"})
		a.known(x)
		if w.os.count("Hold") != 0 {
			t.Fatal("a hold on a system that has none")
		}
		w.says("198.51.100.99", nil)
		a.within(10*time.Minute, "BLOCKED EXIT_MISMATCH")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
		time.Sleep(5 * time.Minute)
		a.until("BLOCKED EXIT_MISMATCH")
		w.says("198.51.100.7", nil)
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
	})
}

func TestProfileThatNeedsTheAddress(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"blockWithoutExitIp": true})
		a.addProfile("p2", nil)
		a.refused("connection.connect", set{"profileId": "p1"}, "PROFILE_UNSUPPORTED", "exit-ip-verifier")
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		a.refused("connection.connect", set{"profileId": "p1"}, "NO_SAFE_EXIT", "no-expected-ip")
		a.connect("p2")
		a.ask("exits.confirmIp", set{"exitId": x})
		a.op(a.ask("connection.disconnect", set{}))

		w.says("", errors.New("no route"))
		a.wantOp(a.connect("p1"), "error", "VERIFIER_UNREACHABLE")
		a.until("OFF VERIFIER_UNREACHABLE")
		// The person may go on without it, and everybody sees that.
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1", "allowUnverifiedExitIp": true})), "ok", "")
		a.until("DEGRADED EXIT_IP_UNCONFIRMED")
		a.op(a.ask("connection.disconnect", set{}))

		w.says("198.51.100.7", nil)
		a.wantOp(a.connect("p1"), "ok", "")
		a.until("EXIT_ACTIVE")
		// One missing answer changes nothing while the last one still counts.
		w.says("", errors.New("no route"))
		time.Sleep(7 * time.Minute)
		a.until("EXIT_ACTIVE")
		a.within(20*time.Minute, "BLOCKED VERIFIER_UNREACHABLE")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

// Consent that is taken back while the question is on its way: the answer
// counts for nothing and nobody is asked again.
func TestConsentWithdrawnDuringTheQuestion(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		a.connect("p1")
		a.until("EXIT_ACTIVE")
		n := w.questions()
		check := make(chan map[string]any)
		b := w.app(ann)
		go func() { check <- b.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": true}) }()
		time.Sleep(20 * time.Millisecond) // an answer takes 40
		if w.questions() != n+1 {
			t.Fatal("no question is on its way")
		}
		a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
		if r := <-check; r["exitIpV4"] != nil {
			t.Errorf("the late answer was used: %v", r)
		}
		time.Sleep(time.Hour)
		if s := a.snap(); s.ExitIP.Status != "not-configured" || s.State != "EXIT_ACTIVE" {
			t.Errorf("%s with address %s", s.State, s.ExitIP.Status)
		}
		if w.questions() != n+1 {
			t.Errorf("%d more questions after that", w.questions()-n-1)
		}
	})
}

// The answer for IPv6 is there and wrong, the one for IPv4 is still on its way,
// and in this moment the person switches the service off. What was heard counts.
func TestConsentWithdrawnBetweenTwoAnswers(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.both(nil)
		a.addProfile("p2", set{"failureMode": "strict"})
		a.wantOp(a.connect("p2"), "ok", "")
		a.until("EXIT_ACTIVE")
		w.mu.Lock()
		w.address[false] = addr("2001:db8:99::99")
		w.addrSlow = map[bool]time.Duration{true: time.Second}
		w.mu.Unlock()
		check := make(chan struct{})
		b := w.app(ann)
		go func() {
			b.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": false})
			close(check)
		}()
		time.Sleep(200 * time.Millisecond)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
		<-check
		a.within(secondQuestion, "BLOCKED EXIT_MISMATCH")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

func TestConsentWithdrawnFromAProfileThatNeedsIt(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.known(x)
		a.addProfile("p2", set{"failureMode": "strict", "blockWithoutExitIp": true})
		a.wantOp(a.connect("p2"), "ok", "")
		a.until("EXIT_ACTIVE")
		a.ask("preferences.patch", set{"exitIpVerifierUrl": nil})
		a.until("BLOCKED EXIT_IP_UNCONFIRMED")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
	})
}

func TestAddressIsShownOnlyOnRequest(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		a.connect("p1")
		if r := a.ask("health.run", set{"checks": []string{"exitIp"}}); r["exitIpV4"] != nil {
			t.Errorf("shown without asking: %v", r)
		}
		if r := a.ask("health.run", set{"checks": []string{"exitIp"}, "revealExitIp": true}); r["exitIpV4"] != "198.51.100.7" {
			t.Errorf("not shown: %v", r)
		}
		w.nowhere("198.51.100.7")
	})
}

func TestMovieAsksLessOften(t *testing.T) {
	for preset, most := range map[string]int{"none": 14, "movie": 4} {
		in(t, func(w *world) {
			a, _ := w.ready(set{"preset": preset})
			a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
			a.connect("p1")
			time.Sleep(time.Hour)
			if n := w.questions(); n > most || n < most-3 {
				t.Errorf("%s: %d questions in an hour", preset, n)
			}
		})
	}
}

// both makes an exit that declares an address of each family the expected one.
func (w *world) both(change set) (a *app, exit string) {
	w.t.Helper()
	w.address[false] = addr(ofExit6)
	w.start()
	a = w.app(ann)
	a.watch(true)
	exit = a.addExitWith("Athens", twoFamilies(wg(athens, "")))
	a.addProfile("p1", change)
	a.known(exit)
	return a, exit
}

func (w *world) only(v4 bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.address = map[bool]netip.Addr{v4: addr(map[bool]string{true: ofExit, false: ofExit6}[v4])}
}

func about(s contracts.Snapshot, check string) string {
	for _, e := range s.Evidence {
		if e.Check == check {
			return e.Status + " " + val(e.ReasonCode)
		}
	}
	return "none"
}

// An answer for one family says nothing about the other. What the exit declares
// and nobody confirms is not confirmed, and it says which one that is.
func TestOneFamilyDoesNotConfirmTheOther(t *testing.T) {
	for name, c := range map[string]struct {
		v4   bool
		code string
	}{"IPv6 is silent": {true, "IPV6_NOT_CONFIRMED"}, "IPv4 is silent": {false, "IPV4_NOT_CONFIRMED"}} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.both(nil)
				a.op(a.ask("connection.disconnect", set{}))
				w.only(c.v4)
				before := w.questions()
				a.wantOp(a.connect("p1"), "ok", "")
				s := a.snap() // at once, and not when an older proof runs out
				if say(s) != "DEGRADED VERIFIER_UNREACHABLE" || s.ExitIP.Status != "unreachable" || about(s, "exitIp") != "fail "+c.code {
					t.Errorf("%s with address %s, %s", say(s), s.ExitIP.Status, about(s, "exitIp"))
				}
				time.Sleep(time.Hour)
				if s = a.snap(); say(s) != "DEGRADED VERIFIER_UNREACHABLE" || about(s, "exitIp") != "fail "+c.code {
					t.Errorf("an hour later: %s, %s", say(s), about(s, "exitIp"))
				}
				if n := w.questions() - before; n > 2*(12+8) {
					t.Errorf("%d questions in an hour", n)
				}
				// Traffic goes on, and the right answer ends it.
				if w.os.now() == "closed" {
					t.Error("applications wait")
				}
				w.mu.Lock()
				w.address = map[bool]netip.Addr{true: addr(ofExit), false: addr(ofExit6)}
				w.mu.Unlock()
				a.within(6*time.Minute, "EXIT_ACTIVE")
			})
		})
	}
}

// A profile that stops without a confirmed address does not open for half of the
// answer, and does not stay open on it either.
func TestHalfAConfirmationOpensNothing(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.both(nil)
		a.addProfile("p2", set{"failureMode": "strict", "blockWithoutExitIp": true})
		a.op(a.ask("connection.disconnect", set{}))
		w.only(true)
		flow := len(w.os.flows())
		a.op(a.ask("connection.connect", set{"profileId": "p2"}))
		s := a.until("BLOCKED VERIFIER_UNREACHABLE")
		if about(s, "exitIp") != "fail IPV6_NOT_CONFIRMED" {
			t.Errorf("it says %s", about(s, "exitIp"))
		}
		if got := w.os.flows()[flow:]; !slices.Equal(got, []string{"closed"}) {
			t.Errorf("applications could reach %q", got)
		}
		w.mu.Lock()
		w.address[false] = addr(ofExit6)
		w.mu.Unlock()
		a.within(5*time.Minute, "EXIT_ACTIVE")
		// The last whole answer counts until it is too old, half of one does not
		// renew it.
		w.only(true)
		time.Sleep(7 * time.Minute)
		a.until("EXIT_ACTIVE")
		a.within(20*time.Minute, "BLOCKED VERIFIER_UNREACHABLE")
		if w.os.now() != "closed" {
			t.Errorf("applications reach %q", w.os.now())
		}
		// A person can still decide to go on without it, and everybody sees that.
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p2", "allowUnverifiedExitIp": true})), "ok", "")
		a.until("DEGRADED EXIT_IP_UNCONFIRMED")
	})
}

// The file of the exit declares IPv4 alone, or the exit carries nothing else.
// Then there is nothing to wait for.
func TestOneDeclaredFamilyIsEnough(t *testing.T) {
	for name, conf := range map[string]string{"routes both": twoFamilies(wg(athens, "")), "carries one": wg(athens, "")} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				w.start()
				a := w.app(ann)
				a.watch(true)
				x := a.addExitWith("Athens", conf)
				a.addProfile("p1", nil)
				a.known(x)
				time.Sleep(time.Hour)
				if s := a.snap(); say(s) != "EXIT_ACTIVE" || s.ExitIP.Status != "verified" {
					t.Errorf("%s with address %s", say(s), s.ExitIP.Status)
				}
			})
		})
	}
}
