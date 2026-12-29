//go:build !windows

package enginetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/speed"
	"github.com/train-cell/cavevpn/internal/telemetry"
)

const speedHost = "speed.example.net"

var libre = set{"kind": "librespeed", "url": "https://" + speedHost + "/backend/"}

// fast is a line with a server at its other end. A test on it takes 22 seconds.
// tunnel says whether what is measured shows up in the counters of the tunnel.
func (w *world) fast(tunnel bool) {
	n := func(f float64) *float64 { return &f }
	w.measure = func(ctx context.Context, report func(speed.Progress)) (speed.Numbers, error) {
		out := speed.Numbers{Idle: n(20), Jitter: n(1.5), DownLoaded: n(31), UpLoaded: n(42), Down: n(100), Up: n(20)}
		for i := range 22 {
			p := speed.Progress{Phase: speed.Latency, Percent: i * 50}
			in, sent := out.Received, out.Sent
			switch {
			case i >= 12:
				out.Sent += 2_500_000
				p.Phase, p.Percent, p.Mbps = speed.Upload, (i-12)*10, out.Up
			case i >= 2:
				out.Received += 12_500_000
				p.Phase, p.Percent, p.Mbps = speed.Download, (i-2)*10, out.Down
			}
			if tunnel {
				// The tunnel adds its own headers.
				w.os.set(func(o *fakeOS) { o.rx, o.tx = o.rx+uint64(out.Received-in)*105/100, o.tx+uint64(out.Sent-sent)*105/100 })
			}
			p.Bytes = out.Received + out.Sent
			report(p)
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
				return out, ctx.Err()
			}
		}
		return out, nil
	}
}

func (w *world) asksForSpeed() []speed.Server {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.servers)
}

func (a *app) speeds() contracts.SpeedResultsResponse {
	a.w.t.Helper()
	var r contracts.SpeedResultsResponse
	into(a.w.t, a.ask("speed.results", set{}), &r)
	return r
}

