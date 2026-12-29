package enginetest

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
)

// TestLongStories plays random stories: two exits, three kinds of profiles, every
// kind of answer and everything that can happen to a computer, in any order and
// also at once.
//
//  1. Once an exit was heard wrong, applications do not reach it with a profile
//     that promises to stop, until the right answer to that same question.
//  2. Nobody says "blocked" while applications get through.
//  3. When everything is right again, it comes back.
//
// A normal run plays a few that are always the same. CAVEVPN_ALL=1 plays many
// new ones. A story that fails is named by its number, and CAVEVPN_STORY=number
// plays that one again.
func TestLongStories(t *testing.T) {
	const length = 40
	numbers := []uint64{1, 2, 3, 4}
	if os.Getenv("CAVEVPN_ALL") != "" {
		numbers = nil
		for range 300 {
			numbers = append(numbers, rand.Uint64())
		}
	}
	if n, err := strconv.ParseUint(os.Getenv("CAVEVPN_STORY"), 10, 64); err == nil {
		numbers = []uint64{n}
	}
	var blocked, open, heardWrong atomic.Int64
	t.Cleanup(func() {
		t.Logf("%d stories, looks: %d closed, %d open, %d wrong answers", len(numbers), blocked.Load(), open.Load(), heardWrong.Load())
		if !t.Failed() && (blocked.Load() == 0 || open.Load() == 0 || heardWrong.Load() == 0) {
			t.Error("these stories prove nothing")
		}
	})
	for _, number := range numbers {
		t.Run(fmt.Sprint(number), func(t *testing.T) {
			t.Parallel()
			in(t, func(w *world) {
				story(t, w, rand.New(rand.NewPCG(number, 6)), length, &blocked, &open, &heardWrong)
			})
		})
	}
}

