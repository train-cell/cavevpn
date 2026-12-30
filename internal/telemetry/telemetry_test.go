package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/speed"
)

// lab is a host with its own clock. Inside a synctest bubble time only moves
// when everybody waits.
type lab struct {
	agentapi.Host
	mu       sync.Mutex
	folder   string
	snapshot contracts.Snapshot
	history  bool
	hidden   bool
	began    time.Time
	offset   time.Duration // the wall clock was changed by this much
	ticks    []contracts.MetricsTickEvent

	reads    int
	answer   func(n int) (agentapi.Counters, error)
	rx, tx   uint64
	perRead  func(since time.Duration) uint64
	lastRead time.Time
}

func (l *lab) Snapshot() contracts.Snapshot { l.mu.Lock(); defer l.mu.Unlock(); return l.snapshot }
func (l *lab) Preferences() contracts.Preferences {
	l.mu.Lock()
	defer l.mu.Unlock()
	return contracts.Preferences{HistoryEnabled: l.history}
}
func (l *lab) Now() time.Time      { l.mu.Lock(); defer l.mu.Unlock(); return time.Now().Add(l.offset) }
func (l *lab) Mono() time.Duration { return time.Since(l.began) }
func (l *lab) DataDir() string     { return l.folder }
func (l *lab) Watched() bool       { l.mu.Lock(); defer l.mu.Unlock(); return !l.hidden }
func (l *lab) Publish(_ string, data any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ticks = append(l.ticks, data.(contracts.MetricsTickEvent))
}

func (l *lab) ReadCounters(context.Context) (agentapi.Counters, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reads++
	if l.answer != nil {
		return l.answer(l.reads)
	}
	since := time.Since(l.lastRead)
	l.lastRead = time.Now()
	if l.reads > 1 {
		l.rx += uint64(since.Seconds()) * 1000
		l.tx += uint64(since.Seconds()) * 100
	}
	up, age := true, 12*time.Second
	return agentapi.Counters{At: l.Mono(), InterfaceUp: &up, RxBytes: ptr(l.rx), TxBytes: ptr(l.tx),
		HandshakeAge: &age, SessionID: "a"}, nil
}

func state(name, desired string) contracts.Snapshot {
	s := contracts.Snapshot{SchemaVersion: 1, State: name, Desired: desired,
		Checks: contracts.SnapshotChecks{Tunnel: "unknown", DNS: "unknown", EgressV4: "unknown",
			EgressV6: "unsupported", Block: "unknown"}}
	if name == "EXIT_ACTIVE" {
		s.Checks = contracts.SnapshotChecks{Tunnel: "pass", DNS: "pass", EgressV4: "pass", EgressV6: "unsupported",
			Block: "pass"}
	}
	return s
}

func (l *lab) enter(m *Module, s contracts.Snapshot) {
	l.mu.Lock()
	l.snapshot = s
	l.mu.Unlock()
	m.Observe("connection.state", s)
	synctest.Wait()
}

func (l *lab) prefer(m *Module, history bool) {
	l.mu.Lock()
	l.history = history
	l.mu.Unlock()
	m.Observe("preferences.changed", nil)
	synctest.Wait()
}

func (l *lab) set(change func()) { l.mu.Lock(); defer l.mu.Unlock(); change() }

func (l *lab) count() int { l.mu.Lock(); defer l.mu.Unlock(); return l.reads }

func (l *lab) sent() []contracts.MetricsTickEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.ticks)
}

func newLab(t *testing.T) *lab {
	return &lab{folder: t.TempDir(), snapshot: state("OFF", "OFF"), began: time.Now()}
}