// speedNews is what the window was told about a test.
func (a *app) speedNews() (out []contracts.SpeedChangedEvent) {
	a.w.t.Helper()
	for _, b := range a.events("speed.changed") {
		var ev contracts.SpeedChangedEvent
		if err := json.Unmarshal(b, &ev); err != nil {
			a.w.t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

// noResult expects a test that ended without one, and says so to the window.
func (a *app) noResult(o contracts.Operation, reason string) {
	a.w.t.Helper()
	a.wantOp(o, "error", reason)
	news := a.speedNews()
	if last := news[len(news)-1]; last.Running != nil || last.Result != nil {
		a.w.t.Errorf("the window was told %+v", last)
	}
	if r := a.speeds(); r.Running != nil || len(r.Results) != 0 {
		a.w.t.Errorf("there is a result: %+v", r)
	}
}

// ways are the states in which a test can run, and what the result says.
var ways = map[string]struct {
	reach func(w *world, a *app)
	want  func(x string) contracts.SpeedResult
}{
	"off": {func(*world, *app) {}, func(string) contracts.SpeedResult { return contracts.SpeedResult{Way: "direct"} }},
	"local filters": {func(_ *world, a *app) {
		a.addProfile("f1", set{"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter"})
		a.wantOp(a.connect("f1"), "ok", "")
	}, func(string) contracts.SpeedResult { return contracts.SpeedResult{Way: "direct"} }},
	"paused": {func(_ *world, a *app) {
		a.connect("p1")
		a.wantOp(a.op(a.ask("connection.pause", set{"minutes": 5})), "ok", "")
	}, func(string) contracts.SpeedResult { return contracts.SpeedResult{Way: "direct"} }},
	"connected": {func(_ *world, a *app) { a.wantOp(a.connect("p1"), "ok", "") }, func(x string) contracts.SpeedResult {
		mode, profile := "DIRECT", "p1"
		return contracts.SpeedResult{Way: "tunnel", Mode: &mode, ExitID: &x, ProfileID: &profile}
	}},
}

func TestSpeedOfEveryWay(t *testing.T) {
	for name, c := range ways {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(nil)
				w.fast(name == "connected")
				a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
				c.reach(w, a)
				a.refused("speed.run", set{}, "CONFLICT", "SPEED_NO_SERVER")
				a.ask("preferences.patch", set{"speedServer": libre})
				time.Sleep(time.Hour / 60)
				if n := w.asksForSpeed(); len(n) != 0 {
					t.Fatalf("somebody was asked before the person pressed the button: %v", n)
				}
				a.speeds()
				started := a.ask("speed.run", set{})
				time.Sleep(9 * time.Second)
				a.refused("speed.run", set{}, "BUSY")
				if r := a.speeds().Running; r == nil || r.Phase != "download" || r.Mbps == nil || r.BytesUsed == 0 || r.OperationID != started["operationId"] {
					t.Errorf("in the middle it says %+v", r)
				}
				a.wantOp(a.op(started), "ok", "")

				want := c.want(x)
				all := a.speeds()
				if all.Running != nil || len(all.Results) != 1 {
					t.Fatalf("%+v", all)
				}
				r := all.Results[0]
				if r.Way != want.Way || val(r.Mode) != val(want.Mode) || val(r.ExitID) != val(want.ExitID) || val(r.ProfileID) != val(want.ProfileID) ||
					r.ServerHost != speedHost || r.ServerKind != "librespeed" || val(r.NetworkID) != "net-home" {
					b, _ := json.Marshal(r)
					t.Errorf("result %s", b)
				}
				if *r.DownMbps != 100 || *r.UpMbps != 20 || *r.IdleMs != 20 || *r.JitterMs != 1.5 || *r.DownLoadedMs != 31 || *r.UpLoadedMs != 42 || r.BytesUsed != 150_000_000 || r.ReasonCode != nil {
					t.Errorf("numbers %+v", r)
				}
				if n := w.asksForSpeed(); len(n) != 1 || n[0] != (speed.Server{Kind: "librespeed", URL: "https://" + speedHost + "/backend/", Far: want.Way == "direct"}) {
					t.Errorf("asked %v", n)
				}
				news := a.speedNews()
				if len(news) < 20 || news[0].Running == nil || news[0].Running.Mbps != nil || news[0].Running.Phase != "latency" {
					t.Fatalf("%d news, first %+v", len(news), news[0])
				}
				for i, n := range news {
					if last := i == len(news)-1; (n.Running == nil) != last || (n.Result != nil) != last {
						t.Errorf("news %d of %d: %+v", i, len(news), n)
					}
				}
			})
		})
	}
}

// Where nobody can say which way traffic takes, nothing is measured.
func TestSpeedNotNow(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre})
		release := w.holdAt("Activate")
		o := a.ask("connection.connect", set{"profileId": "p1"})
		a.until("CONNECTING")
		a.refused("speed.run", set{}, "BUSY")
		release()
		a.wantOp(a.op(o), "ok", "")
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		a.within(10*time.Minute, "BLOCKED TUNNEL_LOST")
		a.refused("speed.run", set{}, "CONFLICT", "SPEED_NOT_NOW")
		if n := w.asksForSpeed(); len(n) != 0 {
			t.Errorf("asked %v", n)
		}
	})
}

