package enginetest

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
)

// exchange gives an exit another configuration, under a new name as well.
func (a *app) exchange(exit, config string) map[string]any {
	a.w.t.Helper()
	return a.ask("exits.save", a.newVersion(exit, config))
}

func (a *app) newVersion(exit, config string) set {
	a.w.t.Helper()
	d := a.ask("exits.inspect", set{"format": "wireguard", "content": config, "replaceExitId": exit})
	return set{"handle": d["handle"], "replaceExitId": exit, "label": "Moved", "locationId": nil, "locationKind": "unknown", "costNote": nil}
}

// waits is the change that asks for its confirmation.
func (a *app) waits() string {
	a.w.t.Helper()
	p := a.snap().PendingConfirmation
	if p == nil {
		a.w.t.Fatal("nothing asks for a confirmation")
	}
	return p.ChangeID
}

func (a *app) label(exit string) string {
	a.w.t.Helper()
	for _, x := range a.ask("exits.list", set{})["items"].([]any) {
		if m := x.(map[string]any); m["exitId"] == exit {
			return m["label"].(string)
		}
	}
	return ""
}

func running(o *contracts.Operation) map[string]any {
	return map[string]any{"operationId": o.OperationID}
}

// The exit in use gets another server. However that ends, it is the one that a
// person confirmed or the one from before, its key is the only one that is
// kept, and applications reach nothing but these two tunnels in between.
func TestExitInUseIsExchanged(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		for _, end := range []string{"confirmed", "nobody answers", "taken back", "the service is restarted", "the service was killed", "the computer is started", "it never answers", "no way to it", "it dies while it is tried", "another exit is chosen", "disconnected"} {
			t.Run(mode+", "+end, func(t *testing.T) {
				in(t, func(w *world) {
					a, x := w.ready(set{"failureMode": mode})
					y := a.addExit("Cyprus", "203.0.113.3:51820")
					a.connect("p1")
					first := len(w.os.flows())
					switch end {
					case "it never answers":
						w.os.set(func(o *fakeOS) { o.dead[berlin] = true })
					case "no way to it":
						w.refuse(noWay, "Prepare")
					}
					saved := a.exchange(x, wg(berlin, ""))
					if saved["exitId"] != x || saved["label"] != "Moved" {
						t.Errorf("the answer is %v", saved)
					}
					o := a.op(running(a.snap().Operation))
					want, label, state := athens, "Athens", "EXIT_ACTIVE"
					switch end {
					case "it never answers", "no way to it":
						if o.Result != "error" {
							t.Errorf("it ended with %s", o.Result)
						}
						w.refuse(nil)
					default:
						a.wantOp(o, "ok", "")
						if got := w.os.now(); got != "tunnel "+berlin {
							t.Errorf("while it is tried applications reach %q", got)
						}
					}
					switch end {
					case "confirmed":
						a.ask("policy.confirm", set{"changeId": a.waits()})
						want, label = berlin, "Moved"
					case "nobody answers":
						time.Sleep(65 * time.Second)
					case "taken back":
						a.wantOp(a.op(a.ask("policy.rollback", set{"changeId": a.waits()})), "ok", "")
					case "the service is restarted":
						w.restart()
					case "the service was killed":
						w.crash()
					case "the computer is started":
						w.crash()
						w.reboot()
						if mode == "manual" {
							state = "OFF" // such a connection ends with the computer
						}
					case "it dies while it is tried":
						w.os.set(func(o *fakeOS) { o.dead[berlin] = true })
						w.os.emit(platform.EventTunnelLost)
						time.Sleep(65 * time.Second)
					case "another exit is chosen":
						a.wantOp(a.op(a.ask("connection.switch", set{"exitId": y})), "ok", "")
						want = "203.0.113.3:51820"
						time.Sleep(65 * time.Second)
					case "disconnected":
						a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
						state = "OFF"
						time.Sleep(65 * time.Second)
					}
					a = w.app(ann)
					a.within(2*time.Minute, state)
					time.Sleep(2 * time.Minute)
					reach := "tunnel " + want
					if state == "OFF" {
						reach = "open"
					}
					if got := w.os.now(); got != reach || a.snap().State != state {
						t.Errorf("it says %s, and applications reach %q", say(a.snap()), got)
					}
					if got := a.label(x); got != label {
						t.Errorf("the exit is %s", got)
					}
					flows := w.os.flows()[first:]
					if state == "OFF" {
						flows = flows[:len(flows)-1]
					}
					if mode == "strict" && slices.Contains(flows, "open") || slices.Contains(flows, "unguarded tunnel") {
						t.Errorf("a gap: %q", flows)
					}
					if mode == "manual" && end != "the computer is started" && slices.Contains(flows, "open") {
						t.Errorf("a gap: %q", flows)
					}
					if n := w.secrets.len(); n != 2 {
						t.Errorf("%d secrets for two exits", n)
					}
					if a.snap().PendingConfirmation != nil {
						t.Error("it still asks")
					}
					if state == "OFF" { // what is stored is what works
						a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "p1", "exitId": x})), "ok", "")
						if got := w.os.now(); got != "tunnel "+want {
							t.Errorf("the next connection goes to %q", got)
						}
					}
				})
			})
		}
	}
}