func (l *lab) start(t *testing.T, o Options) *Module {
	t.Helper()
	if o.Counters == nil {
		o.Counters = l
	}
	m := New(o)
	if err := m.Start(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	return m
}

func ask[T any](t *testing.T, m *Module, command string, payload any) T {
	t.Helper()
	out, fail := tryAsk[T](t, m, command, payload)
	if fail != nil {
		t.Fatalf("%s: %v", command, fail)
	}
	return out
}

func tryAsk[T any](t *testing.T, m *Module, command string, payload any) (T, *agentapi.Error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	answer, fail := m.Handlers()[command](t.Context(), agentapi.Call{Command: command, Payload: raw})
	if fail != nil {
		return out, fail
	}
	raw, err = json.Marshal(answer)
	if err != nil || json.Unmarshal(raw, &out) != nil {
		t.Fatalf("%s gave something that is not its response", command)
	}
	return out, nil
}

func window(t *testing.T, m *Module, w string) contracts.MetricSummary {
	t.Helper()
	return ask[contracts.MetricSummary](t, m, "metrics.summary", map[string]any{"window": w})
}

func find(t *testing.T, s contracts.MetricSummary, name string, labels map[string]any) contracts.MetricSummarySeriesItem {
	t.Helper()
	for _, item := range s.Series {
		fits := item.Name == name
		var has map[string]any
		if b, err := json.Marshal(item.Labels); err != nil || json.Unmarshal(b, &has) != nil {
			t.Fatal(err)
		}
		for k, v := range labels {
			fits = fits && has[k] == v
		}
		if fits {
			return item
		}
	}
	t.Fatalf("no series %s %v", name, labels)
	return contracts.MetricSummarySeriesItem{}
}

func total(item contracts.MetricSummarySeriesItem) (sum float64, gaps int) {
	for _, p := range item.Points {
		if p.Value == nil {
			gaps++
		} else {
			sum += *p.Value
		}
	}
	return sum, gaps
}

var rxExit = map[string]any{"direction": "rx", "leg": "exit"}

func TestTheDictionaryIsTheOneOfTheContract(t *testing.T) {
	var metric struct {
		Properties struct {
			Name   struct{ Enum []string }
			Labels struct {
				Properties map[string]struct{ Enum []string }
			}
		}
	}
	var sum struct {
		Properties struct {
			Series struct {
				Items struct {
					Properties struct {
						Labels struct {
							Properties map[string]struct{ Enum []string }
						}
					}
				}
			}
		}
	}
	var failure struct {
		Properties struct {
			ReasonCode struct{ Enum []string }
		}
	}
	for file, into := range map[string]any{"metric": &metric, "metric-summary": &sum, "error": &failure} {
		raw, err := os.ReadFile("../../packages/contracts/v1/" + file + ".schema.json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for _, s := range Catalog {
		seen[s.Metric.Name] = true
		var sent map[string]string
		if b, err := json.Marshal(labelsOf(s.Labels)); err != nil || json.Unmarshal(b, &sent) != nil || !maps.Equal(sent, s.Labels) && len(s.Labels)+len(sent) > 0 {
			t.Errorf("%s is sent with the labels %v instead of %v", s.Metric.Name, sent, s.Labels)
		}
		if !slices.Contains(metric.Properties.Name.Enum, s.Metric.Name) {
			t.Errorf("%s is not in the contract", s.Metric.Name)
		}
		for k, v := range s.Labels {
			if !slices.Contains(metric.Properties.Labels.Properties[k].Enum, v) {
				t.Errorf("%s has the label %s=%s", s.Metric.Name, k, v)
			}
			if !slices.Contains(sum.Properties.Series.Items.Properties.Labels.Properties[k].Enum, v) {
				t.Errorf("%s may not be sent with %s=%s", s.Metric.Name, k, v)
			}
		}
	}
	doc, err := os.ReadFile("../../docs/telemetry.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), fmt.Sprintf("make %d series", len(Catalog))) {
		t.Error("the documentation names another number of series")
	}
	for name := range seen {
		if !strings.Contains(string(doc), "| `"+name+"` |") {
			t.Errorf("%s is not documented", name)
		}
	}
	// What a failure is, when the number is missing and what to do, in both languages.
	for file, part := range map[string]string{"../../docs/telemetry.md": "### Failures and missing numbers", "../../docs/el/telemetry.md": "## Αποτυχίες και τιμές που λείπουν"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, table, _ := strings.Cut(string(b), part)
		for name := range seen {
			_, row, _ := strings.Cut(table, "| `"+name+"` | ")
			row, _, _ = strings.Cut(row, "\n")
			if cells := strings.Split(row, " | "); len(cells) != 3 || slices.Contains(cells, "") || cells[2] == " |" {
				t.Errorf("%s does not say what a failure and a missing value of %s is and what to do", file, name)
			}
		}
	}
	if len(seen) != len(metric.Properties.Name.Enum) {
		t.Errorf("the contract names %d metrics, the catalog has %d", len(metric.Properties.Name.Enum), len(seen))
	}
	if len(failure.Properties.ReasonCode.Enum) == 0 {
		t.Error("the contract names no reason codes")
	}
	for _, code := range failure.Properties.ReasonCode.Enum {
		if known(code) != code {
			t.Errorf("%s is missing", code)
		}
	}
}

func TestE10_01WithoutConsentNothingIsStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{})
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(10 * time.Minute)
		if sum, _ := total(find(t, window(t, m, "session"), "vpn_transfer_bytes_total", rxExit)); sum < 500_000 {
			t.Fatalf("the session counted %v bytes", sum)
		}
		day := window(t, m, "24h")
		if r := find(t, day, "vpn_transfer_bytes_total", rxExit).ReasonCode; day.HistoryEnabled || r == nil || *r != HistoryOff {
			t.Fatal("history claims to exist")
		}
		if err := m.Stop(); err != nil {
			t.Fatal(err)
		}
		if files, _ := os.ReadDir(l.folder); len(files) != 0 {
			t.Fatalf("files were left behind: %v", files)
		}
	})
}

func TestE10_02AResetIsAGapAndNeverASpike(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		values := []struct {
			rx      uint64
			session string
		}{{5000, "a"}, {10000, "a"}, {200, "a"}, {5200, "a"}, {1 << 40, "b"}, {1<<40 + 5000, "b"}}
		l.set(func() {
			l.answer = func(n int) (agentapi.Counters, error) {
				if n == 4 { // one reading fails
					return agentapi.Counters{}, errors.New("gone")
				}
				v := values[min(n, len(values))-1]
				return agentapi.Counters{RxBytes: &v.rx, SessionID: v.session}, nil
			}
		})
		m := l.start(t, Options{})
		defer m.Stop()
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(26 * time.Second)
		s := window(t, m, "session")
		rx := find(t, s, "vpn_transfer_bytes_total", rxExit)
		sum, gaps := total(rx)
		if sum != 10_000 || gaps == 0 {
			t.Fatalf("sum %v with %d gaps: %+v", sum, gaps, rx.Points)
		}
		if tx := find(t, s, "vpn_transfer_bytes_total", map[string]any{"direction": "tx", "leg": "exit"}); tx.Available {
			t.Fatal("a counter the system does not offer looks measured")
		}
		for _, p := range rx.Points {
			if p.Value != nil && (*p.Value < 0 || *p.Value > 5000) {
				t.Fatalf("impossible point %v", *p.Value)
			}
		}
	})
}

func TestSlowReadingsAreSpreadOverTheirTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.hidden = true })
		m := l.start(t, Options{})
		defer m.Stop()
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(5*time.Minute + time.Second)
		if l.count() != 11 {
			t.Fatalf("%d readings in five minutes without a window", l.count())
		}
		if len(l.sent()) != 0 {
			t.Fatal("numbers were sent although nobody looks")
		}
		s := window(t, m, "session")
		rx := find(t, s, "vpn_transfer_bytes_total", rxExit)
		for _, p := range rx.Points {
			// 1000 bytes a second, whatever the pace of the readings.
			if p.Value == nil || math.Abs(*p.Value/float64(s.ResolutionSeconds)-1000) > 1 {
				t.Fatalf("uneven point in %+v", rx.Points)
			}
		}
	})
}

// A reading covers up to 30 seconds. What it saw before the person agreed, or
// before the person deleted everything, stays out.
func TestNothingFromBeforeConsentOrDeletionIsStored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.hidden = true }) // a reading every 30 seconds
		m := l.start(t, Options{})
		defer m.Stop()
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		stored := func(want float64) {
			t.Helper()
			rx := find(t, window(t, m, "24h"), "vpn_transfer_bytes_total", rxExit)
			sum, seconds := 0.0, 0.0
			for _, p := range rx.Points {
				if p.Value != nil {
					sum += *p.Value
					if p.MeasuredSeconds == nil {
						seconds += 60 // the whole minute
					} else {
						seconds += *p.MeasuredSeconds
					}
				}
			}
			if math.Abs(sum-want*1000) > 1 || math.Abs(seconds-want) > 0.01 {
				t.Fatalf("%v bytes in %v seconds instead of %v seconds: %+v", sum, seconds, want, rx.Points)
			}
		}
		time.Sleep(50 * time.Second)
		l.prefer(m, true)
		stored(0)
		time.Sleep(11 * time.Second) // the reading in between looks back 30 seconds
		stored(10)
		time.Sleep(9 * time.Second) // 10 seconds after a reading
		ask[contracts.HistoryClearResponse](t, m, "history.clear", map[string]any{"scope": "metrics"})
		stored(0)
		time.Sleep(21 * time.Second)
		stored(20)
	})
}