// A number that belongs to two ways belongs to none.
func TestSpeedAndTheWayChanges(t *testing.T) {
	cafe := platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"}
	for name, c := range map[string]struct {
		from string
		do   func(w *world, a *app)
	}{
		"somebody connects": {"off", func(_ *world, a *app) { a.ask("connection.connect", set{"profileId": "p1"}) }},
		"another network":   {"off", func(w *world, _ *app) { w.os.move(cafe) }},
		"another network and back": {"off", func(w *world, _ *app) {
			home := w.os.net
			w.os.move(cafe)
			time.Sleep(20 * time.Millisecond)
			w.os.move(home)
		}},
		"somebody disconnects": {"connected", func(_ *world, a *app) { a.ask("connection.disconnect", set{}) }},
		"somebody pauses":      {"connected", func(_ *world, a *app) { a.ask("connection.pause", set{"minutes": 5}) }},
		"the exit dies": {"connected", func(w *world, a *app) {
			w.os.set(func(o *fakeOS) { o.dead[athens] = true })
			a.ask("health.run", set{"checks": []string{"tunnel"}})
		}},
		"another network, tunnel": {"connected", func(w *world, _ *app) { w.os.move(cafe) }},
		"the computer sleeps": {"connected", func(w *world, _ *app) {
			w.os.emit(platform.EventSuspend)
			w.sleep(time.Hour)
			w.os.emit(platform.EventResume)
		}},
		"somebody ends the pause": {"paused", func(_ *world, a *app) { a.ask("connection.resume", set{}) }},
		"filters are turned off":  {"local filters", func(_ *world, a *app) { a.ask("connection.disconnect", set{}) }},
		"another exit":            {"connected", func(_ *world, a *app) { a.ask("connection.switch", set{"exitId": a.addExit("Berlin", berlin)}) }},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(nil)
				w.fast(c.from == "connected")
				a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
				ways[c.from].reach(w, a)
				a.ask("preferences.patch", set{"speedServer": libre})
				o := a.ask("speed.run", set{})
				time.Sleep(6 * time.Second)
				c.do(w, a)
				began := time.Now()
				a.noResult(a.op(o), "SPEED_WAY_CHANGED")
				if d := time.Since(began); d > 2*time.Second && name != "the exit dies" {
					t.Errorf("it went on for %v", d)
				}
			})
		})
	}
}

// The window pauses, measures and is closed. The pause runs out in the middle of
// the test: no number comes of it, and the connection is back by itself.
func TestSpeedInAPauseThatRunsOut(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre})
		ways["paused"].reach(w, a)
		time.Sleep(4*time.Minute + 45*time.Second)
		o := a.ask("speed.run", set{})
		_ = a.c.Close()
		time.Sleep(time.Minute)
		a = w.app(ann)
		a.until("EXIT_ACTIVE")
		var got contracts.Operation
		into(t, a.ask("operations.get", set{"operationId": o["operationId"]}), &got)
		a.wantOp(got, "error", "SPEED_WAY_CHANGED")
		if r := a.speeds(); r.Running != nil || len(r.Results) != 0 {
			t.Errorf("%+v", r)
		}
	})
}

// The state says "connected", and the tunnel carried less than was measured. So
// the server is reached beside it, for example at home. Trying again would end in
// the same way, so the reason is another one, and little data is spent on it.
func TestSpeedThatTheTunnelDidNotCarry(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.fast(false)
		a.connect("p1")
		a.ask("preferences.patch", set{"speedServer": libre})
		began := time.Now()
		a.noResult(a.op(a.ask("speed.run", set{})), "SPEED_BESIDE_VPN")
		if d := time.Since(began); d > 5*time.Second {
			t.Errorf("it took %v to see that", d)
		}

		// Other programs use the tunnel at the same time, so it shows only at the end.
		w.os.set(func(o *fakeOS) { o.rx += 1 << 30 })
		o := a.ask("speed.run", set{})
		time.Sleep(time.Second)
		w.os.set(func(o *fakeOS) { o.rx += 100_000_000 })
		a.noResult(a.op(o), "SPEED_BESIDE_VPN")
	})
}

