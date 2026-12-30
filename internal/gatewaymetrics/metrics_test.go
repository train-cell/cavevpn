package gatewaymetrics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/nethelper"
)

var bg = context.Background()

func at(sec int) time.Time {
	return time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC).Add(time.Duration(sec) * time.Second)
}

func status(sec int, run string, rx, q, b uint64) nethelper.Status {
	return nethelper.Status{At: at(sec), RunID: run, Peers: []nethelper.PeerStatus{{ID: "a", Rx: rx, Tx: rx / 2}},
		Resolvers: []nethelper.ResolverStats{{Queries: &q, Blocked: &b}}, Drops: map[string]uint64{"x": 1}, CPUSeconds: float64(sec) / 100, MemoryBytes: 1000}
}

func points(t *testing.T, r *Recorder, window string, i int) []Point {
	t.Helper()
	s, err := r.Summary(bg, window)
	if err != nil {
		t.Fatal(err)
	}
	return s.Series[i].Points
}

func TestGapsInsteadOfInventedNumbers(t *testing.T) {
	r, _ := New(t.TempDir(), false, func() time.Time { return at(1000) })
	for _, s := range []nethelper.Status{
		status(0, "one", 1000, 10, 1), status(10, "one", 1500, 20, 2), // normal
		status(20, "one", 100, 30, 3),   // counter went back
		status(30, "two", 200, 5, 0),    // restart
		status(40, "two", 300, 10, 1),   // normal again
		status(1000, "two", 900, 90, 9), // nobody looked for a long time
	} {
		if err := r.Add(s); err != nil {
			t.Fatal(err)
		}
	}
	got := points(t, r, "session", 0)
	want := []float64{-1, 500, -1, -1, 100, -1}
	for i, w := range want {
		if (got[i].Value == nil) != (w < 0) || w >= 0 && *got[i].Value != w {
			t.Errorf("sample %d: %v, want %v", i, got[i].Value, w)
		}
	}
	s, _ := r.Summary(bg, "session")
	if *s.DNS.Queries != 25 || *s.DNS.Blocked != 3 || *s.DNS.BlockedRatio != 0.12 {
		t.Errorf("%d %d %v", *s.DNS.Queries, *s.DNS.Blocked, *s.DNS.BlockedRatio)
	}
	if s.Latency.Enough || s.Latency.P50Ms != nil {
		t.Error("a median out of nothing")
	}
}