// The traffic never changes, so no point may look slower than another one.
func TestAPartlyMeasuredPointSaysSo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history = true })
		m := l.start(t, Options{})
		defer m.Stop()
		time.Sleep(33*time.Minute + 2*time.Second) // in the middle of every kind of bucket
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(21 * time.Second)
		check := func(windows ...string) {
			t.Helper()
			for _, name := range windows {
				s := window(t, m, name)
				rx, partly := find(t, s, "vpn_transfer_bytes_total", rxExit), 0
				for _, p := range rx.Points {
					if p.Value == nil {
						continue
					}
					seconds := float64(s.ResolutionSeconds)
					if p.MeasuredSeconds != nil {
						partly++
						if seconds = *p.MeasuredSeconds; seconds <= 0 || seconds >= float64(s.ResolutionSeconds) {
							t.Fatalf("%s: %v of %d seconds", name, seconds, s.ResolutionSeconds)
						}
					}
					if math.Abs(*p.Value/seconds-1000) > 1 {
						t.Fatalf("%s: a point of %v in %v seconds: %+v", name, *p.Value, seconds, rx.Points)
					}
				}
				if len(rx.Points) == 0 || partly == 0 {
					t.Fatalf("%s: no partly measured point in %+v", name, rx.Points)
				}
				amounts := map[string]bool{}
				for _, c := range Catalog {
					amounts[c.Metric.Name] = c.Metric.Kind == Total
				}
				for _, item := range s.Series {
					for _, p := range item.Points {
						if p.MeasuredSeconds != nil && !amounts[item.Name] {
							t.Fatalf("%s: %s is a state and not an amount", name, item.Name)
						}
					}
				}
			}
		}
		check("session", "24h", "7d")
		time.Sleep(12 * time.Minute)
		l.enter(m, state("OFF", "OFF"))
		time.Sleep(20 * time.Minute)
		check("24h", "7d")
	})
}

func TestNothingRunsWhileNothingIsConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{})
		defer m.Stop()
		time.Sleep(10 * time.Hour)
		if l.count() != 0 {
			t.Fatalf("%d readings while off", l.count())
		}
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(time.Minute + time.Second)
		if l.count() != 13 {
			t.Fatalf("%d readings in a minute with a window", l.count())
		}
		l.enter(m, state("OFF", "OFF"))
		s := window(t, m, "session")
		if r := s.Series[0].ReasonCode; s.SessionStartedAt != nil || r == nil || *r != NoSession {
			t.Fatal("the numbers outlived their session")
		}
	})
}

// While a tunnel is being made there is nothing to read yet. The first traffic
// of a person comes right after that, and without a window the next reading
// would be half a minute away.
func TestTheFirstSecondsOfATunnelAreCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.hidden = true
		tunnel, bytes := "", uint64(0)
		l.answer = func(int) (agentapi.Counters, error) {
			if tunnel == "" {
				return agentapi.Counters{}, errors.New("no tunnel")
			}
			up := true
			return agentapi.Counters{InterfaceUp: &up, RxBytes: ptr(bytes), TxBytes: ptr(bytes), SessionID: tunnel}, nil
		}
		m := l.start(t, Options{})
		defer m.Stop()
		add := func(n uint64) { l.set(func() { bytes += n }) }
		l.enter(m, state("CONNECTING", "DIRECT"))
		time.Sleep(4 * time.Second)
		l.set(func() { tunnel, bytes = "a", 500 }) // the handshake and the checks
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(time.Second)
		add(7000)
		time.Sleep(31 * time.Second)
		rx := map[string]any{"direction": "rx", "leg": "exit"}
		if sum, _ := total(find(t, window(t, m, "session"), "vpn_transfer_bytes_total", rx)); math.Abs(sum-7000) > 5 { // every point is rounded
			t.Errorf("%v of 7000 bytes", sum)
		}

		// Another exit brings another tunnel, without a gap in the state.
		next := state("EXIT_ACTIVE", "DIRECT")
		next.ActiveExitID = ptr("other")
		l.set(func() { tunnel, bytes = "b", 300 })
		l.enter(m, next)
		add(2000)
		time.Sleep(31 * time.Second)
		if sum, _ := total(find(t, window(t, m, "session"), "vpn_transfer_bytes_total", rx)); math.Abs(sum-9000) > 10 {
			t.Errorf("%v of 9000 bytes after the switch", sum)
		}

		// Other news about the same tunnel start no extra reading.
		time.Sleep(time.Second)
		before := l.count()
		for range 20 {
			l.enter(m, next)
		}
		if n := l.count() - before; n != 0 {
			t.Errorf("%d extra readings", n)
		}
	})
}

// The resolver starts after the tunnel, so the first reading knows nothing about
// names. That must not cost the readings after it: the questions of the first
// half minute would be lost, and the number missing for a whole one. The same
// goes for the packets that the guard drops.
func TestTheFirstQuestionsAreCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.hidden = true
		var asked, blocked, dropped *uint64
		l.answer = func(int) (agentapi.Counters, error) {
			up := true
			return agentapi.Counters{InterfaceUp: &up, SessionID: "a", DNSQueries: asked, DNSBlocked: blocked, FirewallDrops: dropped}, nil
		}
		m := l.start(t, Options{})
		defer m.Stop()
		l.enter(m, state("CONNECTING", "DIRECT"))
		time.Sleep(100 * time.Millisecond)
		l.set(func() { asked, blocked, dropped = ptr(uint64(2)), ptr(uint64(0)), ptr(uint64(4)) })
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(time.Second)
		l.set(func() { asked, blocked, dropped = ptr(uint64(42)), ptr(uint64(25)), ptr(uint64(11)) })
		time.Sleep(31 * time.Second)
		s := window(t, m, "session")
		for name, want := range map[string]float64{"vpn_dns_queries_total": 40, "vpn_dns_blocked_total": 25, "vpn_firewall_drops_total": 7} {
			if sum, _ := total(find(t, s, name, nil)); math.Abs(sum-want) > 0.5 {
				t.Errorf("%s: %v of %v", name, sum, want)
			}
		}
		// While the resolver starts again nothing is known, and nothing is made up.
		l.set(func() { asked, blocked = nil, nil })
		time.Sleep(30 * time.Second)
		l.set(func() { asked, blocked = ptr(uint64(1000)), ptr(uint64(500)) })
		time.Sleep(61 * time.Second)
		if sum, _ := total(find(t, window(t, m, "session"), "vpn_dns_blocked_total", nil)); math.Abs(sum-25) > 0.5 {
			t.Errorf("%v blocked names after a gap", sum)
		}
	})
}