func story(t *testing.T, w *world, r *rand.Rand, length int, blocked, open, heardWrong *atomic.Int64) {
	const berlin = "203.0.113.2:51820"
	w.address[false] = addr(ofExit6)
	w.start()
	a := w.app(ann)
	a.watch(true)
	ids := map[string]string{}
	ids[athens] = a.addExitWith("Athens", twoFamilies(wg(athens, "")))
	ids[berlin] = a.addExitWith("Berlin", twoFamilies(wg(berlin, "")))
	a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
	a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
	for at, x := range ids {
		a.addProfile("k"+at[10:11], set{"failureMode": "strict", "preferredExitId": x, "allowedExitIds": []string{x}})
		a.wantOp(a.connect("k"+at[10:11]), "ok", "")
		a.ask("exits.confirmIp", set{"exitId": x})
	}
	kinds := map[string]set{"strict": {"failureMode": "strict"}, "needs": {"blockWithoutExitIp": true}, "manual": {}}
	var profiles []string
	for _, k := range slices.Sorted(maps.Keys(kinds)) {
		for _, at := range []string{athens, berlin} {
			for _, dns := range []string{"local-filter", "tunnel"} {
				c := maps.Clone(kinds[k])
				c["preferredExitId"], c["allowedExitIds"], c["dnsPolicy"] = ids[at], []string{ids[at]}, dns
				profiles = append(profiles, a.addProfile(k+"-"+at[10:11]+"-"+dns[:3], c))
			}
		}
	}
	type asked struct{ exit, question string }
	var mu sync.Mutex
	since := map[asked]time.Time{}
	kind, settled := "strict", time.Now()
	w.mu.Lock()
	w.told = func(q string, v verdict) {
		if q != "address" && q != "address6" {
			return
		}
		w.os.mu.Lock()
		at := w.os.c.Tunnel
		w.os.mu.Unlock()
		mu.Lock()
		defer mu.Unlock()
		k := asked{at, q}
		switch _, ok := since[k]; {
		case v == right:
			delete(since, k)
		case v == wrong:
			heardWrong.Add(1)
			if !ok {
				since[k] = time.Now()
			}
		}
	}
	w.mu.Unlock()

	var steps []string
	bad := false
	complain := func(format string, args ...any) {
		if !bad {
			bad = true
			t.Errorf("%s\nafter %s", fmt.Sprintf(format, args...), strings.Join(steps[max(0, len(steps)-14):], "\n      "))
		}
	}
	look := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end) && !bad; time.Sleep(250 * time.Millisecond) {
			flows := w.os.flows()
			now := flows[len(flows)-1]
			if now == "closed" {
				blocked.Add(1)
				continue
			}
			open.Add(1)
			// A change that does not work goes back to the connection from before,
			// so what counts is the profile that is in use and not the one asked for.
			sn := a.snap()
			mu.Lock()
			if id := orNil(sn.ActiveProfileID, sn.RequestedProfileID); id != "" {
				if k := strings.SplitN(id, "-", 2)[0]; k != kind {
					kind, settled = k, time.Now()
				}
			}
			for k, at := range since {
				if kind != "manual" && now == "tunnel "+k.exit && time.Since(at) > secondQuestion+3*time.Second && time.Since(settled) > secondQuestion+3*time.Second {
					mu.Unlock()
					complain("%v after a wrong answer about %s applications reach %q with a profile that %s", time.Since(at), k.question, now, kind)
					mu.Lock()
				}
			}
			mu.Unlock()
			if s := say(a.snap()); strings.HasPrefix(s, "BLOCKED") && len(w.os.flows()) == len(flows) {
				complain("it says %s while applications reach %q", s, now)
			}
		}
	}
	still := false
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		for {
			select {
			case <-quit:
				return
			case <-time.After(time.Second):
			}
			w.os.set(func(o *fakeOS) {
				if o.tx += 900; !still {
					o.rx += 9000
				}
			})
		}
	}()
	names := []error{nil, nil, nil, resolver.ErrNoAnswer, resolver.ErrUnreachable, resolver.ErrFilter, resolver.ErrValidation}
	answer := func(v4, v6 string, err error) {
		w.mu.Lock()
		w.address = map[bool]netip.Addr{}
		if v4 != "" {
			w.address[true] = addr(v4)
		}
		if v6 != "" {
			w.address[false] = addr(v6)
		}
		w.probeErr = err
		w.mu.Unlock()
		w.dns.set(func(d *fakeDNS) { d.checkErr = err })
	}
	choose := func(s ...string) string { return s[r.IntN(len(s))] }
	connect := func(p string) {
		for range 5 {
			f := a.try("connection.connect", set{"profileId": p})
			if f.Error == nil {
				mu.Lock()
				kind, settled = strings.SplitN(p, "-", 2)[0], time.Now()
				mu.Unlock()
				return
			}
			if f.Error.ReasonCode != "STALE_REVISION" { // nothing changes then
				steps = append(steps, "refused "+f.Error.ReasonCode)
				return
			}
		}
		steps = append(steps, "refused as too old")
	}
	connect(profiles[len(profiles)-1])
	look(10 * time.Second)
	asks := true
	for i := 0; i < length && !bad; i++ {
		step := choose("answers", "answers", "answers", "answers", "network", "network", "standby", "agent", "killed", "computer", "exit gone", "exit back", "still", "moves", "service", "profile", "profile", "again", "off", "wait", "rule", "look")
		switch step {
		case "answers":
			v4, v6, err := choose(ofExit, ofSomebody, ""), choose(ofExit6, ofSomebody6, ""), names[r.IntN(len(names))]
			answer(v4, v6, err)
			step += fmt.Sprintf(" %q %q names %v", v4, v6, err)
		case "network":
			w.os.move(platform.NetworkInfo{ID: "net-" + choose("cafe", "home", "train", "hotel"), Kind: "wifi"})
		case "standby":
			w.os.emit(platform.EventSuspend)
			w.sleep(time.Duration(r.IntN(7200)) * time.Second)
			w.os.emit(platform.EventResume)
		case "agent":
			w.restart()
			a = w.app(ann)
		case "killed":
			w.crash()
			a = w.app(ann)
		case "computer":
			w.reboot()
			a = w.app(ann)
			mu.Lock()
			settled = time.Now()
			mu.Unlock()
		case "exit gone":
			at := choose(athens, berlin)
			w.os.set(func(o *fakeOS) { o.dead[at] = true })
			step += " " + at
		case "exit back":
			w.os.set(func(o *fakeOS) { clear(o.dead) })
		case "still":
			w.os.set(func(*fakeOS) { still = true })
		case "moves":
			w.os.set(func(*fakeOS) { still = false })
		case "service":
			asks = !asks
			a.try("preferences.patch", set{"exitIpVerifierUrl": map[bool]any{true: service, false: nil}[asks]})
			step += fmt.Sprint(" ", asks)
		case "profile":
			p := profiles[r.IntN(len(profiles))]
			connect(p)
			step += " " + p
		case "again":
			s := a.snap()
			if s.RequestedProfileID != nil {
				a.try("connection.connect", set{"profileId": *s.RequestedProfileID})
			}
		case "off":
			a.try("connection.disconnect", set{})
			look(5 * time.Second)
			connect(profiles[r.IntN(len(profiles))])
		case "wait":
			look(time.Duration(r.IntN(900)) * time.Second)
		case "rule":
			w.os.emit(platform.EventGuardTampered)
		case "look":
			a.try("health.run", set{"checks": []string{"dns", "exitIp"}, "revealExitIp": false})
		}
		steps = append(steps, fmt.Sprintf("%s [%s]", step, say(a.snap())))
		look([]time.Duration{0, 30 * time.Millisecond, time.Second, 20 * time.Second, 90 * time.Second, 6 * time.Minute}[r.IntN(6)])
	}
	if bad {
		return
	}
	// The end is good, or it was closed for nothing.
	answer(ofExit, ofExit6, nil)
	w.os.set(func(o *fakeOS) { still = false; clear(o.dead) })
	a.try("preferences.patch", set{"exitIpVerifierUrl": service})
	// An attempt of the person that began while names were wrong may still end
	// as off. So they press once, whenever it says so, and that has to do.
	pressed := false
	for end := time.Now().Add(12 * time.Minute); say(a.snap()) != "EXIT_ACTIVE"; look(time.Second) {
		if s := a.snap(); !pressed && (s.State == "OFF" || s.State == "ERROR") {
			connect(profiles[0])
			pressed = true
		}
		if time.Now().After(end) {
			complain("everything is right for 12 minutes, and it says %s", say(a.snap()))
			return
		}
	}
	if w.os.now() == "closed" {
		complain("it is active and closed")
	}
}

func orNil(ps ...*string) string {
	for _, p := range ps {
		if p != nil {
			return *p
		}
	}
	return ""
}