func TestSpeedServerFails(t *testing.T) {
	for reason, err := range map[string]error{"SPEED_SERVER_FAILED": speed.ErrServer, "SPEED_SERVER_BUSY": speed.ErrBusy, "SPEED_OWN_NETWORK": speed.ErrNear, "NO_NETWORK": speed.ErrOffline} {
		in(t, func(w *world) {
			a, _ := w.ready(nil)
			w.measure = func(context.Context, func(speed.Progress)) (speed.Numbers, error) {
				return speed.Numbers{}, errors.Join(err, errors.New("dial tcp 198.51.100.7: some text"))
			}
			a.ask("preferences.patch", set{"speedServer": libre})
			a.noResult(a.op(a.ask("speed.run", set{})), reason)
			// The rest was measured. What is missing has a reason and is not zero.
			down := 80.0
			w.mu.Lock()
			w.measure = func(context.Context, func(speed.Progress)) (speed.Numbers, error) {
				return speed.Numbers{Down: &down, Received: 5, Why: errors.Join(err)}, nil
			}
			w.mu.Unlock()
			a.wantOp(a.op(a.ask("speed.run", set{})), "ok", "")
			if r := a.speeds().Results; len(r) != 1 || *r[0].DownMbps != 80 || r[0].UpMbps != nil || r[0].IdleMs != nil || val(r[0].ReasonCode) != reason {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestSpeedIsStopped(t *testing.T) {
	for name, stop := range map[string]func(w *world, a *app, op any){
		"by its button": func(_ *world, a *app, _ any) { time.Sleep(5 * time.Second); a.ask("speed.cancel", set{}) },
		"at once":       func(_ *world, a *app, _ any) { a.ask("speed.cancel", set{}) },
		"as an operation": func(_ *world, a *app, op any) {
			time.Sleep(5 * time.Second)
			a.ask("connection.cancel", set{"operationId": op})
		},
		"by choosing another one": func(_ *world, a *app, _ any) {
			time.Sleep(5 * time.Second)
			a.ask("preferences.patch", set{"speedServer": nil})
		},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(nil)
				b := w.app(bob)
				w.fast(false)
				a.ask("preferences.patch", set{"speedServer": libre})
				o := a.ask("speed.run", set{})
				b.ask("speed.cancel", set{}) // it is not theirs
				b.ask("preferences.patch", set{"speedServer": set{"kind": "cloudflare", "url": speed.CloudflareURL}})
				time.Sleep(time.Millisecond)
				if name != "at once" {
					time.Sleep(3 * time.Second)
					if a.speeds().Running == nil {
						t.Fatal("somebody else stopped it")
					}
				}
				stop(w, a, o["operationId"])
				end := a.op(o)
				if end.Result != "cancelled" {
					t.Errorf("it ended with %q", end.Result)
				}
				news := a.speedNews()
				if last := news[len(news)-1]; last.Running != nil || last.Result != nil || a.speeds().Running != nil || len(a.speeds().Results) != 0 {
					t.Errorf("the window was told %+v", last)
				}
				// The next one runs from the beginning.
				a.ask("preferences.patch", set{"speedServer": libre})
				a.wantOp(a.op(a.ask("speed.run", set{})), "ok", "")
			})
		})
	}
}

// The window can ask to stop before it knows that the test began. Whatever comes
// first, a stop that was answered with "ok" stops it, and no server is asked.
func TestSpeedIsStoppedWhileItBegins(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre})
		for i := range 40 {
			var o map[string]any
			begun := make(chan struct{})
			go func() { defer close(begun); o = a.ask("speed.run", set{}) }()
			for a.speeds().Running == nil {
				runtime.Gosched()
			}
			a.ask("speed.cancel", set{})
			<-begun
			if end := a.op(o); end.Result != "cancelled" {
				t.Fatalf("number %d ended with %q", i, end.Result)
			}
		}
		if r := a.speeds(); r.Running != nil || len(r.Results) != 0 {
			t.Errorf("%+v", r)
		}
		a.wantOp(a.op(a.ask("speed.run", set{})), "ok", "") // and the next one runs
	})
}

// A result names a server and a network, so only the account that measured
// hears of it.
func TestSpeedIsPersonal(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		b.watch(true)
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre})
		o := a.ask("speed.run", set{})
		time.Sleep(5 * time.Second)
		if r := b.speeds(); r.Running != nil {
			t.Error("somebody else sees the running test")
		}
		b.refused("speed.run", set{}, "CONFLICT", "SPEED_NO_SERVER")
		a.op(o)
		if r := b.speeds(); len(r.Results) != 0 || len(b.speedNews()) != 0 {
			t.Errorf("somebody else sees %+v and heard %d times of it", r, len(b.speedNews()))
		}
		if told := b.events("operation.progress"); len(told) != 0 {
			t.Errorf("somebody else hears that a test runs: %s", told)
		}
		id := o["operationId"]
		b.refused("operations.get", set{"operationId": id}, "NOT_FOUND", "")
		b.refused("connection.cancel", set{"operationId": id}, "NOT_FOUND", "")
	})
}