func TestE10_03ClocksThatJump(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 2000-01-01 is where the bubble begins; move close to the hour that
		// disappears in Athens when summer time starts.
		athens, err := time.LoadLocation("Europe/Athens")
		if err != nil {
			t.Skip("no time zones here")
		}
		l := newLab(t)
		l.set(func() { l.history = true })
		l.set(func() { l.offset = time.Date(2027, 3, 28, 2, 55, 0, 0, athens).Sub(time.Now()) })
		m := l.start(t, Options{})
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(10*time.Minute + time.Second)
		day := find(t, window(t, m, "24h"), "vpn_transfer_bytes_total", rxExit)
		if sum, gaps := total(day); gaps != 0 || math.Abs(sum-600_000) > 6_000 {
			t.Fatalf("summer time made a hole: %v bytes, %d gaps", sum, gaps)
		}
		if day.Points[0].At != "2027-03-28T00:55:00Z" {
			t.Fatalf("not a UTC bucket: %s", day.Points[0].At)
		}

		// Somebody sets the clock back by half an hour.
		l.set(func() { l.offset -= 30 * time.Minute })
		// Long enough to reach the minutes that were already written once.
		time.Sleep(35 * time.Minute)
		now := l.Now()
		for _, w := range []string{"session", "24h"} {
			item := find(t, window(t, m, w), "vpn_transfer_bytes_total", rxExit)
			for i, p := range item.Points {
				at, _ := time.Parse(time.RFC3339, p.At)
				if at.After(now) {
					t.Fatalf("%s has a point in the future: %s, now %s", w, p.At, now)
				}
				if i > 0 && p.At <= item.Points[i-1].At {
					t.Fatalf("%s goes backwards at %s", w, p.At)
				}
				res := float64(window(t, m, w).ResolutionSeconds)
				if p.Value != nil && *p.Value > 1001*res {
					t.Fatalf("%s counts traffic twice: %v in %v s", w, *p.Value, res)
				}
			}
		}

		// Sleep: the wall clock moves on, the monotonic one does not.
		before, _ := total(find(t, window(t, m, "session"), "vpn_transfer_bytes_total", rxExit))
		slept := l.Now()
		l.set(func() { l.offset += 2 * time.Hour })
		time.Sleep(time.Minute)
		item := find(t, window(t, m, "session"), "vpn_transfer_bytes_total", rxExit)
		if after, _ := total(item); after-before > 61_000 {
			t.Fatalf("sleep was measured: %v bytes more", after-before)
		}
		for i, p := range item.Points {
			at, _ := time.Parse(time.RFC3339, p.At)
			if p.Value != nil && at.After(slept.Add(time.Minute)) && at.Before(slept.Add(119*time.Minute)) {
				t.Fatalf("a value at %s, in the middle of sleep", p.At)
			}
			if at.After(slept) && i > 0 && item.Points[i-1].Value != nil && p.Value != nil && at.After(slept.Add(2*time.Hour)) &&
				item.Points[i-1].At < stamp(slept.Add(time.Minute)) {
				t.Fatal("no gap where the computer slept")
			}
		}
		m.Stop()
	})
}

func TestE10_04MissingPartsAreNamedAndNothingIsDividedByZero(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		var queries, blocked *uint64
		l.set(func() {
			l.answer = func(int) (agentapi.Counters, error) {
				grow := func(p *uint64, by uint64) *uint64 {
					if p == nil {
						return nil
					}
					*p += by
					return ptr(*p)
				}
				return agentapi.Counters{DNSQueries: grow(queries, 100), DNSBlocked: grow(blocked, 25), SessionID: "a"}, nil
			}
		})
		m := l.start(t, Options{})
		defer m.Stop()
		phase := func(q, b *uint64) contracts.MetricSummary {
			l.enter(m, state("OFF", "OFF"))
			l.mu.Lock()
			queries, blocked = q, b
			l.mu.Unlock()
			l.enter(m, state("LOCAL_FILTERS", "LOCAL_FILTERS"))
			time.Sleep(3 * time.Minute)
			return window(t, m, "session")
		}
		s := phase(ptr(uint64(0)), ptr(uint64(0)))
		if !s.DNS.Available || *s.DNS.BlockedRatio != 0.25 {
			t.Fatalf("both counters: %+v", s.DNS)
		}
		s = phase(ptr(uint64(0)), nil)
		if s.DNS.Available || s.DNS.BlockedRatio != nil {
			t.Fatalf("without blocked: %+v", s.DNS)
		}
		if q := find(t, s, "vpn_dns_queries_total", nil); !q.Available {
			t.Fatal("the counter that exists disappeared with the other")
		}
		if b := find(t, s, "vpn_dns_blocked_total", nil); b.Available || *b.ReasonCode != NotMeasured {
			t.Fatal("a missing counter looks measured")
		}
		if s.Latency.P50Ms != nil || s.Latency.Enough || s.Latency.SampleCount != 0 {
			t.Fatalf("latency out of nothing: %+v", s.Latency)
		}
		l.set(func() {
			l.answer = func(int) (agentapi.Counters, error) {
				return agentapi.Counters{DNSQueries: ptr(uint64(7)), DNSBlocked: ptr(uint64(0)), SessionID: "a"}, nil
			}
		})
		s = phase(nil, nil)
		if !s.DNS.Available || *s.DNS.Queries != 0 || s.DNS.BlockedRatio != nil {
			t.Fatalf("no questions at all: %+v", s.DNS)
		}
	})
}

const canary = "canary-7f3a.example"