// Nobody confirmed the new server, and the way back is not there just now. The
// new one does not go on for that.
func TestUnconfirmedExitIsNotKept(t *testing.T) {
	for _, mode := range []string{"manual", "strict"} {
		t.Run(mode, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": mode})
				a.connect("p1")
				a.exchange(x, wg(berlin, ""))
				a.wantOp(a.op(running(a.snap().Operation)), "ok", "")
				w.refuse(noWay, "Prepare")
				time.Sleep(3 * time.Minute)
				if s := a.snap(); s.State != "BLOCKED" || w.os.now() != "closed" {
					t.Errorf("it says %s, and applications reach %q", say(s), w.os.now())
				}
				w.refuse(nil)
				a.within(3*time.Minute, "EXIT_ACTIVE")
				if got := w.os.now(); got != "tunnel "+athens {
					t.Errorf("applications reach %q", got)
				}
			})
		})
	}
}

// Somebody else's request is being worked on at the moment when the way back
// begins, so nothing can be stored yet. It leads to the old server all the same.
func TestWayBackDoesNotWaitForTheDatabase(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.addProfile("p2", set{"dnsPolicy": "local-filter"})
		w.os.set(func(o *fakeOS) {
			o.caps["local-filters"] = contracts.CapabilitiesItemsItem{Name: "local-filters", Requirements: []string{"unbound"}}
		})
		a.connect("p1")
		a.exchange(x, wg(berlin, ""))
		a.wantOp(a.op(running(a.snap().Operation)), "ok", "")
		time.Sleep(58 * time.Second)
		a.refused("connection.connect", set{"profileId": "p2"}, "PROFILE_UNSUPPORTED") // so the system is asked anew
		hold, asked := make(chan struct{}), atomic.Bool{}
		w.os.hook(func(_ context.Context, step string) error {
			switch {
			case step == "Capabilities" && !asked.Swap(true):
				<-hold
			case step == "Activate":
				close(hold) // by now it is decided where the way leads
			}
			return nil
		})
		a.try("connection.connect", set{"profileId": "p2"}) // the answer takes too long, and the work goes on
		<-hold
		w.os.hook(nil)
		time.Sleep(time.Minute)
		a.until("EXIT_ACTIVE")
		if got := w.os.now(); got != "tunnel "+athens || a.label(x) != "Athens" {
			t.Errorf("the exit is %s, and applications reach %q", a.label(x), got)
		}
	})
}

// A person confirms at the very moment when the minute is over. Whichever comes
// first, there is an exit with its key afterwards.
func TestConfirmedAtTheLastMoment(t *testing.T) {
	for _, early := range []time.Duration{0, time.Millisecond} {
		in(t, func(w *world) {
			a, x := w.ready(nil)
			a.connect("p1")
			var last time.Time // when the new tunnel was looked at, which is when the minute begins
			w.os.hook(func(_ context.Context, step string) error {
				if step == "Verify" {
					last = time.Now()
				}
				return nil
			})
			a.exchange(x, wg(berlin, ""))
			a.wantOp(a.op(running(a.snap().Operation)), "ok", "")
			w.os.hook(nil)
			change := a.waits()
			time.Sleep(time.Until(last.Add(time.Minute - early)))
			a.try("policy.confirm", set{"changeId": change})
			a.within(time.Minute, "EXIT_ACTIVE")
			time.Sleep(10 * time.Second)
			want := map[string]string{"Athens": athens, "Moved": berlin}[a.label(x)]
			if got := w.os.now(); got != "tunnel "+want || w.secrets.len() != 1 {
				t.Errorf("the exit is %s with %d secrets, and applications reach %q", a.label(x), w.secrets.len(), got)
			}
			a.op(a.ask("connection.disconnect", set{}))
			a.wantOp(a.connect("p1"), "ok", "")
		})
	}
}

// Both servers are known by name. Nobody can look one up while everything is
// closed, so the way back needs the address that was seen last.
func TestWayBackToAServerWithAName(t *testing.T) {
	for _, end := range []string{"confirmed", "nobody answers"} {
		t.Run(end, func(t *testing.T) {
			in(t, func(w *world) {
				w.lookup["a.example.com"], w.lookup["b.example.com"] = []netip.Addr{addr("203.0.113.1")}, []netip.Addr{addr("203.0.113.2")}
				w.start()
				a := w.app(ann)
				a.watch(true)
				x := a.addExit("Athens", "a.example.com:51820")
				a.addProfile("p1", set{"failureMode": "strict"})
				a.wantOp(a.connect("p1"), "ok", "")
				time.Sleep(time.Second)
				a.exchange(x, wg("b.example.com:51820", ""))
				a.wantOp(a.op(running(a.snap().Operation)), "ok", "")
				want := berlin
				if end == "confirmed" {
					a.ask("policy.confirm", set{"changeId": a.waits()})
				} else {
					want = athens
				}
				time.Sleep(2 * time.Minute)
				w.restart() // with everything closed, so only what was kept helps
				a = w.app(ann)
				a.within(time.Minute, "EXIT_ACTIVE")
				if got := w.os.now(); got != "tunnel "+want {
					t.Errorf("applications reach %q", got)
				}
				if n := w.secrets.len(); n != 2 {
					t.Errorf("%d secrets instead of a key and an address", n)
				}
			})
		})
	}
}