// The same goes for a comparison of exits. A connection belongs to the computer,
// so that is told to everybody.
func TestWhoHearsOfAnOperation(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		b := w.app(bob)
		b.watch(true)
		a.wantOp(a.op(a.ask("exits.measure", set{})), "ok", "")
		if told := b.events("operation.progress"); len(told) != 0 {
			t.Errorf("somebody else hears that exits are compared: %s", told)
		}
		a.connect("p1")
		told := b.events("operation.progress")
		if len(told) == 0 {
			t.Error("nobody else hears that the computer connects")
		}
		for _, ev := range told {
			if !strings.Contains(string(ev), `"type":"connect"`) {
				t.Errorf("somebody else hears %s", ev)
			}
		}
	})
}

func (w *world) remembers() {
	m := telemetry.New(telemetry.Options{Counters: &late{w: w}, ForgetSpeed: func() { w.eng.ForgetSpeed() }})
	w.modules, w.archive = []agentapi.Module{m}, m
}

// moody is an archive that cannot be read for a while.
type moody struct {
	engine.SpeedArchive
	fails *atomic.Bool
}

func (m moody) Speed(ctx context.Context) ([]speed.Kept, error) {
	if m.fails.Load() {
		return nil, errors.New("the disk is busy")
	}
	return m.SpeedArchive.Speed(ctx)
}

// The archive cannot be read right after a start. What is measured meanwhile
// neither replaces what is in it nor gets lost, and the newer one of a way wins.
func TestSpeedArchiveIsReadLate(t *testing.T) {
	in(t, func(w *world) {
		w.remembers()
		a, _ := w.ready(nil)
		a.ask("preferences.patch", set{"speedServer": libre, "historyEnabled": true})
		measure := func() string {
			t.Helper()
			a.wantOp(a.op(a.ask("speed.run", set{})), "ok", "")
			return a.speeds().Results[0].ResultID
		}
		w.fast(false)
		measure() // directly
		ways["connected"].reach(w, a)
		w.fast(true)
		inside := measure()

		w.stop()
		w.remembers()
		fails := &atomic.Bool{}
		fails.Store(true)
		w.archive = moody{w.archive, fails}
		w.start()
		time.Sleep(time.Second)
		a = w.app(ann)
		a.until("EXIT_ACTIVE")
		a.op(a.ask("connection.disconnect", set{}))
		w.fast(false)
		direct := measure()
		both := func(when string) {
			t.Helper()
			var ids []string
			for _, r := range a.speeds().Results {
				ids = append(ids, r.ResultID)
			}
			if !slices.Equal(ids, []string{direct, inside}) {
				t.Errorf("%s: %q instead of %q", when, ids, []string{direct, inside})
			}
		}
		fails.Store(false)
		both("read late")
		a = w.again()
		both("after a restart")
	})
}

// again starts a new agent on the same files.
func (w *world) again() *app {
	w.t.Helper()
	w.stop()
	w.remembers()
	w.start()
	time.Sleep(time.Second) // until it knows which network this is
	return w.app(ann)
}