func TestUnknownIsNotZero(t *testing.T) {
	r, _ := New(t.TempDir(), false, func() time.Time { return at(30) })
	for i := range 3 {
		st := status(i*10, "one", 0, 0, 0)
		st.Resolvers[0].Queries = nil
		if err := r.Add(st); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := r.Summary(bg, "session")
	if s.DNS.Available || s.DNS.Queries != nil || s.Series[2].Available || s.Series[2].ReasonCode == nil {
		t.Fatalf("%+v", s.DNS)
	}
}

// While nobody looks, a sample comes once a minute. An hour is an hour then, too.
func TestTheLastHourIsOneHour(t *testing.T) {
	now := 0
	r, _ := New(t.TempDir(), false, func() time.Time { return at(now) })
	add := func(step int) {
		now += step
		if err := r.Add(status(now, "one", uint64(now), 0, 0)); err != nil {
			t.Fatal(err)
		}
	}
	hour := func(samples, seconds int) {
		t.Helper()
		s, err := r.Summary(bg, "session")
		if err != nil {
			t.Fatal(err)
		}
		if list := s.Series[0].Points; len(list) != samples || s.ResolutionSeconds != seconds || at(now).Sub(list[0].At) > time.Hour {
			t.Fatalf("%d samples of %d s since %v, want %d of %d s", len(list), s.ResolutionSeconds, list[0].At, samples, seconds)
		}
	}
	add(60)
	hour(1, 10)
	for range 300 { // five hours
		add(60)
	}
	hour(61, 60)
	for range 60 { // somebody looks for ten minutes
		add(10)
	}
	hour(50+1+60, 10)
}

func TestHistoryExistsOnlyWhenAsked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the gateway runs only on Linux, and Windows does not delete a database in use")
	}
	dir := t.TempDir()
	r, err := New(dir, false, func() time.Time { return at(400) })
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "history.db")
	exists := func() bool { _, err := os.Stat(file); return err == nil }
	_ = r.Add(status(0, "one", 0, 0, 0))
	if _, err := r.Summary(bg, "24h"); !errors.Is(err, ErrOff) || exists() {
		t.Fatal("a file without permission", err)
	}
	if err := r.History(true); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 30; i++ {
		if err := r.Add(status(i*10, "one", uint64(i*100), uint64(i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	var sum float64
	for _, p := range points(t, r, "24h", 0) {
		if p.Value != nil {
			sum += *p.Value
		}
	}
	if sum != 3000 {
		t.Fatalf("history has %v of 3000 bytes", sum)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = New(dir, true, func() time.Time { return at(400) })
	if err != nil {
		t.Fatal(err)
	}
	if n := len(points(t, r, "7d", 0)); n != 1 {
		t.Fatalf("%d hours after reopening", n)
	}
	if err := r.Clear(); err != nil {
		t.Fatal(err)
	}
	if n := len(points(t, r, "24h", 0)); n != 0 {
		t.Fatalf("%d points after deleting", n)
	}
}

// Switching off writes nothing more. What was kept is deleted when the owner
// says so, or when all of it is older than the longest window.
func TestOffIsNotDeleted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the gateway runs only on Linux, and Windows does not delete a database in use")
	}
	dir, now := t.TempDir(), 0
	file := filepath.Join(dir, "history.db")
	exists := func() bool { _, err := os.Stat(file); return err == nil }
	begin := func(on bool) *Recorder {
		r, err := New(dir, on, func() time.Time { return at(now) })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	feed := func(r *Recorder, n int) {
		for range n {
			now += 10
			if err := r.Add(status(now, "one", uint64(now*10), 0, 0)); err != nil {
				t.Fatal(err)
			}
		}
	}
	total := func(r *Recorder) (sum float64) {
		for _, p := range points(t, r, "24h", 0) {
			if p.Value != nil {
				sum += *p.Value
			}
		}
		return sum
	}
	r := begin(true)
	feed(r, 13)
	if err := r.History(false); err != nil || !exists() || !r.Kept() {
		t.Fatal("switching off has deleted", err)
	}
	feed(r, 60) // and nothing of this is written
	if _, err := r.Summary(bg, "24h"); !errors.Is(err, ErrOff) {
		t.Fatal(err)
	}
	if err := r.History(true); err != nil || total(r) != 1200 {
		t.Fatalf("%v of 1200 bytes, %v", total(r), err)
	}
	if err := r.History(false); err != nil {
		t.Fatal(err)
	}
	if err := r.Clear(); err != nil || exists() || r.Kept() {
		t.Fatal("deleting while it is off left the file", err)
	}

	// The same after a restart, and without anybody who presses a button.
	r = begin(true)
	feed(r, 3)
	if err := errors.Join(r.History(false), os.Chtimes(file, at(now), at(now))); err != nil {
		t.Fatal(err)
	}
	r = begin(false)
	now += 7*24*3600 - 20
	feed(r, 1)
	if !exists() || !r.Kept() {
		t.Fatal("gone too early")
	}
	feed(r, 1)
	if exists() || r.Kept() {
		t.Fatal("it stays for ever")
	}
}

func TestMemoryIsBounded(t *testing.T) {
	r, _ := New(t.TempDir(), false, func() time.Time { return at(20000) })
	for i := range 2000 {
		st := status(i*10, "one", uint64(i), 0, 0)
		st.Health = []nethelper.Health{{UpstreamMs: float64(i%100 + 1)}}
		_ = r.Add(st)
		r.Note(at(i), "x")
	}
	s, _ := r.Summary(bg, "session")
	if len(s.Series[0].Points) != keep || len(s.Events) != 100 || s.Latency.SampleCount != 1000 {
		t.Fatal(len(s.Series[0].Points), len(s.Events), s.Latency.SampleCount)
	}
	if *s.Latency.P50Ms != 51 || *s.Latency.P95Ms != 96 {
		t.Fatal(*s.Latency.P50Ms, *s.Latency.P95Ms)
	}
}