func TestE10_05NothingPersonalCanEnter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history = true })
		l.set(func() {
			l.answer = func(n int) (agentapi.Counters, error) {
				if n%5 == 0 {
					return agentapi.Counters{}, errors.New("cannot reach " + canary)
				}
				up := true
				return agentapi.Counters{InterfaceUp: &up, RxBytes: ptr(uint64(n) * 9), SessionID: canary}, nil
			}
		})
		m := l.start(t, Options{Status: func() contracts.ServiceStatus {
			return contracts.ServiceStatus{AgentVersion: canary, Platform: canary, Resolver: canary,
				SecretStore: canary, Storage: canary}
		}})
		bad := state("EXIT_ACTIVE", "DIRECT")
		text := canary
		bad.ActiveExitID, bad.ActiveProfileID, bad.ReasonCode = &text, &text, &text
		bad.FiltersActive = []string{canary, "ads"}
		bad.Checks.DNS = canary
		bad.Evidence = []contracts.SnapshotEvidenceItem{{Check: canary, Status: canary, ReasonCode: &text}}
		bad.Operation = &contracts.Operation{OperationID: canary, Type: "connect", Result: "pending", Generation: 3}
		l.enter(m, bad)
		for _, name := range []string{"DEGRADED", "BLOCKED", "EXIT_ACTIVE", canary, "ERROR"} {
			next := bad
			next.State, next.Operation = name, nil
			l.enter(m, next)
			time.Sleep(20 * time.Second)
		}
		m.ObserveProbe(agentapi.Probe{Check: canary, Outcome: canary, Duration: time.Second})
		m.ObserveProbe(agentapi.Probe{Check: "dns", Outcome: canary, Duration: time.Second})
		m.Observe(canary, canary)
		m.Observe("operation.progress", contracts.Operation{Generation: 3, Result: "error", ReasonCode: &text})
		m.Observe("policy.settled", map[string]any{"changeId": canary, "outcome": "rolled-back"})
		time.Sleep(3 * time.Minute)

		var out strings.Builder
		for _, w := range []string{"session", "24h", "7d"} {
			raw, _ := json.Marshal(window(t, m, w))
			out.Write(raw)
		}
		p := ask[contracts.DiagnosticsPreview](t, m, "diagnostics.preview", map[string]any{"includeRecentCodes": true})
		raw, _ := json.Marshal(p)
		out.Write(raw)
		saved := ask[contracts.DiagnosticsSaveResponse](t, m, "diagnostics.save", map[string]any{"previewId": p.PreviewID})
		out.WriteString(saved.FileName + saved.Content)
		raw, _ = json.Marshal(l.sent())
		out.Write(raw)
		_, fail := tryAsk[any](t, m, "diagnostics.save", map[string]any{"previewId": canary})
		out.WriteString(fail.Error())
		if err := m.Stop(); err != nil {
			t.Fatal(err)
		}
		files, _ := os.ReadDir(l.folder)
		if len(files) == 0 {
			t.Fatal("the test needs a history file to look into")
		}
		for _, f := range files {
			raw, err := os.ReadFile(filepath.Join(l.folder, f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			out.Write(raw)
		}
		if strings.Contains(out.String(), "canary") || strings.Contains(out.String(), "7f3a") {
			t.Fatal("a name reached an output")
		}
		if !strings.Contains(saved.Content, "SETTINGS_ROLLED_BACK") || !strings.Contains(saved.Content, `"other"`) {
			t.Fatalf("the report lost what it may contain: %s", saved.Content)
		}
	})
}

func TestReportsExpireAndAreSavedAsShown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{})
		defer m.Stop()
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		l.enter(m, state("BLOCKED", "DIRECT"))
		preview := func(codes bool) contracts.DiagnosticsPreview {
			return ask[contracts.DiagnosticsPreview](t, m, "diagnostics.preview", map[string]any{"includeRecentCodes": codes})
		}
		has := func(p contracts.DiagnosticsPreview) bool {
			return slices.ContainsFunc(p.Fields, func(f contracts.DiagnosticsPreviewFieldsItem) bool { return f.Name == "recentCode" })
		}
		p := preview(true)
		if !has(p) || has(preview(false)) {
			t.Fatal("recent codes appear only when asked for")
		}
		l.enter(m, state("OFF", "OFF"))
		saved := ask[contracts.DiagnosticsSaveResponse](t, m, "diagnostics.save", map[string]any{"previewId": p.PreviewID})
		if int64(len(saved.Content)) != p.ByteSize {
			t.Fatalf("%d bytes were shown, %d saved", p.ByteSize, len(saved.Content))
		}
		for _, f := range p.Fields {
			if !strings.Contains(saved.Content, f.Name) {
				t.Fatalf("%s was shown and not saved", f.Name)
			}
		}
		time.Sleep(10 * time.Minute)
		if _, fail := tryAsk[any](t, m, "diagnostics.save", map[string]any{"previewId": p.PreviewID}); fail == nil || fail.Code != "NOT_FOUND" {
			t.Fatalf("an old report could still be saved: %v", fail)
		}
		time.Sleep(time.Second)
		if has(preview(true)) {
			t.Fatal("codes are kept longer than ten minutes")
		}
	})
}

func TestHistorySurvivesARestartAndExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history, l.hidden = true, true })
		l.set(func() { l.snapshot = state("EXIT_ACTIVE", "DIRECT") })
		m := l.start(t, Options{})
		for range 30 {
			m.ObserveProbe(agentapi.Probe{Check: "egressV4", Outcome: "ok", Duration: 40 * time.Millisecond})
		}
		time.Sleep(30 * time.Minute)
		m.Stop()

		m = l.start(t, Options{})
		day := window(t, m, "24h")
		sum, _ := total(find(t, day, "vpn_transfer_bytes_total", rxExit))
		if math.Abs(sum-1_800_000) > 40_000 {
			t.Fatalf("%v bytes after a restart", sum)
		}
		if p := day.Latency; !p.Enough || p.SampleCount != 30 || math.Abs(*p.P50Ms-40) > 5 {
			t.Fatalf("latency after a restart: %+v", p)
		}
		if info, err := os.Stat(filepath.Join(l.folder, historyFile)); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("the file is open to others: %v %v", info, err)
		}
		l.enter(m, state("OFF", "OFF"))
		time.Sleep(26 * time.Hour)
		if find(t, window(t, m, "24h"), "vpn_transfer_bytes_total", rxExit).Available {
			t.Fatal("minutes are kept for more than a day")
		}
		week := window(t, m, "7d")
		if got, _ := total(find(t, week, "vpn_transfer_bytes_total", rxExit)); math.Abs(got-sum) > 1 || week.ResolutionSeconds != 3600 {
			t.Fatalf("the hours hold %v bytes of %v", got, sum)
		}
		time.Sleep(7 * 24 * time.Hour)
		var left int
		m.disk.Lock()
		err := m.store.db.QueryRow("SELECT count(*) FROM bucket").Scan(&left)
		m.disk.Unlock()
		if err != nil || left != 0 {
			t.Fatalf("%d rows are older than a week (%v)", left, err)
		}
		m.Stop()
	})
}