// Another request comes before anybody has begun with the exchange. Then nobody
// has tried the new server, and it is not kept.
func TestExchangeThatNeverBegan(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.connect("p1")
		begun, hold := make(chan struct{}, 9), make(chan struct{})
		w.os.hook(func(_ context.Context, step string) error {
			if step == "Verify" {
				begun <- struct{}{}
				<-hold
			}
			return nil
		})
		<-begun // a check that does not end when it is asked to
		a.exchange(x, wg(berlin, ""))
		o := a.ask("connection.disconnect", set{})
		w.os.hook(nil)
		close(hold)
		a.wantOp(a.op(o), "ok", "")
		time.Sleep(time.Second)
		if w.os.count("Activate") > 1 {
			t.Fatal("the exchange had begun, so this test shows nothing")
		}
		if a.label(x) != "Athens" || w.secrets.len() != 1 {
			t.Errorf("the exit is %s, with %d secrets", a.label(x), w.secrets.len())
		}
		a.wantOp(a.connect("p1"), "ok", "")
		if got := w.os.now(); got != "tunnel "+athens {
			t.Errorf("applications reach %q", got)
		}
	})
}

// While one change of an exit waits, nothing else about that exit changes, and
// where there is no connection to return to, nothing is tried.
func TestExchangeIsRefused(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		rename := set{"replaceExitId": x, "label": "Other", "locationId": nil, "locationKind": "unknown", "costNote": nil}
		a.connect("p1")

		noNames := strings.Replace(wg(berlin, ""), "DNS = 10.7.0.1\n", "", 1)
		if e := a.refused("exits.save", a.newVersion(x, noNames), "NO_SAFE_EXIT"); !slices.Contains(e.SafeParams["missing"].([]any), any("no-dns")) {
			t.Errorf("it lacks %v", e.SafeParams)
		}
		a.op(a.ask("connection.pause", set{"minutes": 5}))
		a.refused("exits.save", a.newVersion(x, wg(berlin, "")), "CONFLICT", "EXIT_IN_USE")
		a.op(a.ask("connection.resume", set{}))

		a.exchange(x, wg(berlin, ""))
		a.wantOp(a.op(running(a.snap().Operation)), "ok", "")
		for command, payload := range map[string]set{"exits.save": rename, "exits.confirmIp": {"exitId": x}} {
			a.refused(command, payload, "CONFLICT", "WAITS_FOR_CONFIRMATION")
		}
		a.refused("exits.save", a.newVersion(x, wg("203.0.113.3:51820", "")), "CONFLICT", "WAITS_FOR_CONFIRMATION")
		change := a.waits()
		a.ask("policy.confirm", set{"changeId": change})
		a.refused("policy.rollback", set{"changeId": change}, "NOT_FOUND") // its key is gone
		a.ask("exits.save", rename)
		a.until("EXIT_ACTIVE")
		if n := w.secrets.len(); n != 1 {
			t.Errorf("%d secrets for one exit", n)
		}
	})
}

// A server of one's own is known by the key that this computer made for it. When
// the first attempt with it fails, that key is still there for the next one.
func TestKeyOfThisComputerOutlivesAFailedExchange(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.connect("p1")
		public := a.ask("exits.deviceKey", set{})["publicKey"]
		_, server := key()
		file, _ := json.Marshal(set{"schemaVersion": 1, "role": "exit", "endpoint": berlin, "exitPublicKey": server, "devicePublicKey": public,
			"deviceAddresses": []string{"10.9.0.2/32"}, "allowedIps": []string{"0.0.0.0/0"}, "tunnelDns": []string{"10.9.0.1"}})
		try := func() contracts.Operation {
			d := a.ask("exits.inspect", set{"format": "cavevpn-exit", "content": string(file), "replaceExitId": x})
			a.ask("exits.save", set{"handle": d["handle"], "replaceExitId": x, "label": "Mine", "locationId": nil, "locationKind": "unknown", "costNote": nil})
			return a.op(running(a.snap().Operation))
		}
		w.os.set(func(o *fakeOS) { o.dead[berlin] = true })
		if o := try(); o.Result != "error" {
			t.Fatalf("it ended with %s", o.Result)
		}
		a.within(time.Minute, "EXIT_ACTIVE")
		w.os.set(func(o *fakeOS) { delete(o.dead, berlin) })
		a.wantOp(try(), "ok", "")
		a.ask("policy.confirm", set{"changeId": a.waits()})
		if n := w.secrets.len(); n != 1 {
			t.Errorf("%d secrets for one exit", n)
		}
		if again := a.ask("exits.deviceKey", set{})["publicKey"]; again == public {
			t.Error("the next server gets the same key")
		}
	})
}