// Results stay in memory. With history they are kept with it, under a key, and
// go with it.
func TestSpeedResultsAreKeptLikeHistory(t *testing.T) {
	in(t, func(w *world) {
		w.remembers()
		a, _ := w.ready(nil)
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre, "historyEnabled": false})
		measure := func() string {
			t.Helper()
			a.wantOp(a.op(a.ask("speed.run", set{})), "ok", "")
			return a.speeds().Results[0].ResultID
		}
		count := func(want int, when string) {
			t.Helper()
			if r := a.speeds(); len(r.Results) != want {
				t.Fatalf("%s there are %d results and not %d", when, len(r.Results), want)
			}
		}
		measure()
		count(1, "without history")
		if _, err := os.Stat(filepath.Join(w.dir, "telemetry", "history.db")); err == nil {
			t.Error("a file was made without consent")
		}
		a = w.again()
		count(0, "without history, after a restart")

		measure() // and nobody has agreed to keep this one, also not later
		a.ask("preferences.patch", set{"historyEnabled": true})
		ways["connected"].reach(w, a)
		w.fast(true)
		measure()
		a = w.again()
		count(1, "with one from before history and one from after it, after a restart")
		if a.speeds().Results[0].Way != "tunnel" {
			t.Error("the wrong one was kept")
		}
		a.op(a.ask("connection.disconnect", set{}))
		a.ask("history.clear", set{"scope": "metrics"})
		w.fast(false)

		measure()
		time.Sleep(time.Hour)
		second := measure()
		count(1, "after the second one of the same way")
		a = w.again()
		count(1, "with history, after a restart")
		if got := a.speeds().Results[0].ResultID; got != second {
			t.Error("the older one came back")
		}
		if r := w.app(bob).speeds(); len(r.Results) != 0 {
			t.Error("somebody else sees it after a restart")
		}
		for _, f := range []string{"telemetry/history.db", engine.JournalFile} {
			b, err := os.ReadFile(filepath.Join(w.dir, f))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte(speedHost)) || bytes.Contains(b, []byte("net-home")) || bytes.Contains(b, []byte(second)) {
				t.Errorf("%s can be read by whoever gets the file", f)
			}
		}

		a.ask("history.clear", set{"scope": "metrics"})
		count(0, "after deleting the history")
		a = w.again()
		count(0, "after deleting the history and a restart")

		measure()
		time.Sleep(7*24*time.Hour - time.Minute)
		count(1, "after almost seven days")
		time.Sleep(2 * time.Minute)
		count(0, "after seven days")
		a = w.again()
		count(0, "after seven days and a restart")
	})
}

// Somebody deletes the history while a result is on its way into it.
func TestSpeedAndDeletingAtTheSameTime(t *testing.T) {
	in(t, func(w *world) {
		w.remembers()
		a, _ := w.ready(nil)
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre, "historyEnabled": true})
		for i := range 12 {
			o := a.ask("speed.run", set{})
			time.Sleep(22*time.Second + time.Duration(i-6)*200*time.Microsecond)
			a.ask("history.clear", set{"scope": "metrics"})
			a.op(o)
			synctest.Wait()
			seen := len(a.speeds().Results)
			a = w.again()
			a.watch(true)
			if after := len(a.speeds().Results); after != seen {
				t.Errorf("%d results before the restart and %d after it", seen, after)
			}
			a.ask("history.clear", set{"scope": "metrics"})
		}
	})
}

// Diagnostics and the database must not say with whom somebody measures.
func TestSpeedServerStaysWithItsAccount(t *testing.T) {
	in(t, func(w *world) {
		w.remembers()
		a, _ := w.ready(nil)
		b := w.app(bob)
		w.fast(false)
		a.ask("preferences.patch", set{"speedServer": libre})
		a.op(a.ask("speed.run", set{}))
		p, _ := json.Marshal(a.ask("diagnostics.preview", set{}))
		if strings.Contains(string(p), speedHost) || strings.Contains(string(p), "librespeed") {
			t.Errorf("the report names the server: %s", p)
		}
		s, _ := json.Marshal(b.ask("service.status", set{}))
		if strings.Contains(string(s), speedHost) {
			t.Errorf("somebody else sees the server: %s", s)
		}
		a.refused("preferences.patch", set{"speedServer": set{"kind": "librespeed", "url": "http://" + speedHost}}, "INVALID_REQUEST")
		a.refused("preferences.patch", set{"speedServer": set{"kind": "cloudflare", "url": "https://" + speedHost}}, "INVALID_REQUEST")
		if got := a.ask("service.status", set{})["preferences"].(map[string]any)["speedServer"]; got == nil || got.(map[string]any)["url"] != libre["url"] {
			t.Errorf("a refused server took its place: %v", got)
		}
	})
}