// Results of speed tests lie in the same file. They leave it after a week by
// themselves, also when nobody measures or looks any more, and while history is
// off. Without consent nothing gets in.
func TestSpeedResultsExpireWithTheHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{})
		defer m.Stop()
		keep := func() error {
			return m.KeepSpeed(t.Context(), func() []speed.Kept { return []speed.Kept{{At: l.Now(), Data: []byte("sealed")}} })
		}
		if keep() == nil {
			t.Error("it was stored without consent")
		}
		if size, names := onlyHistory(t, l.folder); size != 0 {
			t.Errorf("there are files without consent: %v", names)
		}
		l.prefer(m, true)
		if err := keep(); err != nil {
			t.Fatal(err)
		}
		l.prefer(m, false)
		if keep() == nil {
			t.Error("it was stored after history had been turned off")
		}
		time.Sleep(6 * 24 * time.Hour)
		if rows, err := m.Speed(t.Context()); err != nil || len(rows) != 1 || string(rows[0].Data) != "sealed" {
			t.Fatalf("after six days: %v %v", rows, err)
		}
		time.Sleep(26 * time.Hour)
		m.disk.Lock()
		defer m.disk.Unlock()
		left := -1
		if err := m.store.db.QueryRow("SELECT count(*) FROM speed").Scan(&left); err != nil || left != 0 {
			t.Errorf("%d results are older than a week (%v)", left, err)
		}
	})
}

func onlyHistory(t *testing.T, folder string) (size int64, names []string) {
	t.Helper()
	files, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if info, err := f.Info(); err == nil {
			size += info.Size()
			names = append(names, f.Name())
		}
	}
	return size, names
}

func TestE10_06TheQuotaHoldsAndDeletingWorksWhileCollecting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history = true })
		m := New(Options{Counters: l, ClearAudit: func(context.Context) error { return nil }})
		m.limit = 160 << 10
		if err := m.Start(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		defer m.Stop()
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		grown := int64(0)
		for range 20 {
			time.Sleep(time.Hour)
			size, _ := onlyHistory(t, l.folder)
			if size > m.limit {
				t.Fatalf("%d bytes with a limit of %d", size, m.limit)
			}
			grown = max(grown, size)
		}
		if grown < m.limit*3/8 { // the other half is for the journal
			t.Fatalf("the test never came near the limit: %d", grown)
		}
		if got := find(t, window(t, m, "7d"), "vpn_transfer_bytes_total", rxExit); !got.Available || len(got.Points) < 19 {
			t.Fatalf("the hours were lost to the quota: %d", len(got.Points))
		}

		// Delete while readings arrive.
		var wait sync.WaitGroup
		for range 4 {
			wait.Go(func() {
				for range 20 {
					time.Sleep(7 * time.Second)
					ask[contracts.HistoryClearResponse](t, m, "history.clear", map[string]any{"scope": "metrics"})
				}
			})
		}
		wait.Wait()
		if m.broken.Load() {
			t.Fatal("deleting broke the module")
		}
		cleared := ask[contracts.HistoryClearResponse](t, m, "history.clear", map[string]any{"scope": "all"})
		if !slices.Equal(cleared.Cleared, []string{"metrics", "audit"}) {
			t.Fatalf("cleared %v", cleared.Cleared)
		}
		if _, names := onlyHistory(t, l.folder); len(names) != 0 {
			t.Fatalf("files after deleting: %v", names)
		}
		if find(t, window(t, m, "24h"), "vpn_transfer_bytes_total", rxExit).Available {
			t.Fatal("deleted numbers are still shown")
		}
		time.Sleep(3 * time.Minute)
		if !find(t, window(t, m, "24h"), "vpn_transfer_bytes_total", rxExit).Available {
			t.Fatal("collecting did not go on")
		}
		if !l.Preferences().HistoryEnabled {
			t.Fatal("deleting moved the switch")
		}
	})
}

func TestStoppingHistoryKeepsWhatIsStoredUntilItExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history = true })
		m := l.start(t, Options{})
		stored := func(w string) (contracts.MetricSummary, contracts.MetricSummarySeriesItem) {
			s := window(t, m, w)
			return s, find(t, s, "vpn_transfer_bytes_total", rxExit)
		}
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(10*time.Minute + time.Second)
		// The switch counts from the moment it moves, even if the event about
		// it is late.
		l.set(func() { l.history = false })
		time.Sleep(5 * time.Minute)
		l.prefer(m, false)
		_, item := stored("24h")
		before, _ := total(item)
		if before > 610_000 {
			t.Fatalf("%v bytes were written after the switch", before)
		}
		time.Sleep(20 * time.Minute)
		s, item := stored("24h")
		if after, _ := total(item); s.HistoryEnabled || before < 590_000 || after != before {
			t.Fatalf("%v bytes were stored, %v after twenty minutes of being off", before, after)
		}

		// On again: the pause is a gap.
		l.prefer(m, true)
		time.Sleep(10 * time.Minute)
		if _, item = stored("24h"); true {
			if sum, gaps := total(item); gaps == 0 || sum < before+500_000 {
				t.Fatalf("%v bytes with %d gaps after turning history on again", sum, gaps)
			}
		}

		// Off for good. The rows still expire while the agent runs.
		l.prefer(m, false)
		time.Sleep(26 * time.Hour)
		if _, item = stored("24h"); item.Available || *item.ReasonCode != HistoryOff {
			t.Fatalf("minutes outlived their day: %+v", item)
		}
		if _, item = stored("7d"); !item.Available {
			t.Fatal("the hours are gone too early")
		}
		cleared := ask[contracts.HistoryClearResponse](t, m, "history.clear", map[string]any{"scope": "metrics"})
		if _, names := onlyHistory(t, l.folder); len(names) != 0 || len(cleared.Cleared) != 1 {
			t.Fatalf("deleting while off left %v", names)
		}
		if _, item = stored("7d"); item.Available || *item.ReasonCode != HistoryOff {
			t.Fatal("deleted hours are still shown")
		}
		m.Stop()
	})
}

func TestOldDataIsGoneBeforeAnybodyReadsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history = true })
		m := l.start(t, Options{})
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(10 * time.Minute)
		m.Stop()
		l.set(func() { l.history, l.snapshot = false, state("OFF", "OFF") })
		time.Sleep(30 * 24 * time.Hour) // the computer was not used

		m = l.start(t, Options{})
		defer m.Stop()
		// Start has returned and nothing has been asked yet.
		s, err := existing(l.folder, quota)
		if err != nil || s == nil {
			t.Fatalf("no file to look into: %v", err)
		}
		defer s.close()
		var left int
		if err := s.db.QueryRow("SELECT count(*) FROM bucket").Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d rows from last month (%v)", left, err)
		}
	})
}

func TestADamagedFileIsReplacedAndANewerOneIsLeftAlone(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, historyFile)
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := openStore(folder, quota)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	s.close()
	before, _ := os.ReadFile(path)
	if _, err := openStore(folder, quota); !errors.Is(err, errNewer) {
		t.Fatalf("a newer file was opened: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("a newer file was changed")
	}
}

func TestATroubledSourceNeverHoldsUpTheEngine(t *testing.T) {
	for name, answer := range map[string]func(int) (agentapi.Counters, error){
		"hangs":  func(int) (agentapi.Counters, error) { time.Sleep(time.Hour); return agentapi.Counters{}, nil },
		"panics": func(int) (agentapi.Counters, error) { panic("driver") },
		"fails":  func(int) (agentapi.Counters, error) { return agentapi.Counters{}, errors.New("no") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newLab(t)
				source := &source{answer: answer}
				m := l.start(t, Options{Counters: source})
				l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
				begin := time.Now()
				for range 10_000 {
					m.Observe("connection.state", state("EXIT_ACTIVE", "DIRECT"))
					m.ObserveProbe(agentapi.Probe{Check: "dns", Outcome: "ok", Duration: time.Millisecond})
				}
				if time.Since(begin) != 0 {
					t.Fatal("the engine had to wait")
				}
				time.Sleep(5 * time.Minute)
				// The other sources go on: a new state is seen within seconds.
				l.enter(m, state("BLOCKED", "DIRECT"))
				time.Sleep(3 * time.Second)
				events := window(t, m, "session").Events
				if len(events) == 0 || events[len(events)-1].Code != "TRAFFIC_BLOCKED" {
					t.Fatalf("the timeline stopped with the counters: %v", events)
				}
				m.Stop()
				time.Sleep(time.Hour) // let the hanging reading end
			})
		})
	}
}

type source struct {
	n      int
	answer func(int) (agentapi.Counters, error)
}

func (s *source) ReadCounters(context.Context) (agentapi.Counters, error) {
	s.n++
	return s.answer(s.n)
}

func TestAFaultInsideSwitchesTelemetryOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{FilterAge: func() (time.Duration, bool) { panic("bug") }})
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(time.Minute)
		if _, fail := tryAsk[any](t, m, "metrics.summary", map[string]any{"window": "session"}); fail == nil || fail.Code != "INTERNAL" {
			t.Fatalf("got %v", fail)
		}
		m.Stop()
	})
}

func TestTheStoryOfASession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{})
		defer m.Stop()
		during := func(name string, generation int64) contracts.Snapshot {
			s := state(name, "DIRECT")
			s.Operation = &contracts.Operation{Type: "connect", Result: "pending", Generation: generation}
			return s
		}
		l.enter(m, during("CONNECTING", 1))
		time.Sleep(3 * time.Second)
		l.enter(m, during("CHECKING", 1))
		time.Sleep(time.Second)
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(time.Minute)
		code := "DNS_UNAVAILABLE"
		blocked := state("BLOCKED", "DIRECT")
		blocked.ReasonCode = &code
		l.enter(m, blocked)
		time.Sleep(8 * time.Second)
		l.enter(m, state("CONNECTING", "DIRECT")) // the engine tries on its own
		time.Sleep(2 * time.Second)
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(time.Minute)

		s := window(t, m, "session")
		var codes []string
		for _, e := range s.Events {
			codes = append(codes, e.Code)
		}
		if !slices.Equal(codes, []string{"CONNECTED", "TRAFFIC_BLOCKED", "RECONNECTED"}) {
			t.Fatalf("events %v", codes)
		}
		if s.Events[0].Params["seconds"] != 4.0 || s.Events[1].Params["reasonCode"] != code || s.Events[2].Params["seconds"] != 10.0 {
			t.Fatalf("events %+v", s.Events)
		}
		sum := func(name string, labels map[string]any) float64 { v, _ := total(find(t, s, name, labels)); return v }
		if sum("vpn_reconnects_total", map[string]any{"cause": "dns"}) != 1 || sum("vpn_reconnects_total", map[string]any{"cause": "exit"}) != 0 {
			t.Fatal("the reconnect was not counted once")
		}
		if c := find(t, s, "vpn_connect_duration_seconds", map[string]any{"outcome": "ok"}); c.SampleCount != 1 {
			t.Fatalf("%d connections", c.SampleCount)
		}

		// Changing one's mind counts neither as success nor as failure.
		l.enter(m, during("CONNECTING", 2))
		m.Observe("operation.progress", contracts.Operation{Type: "connect", Generation: 2, Result: "cancelled"})
		l.enter(m, during("CONNECTING", 3))
		time.Sleep(5 * time.Second)
		m.Observe("operation.progress", &contracts.Operation{Type: "connect", Generation: 3, Result: "error", ReasonCode: ptr("NO_SAFE_EXIT")})
		synctest.Wait()
		s = window(t, m, "session")
		if c := find(t, s, "vpn_connect_duration_seconds", map[string]any{"outcome": "error"}); c.SampleCount != 1 {
			t.Fatalf("%d failures", c.SampleCount)
		}
		if last := s.Events[len(s.Events)-1]; last.Code != "CONNECT_FAILED" || last.Params["reasonCode"] != "NO_SAFE_EXIT" {
			t.Fatalf("last event %+v", last)
		}
	})
}

func TestExpiredProofLeavesAGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		m := l.start(t, Options{})
		defer m.Stop()
		s := state("EXIT_ACTIVE", "DIRECT")
		until := stamp(time.Now().Add(30 * time.Second))
		s.Evidence = []contracts.SnapshotEvidenceItem{{Check: "dns", Status: "pass", ExpiresAt: &until}}
		l.enter(m, s)
		time.Sleep(2 * time.Minute)
		out := window(t, m, "session")
		dns := find(t, out, "vpn_protection_check", map[string]any{"check": "dns"})
		tunnel := find(t, out, "vpn_protection_check", map[string]any{"check": "tunnel"})
		if len(dns.Points) > 8 || len(tunnel.Points) < 20 {
			t.Fatalf("dns has %d points, tunnel %d", len(dns.Points), len(tunnel.Points))
		}
		if v6 := find(t, out, "vpn_protection_check", map[string]any{"family": "v6"}); v6.Available {
			t.Fatal("an unsupported check has values")
		}
	})
}

// Route and exit address are only in the evidence of a state. Only an address
// that is wrong counts as a failure: a service that is silent proves nothing.
func TestRouteAndExitAddressAreMeasured(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		text := func(s string) *string { return &s }
		for name, c := range map[string]struct {
			route, address string
			reason         *string
			want           [2]*float64
		}{
			"good":          {"pass", "pass", nil, [2]*float64{ptr(1.0), ptr(1.0)}},
			"wrong address": {"pass", "fail", text("EXIT_MISMATCH"), [2]*float64{ptr(1.0), ptr(0.0)}},
			"silent":        {"fail", "fail", text("VERIFIER_UNREACHABLE"), [2]*float64{ptr(0.0), nil}},
			"not confirmed": {"pending", "unknown", text("EXIT_NOT_CONFIRMED"), [2]*float64{nil, nil}},
			"nobody asked":  {"", "", nil, [2]*float64{nil, nil}},
		} {
			l := newLab(t)
			m := l.start(t, Options{})
			s := state("EXIT_ACTIVE", "DIRECT")
			until := stamp(time.Now().Add(time.Hour))
			if c.route != "" {
				s.Evidence = []contracts.SnapshotEvidenceItem{{Check: "route", Status: c.route, ExpiresAt: &until}, {Check: "exitIp", Status: c.address, ReasonCode: c.reason, ExpiresAt: &until}}
			}
			l.enter(m, s)
			time.Sleep(time.Minute)
			out := window(t, m, "session")
			for i, check := range []string{"route", "exit-address"} {
				got := find(t, out, "vpn_protection_check", map[string]any{"check": check})
				if got.Available != (c.want[i] != nil) {
					t.Errorf("%s: %s measured: %v", name, check, got.Available)
				}
				for _, p := range got.Points {
					if p.Value != nil && *p.Value != *c.want[i] {
						t.Errorf("%s: %s is %v", name, check, *p.Value)
					}
				}
			}
			if err := m.Stop(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestHistogramsAddUpBeforePercentiles(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	var parts [8]Histogram
	var all []float64
	for i := range 4000 {
		d := time.Duration(math.Exp(random.NormFloat64()*0.8+3.5) * float64(time.Millisecond))
		// The parts are very uneven, as minutes are.
		parts[(i*i)%7].Add(d)
		all = append(all, d.Seconds())
	}
	var whole Histogram
	for i := range parts {
		packed, err := unpack(parts[i].pack())
		if err != nil {
			t.Fatal(err)
		}
		if packed != nil {
			whole.Merge(packed)
		}
	}
	slices.Sort(all)
	if whole.Count() != uint64(len(all)) {
		t.Fatalf("%d of %d samples", whole.Count(), len(all))
	}
	for _, q := range []float64{0.5, 0.95, 0.99} {
		exact := all[int(q*float64(len(all)))]
		got, _ := whole.Quantile(q)
		if math.Abs(got-exact)/exact > 0.125 {
			t.Errorf("p%v is %v, exactly %v", q*100, got, exact)
		}
	}
	for _, bad := range [][]byte{{200, 1}, {3}, {3, 0xff}} {
		if _, err := unpack(bad); err == nil {
			t.Errorf("%v was read as a histogram", bad)
		}
	}
}

func TestALongSessionStaysSmallAndKeepsItsTotal(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	track := newTrack(sessionWidth, sessionMost)
	x, want := 0.0, 0.0
	series := toExit.rx
	for range 40_000 { // more than a week
		span := 5 + random.Float64()*25
		amount := float64(random.IntN(100_000))
		x += span
		track.add(series, x-span, x, amount)
		want += amount
	}
	if len(track.rows) > sessionMost {
		t.Fatalf("%d buckets", len(track.rows))
	}
	got := 0.0
	for i, r := range track.rows {
		got += r.cells[series].Sum
		if i > 0 && r.start <= track.rows[i-1].start {
			t.Fatal("buckets out of order")
		}
	}
	if math.Abs(got-want) > 1 {
		t.Fatalf("%v of %v bytes", got, want)
	}
}

func TestAFullDiskCostsNothingButTime(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("root may write anywhere, and so may everybody in a read-only folder of Windows")
	}
	synctest.Test(t, func(t *testing.T) {
		l := newLab(t)
		l.set(func() { l.history = true })
		m := l.start(t, Options{})
		defer m.Stop()
		if err := os.Chmod(l.folder, 0o500); err != nil {
			t.Fatal(err)
		}
		l.enter(m, state("EXIT_ACTIVE", "DIRECT"))
		time.Sleep(10*time.Minute + time.Second)
		if s := find(t, window(t, m, "session"), "vpn_transfer_bytes_total", rxExit); !s.Available {
			t.Fatal("the session stopped with the disk")
		}
		if err := os.Chmod(l.folder, 0o700); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		sum, gaps := total(find(t, window(t, m, "24h"), "vpn_transfer_bytes_total", rxExit))
		if math.Abs(sum-660_000) > 10_000 || gaps != 0 {
			t.Fatalf("%v bytes and %d gaps after the disk came back", sum, gaps)
		}
	})
}
