// Package gatewaymetrics counts what the gateway as a whole did: bytes, name
// lookups, refused packets and its own use of the machine. It never learns
// which device, address or website a number belongs to.
//
// Recent samples live in memory. Longer history is a separate file that is made
// only when the owner asks for it. Switching history off writes nothing more to
// it. Deleting it is a decision of its own, and that deletes the file.
package gatewaymetrics

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	_ "modernc.org/sqlite" // driver

	"github.com/train-cell/cavevpn/internal/nethelper"
)

const (
	// Step is the shortest distance between two samples in memory. While nobody
	// has the panel open, it is a minute.
	Step      = 10 * time.Second
	recent    = time.Hour
	keep      = int(recent / Step)
	maxGap    = 3 * time.Minute
	enough    = 20
	minuteFor = 24 * time.Hour
	hourFor   = 7 * 24 * time.Hour
)

// The values of one sample, in a fixed order.
const (
	rx = iota
	tx
	queries
	blocked
	drops
	cpu
	memory
	values
)

type sample struct {
	at  time.Time
	val [values]*float64
}

// Recorder turns readings of counters into samples.
type Recorder struct {
	mu      sync.Mutex
	now     func() time.Time
	dir     string
	db      *sql.DB
	left    time.Time // when a file that nobody writes to any more was closed
	since   time.Time
	ring    []sample
	last    *reading
	latency []float64
	minute  *bucket
	hour    *bucket
	events  []Event
}

type reading struct {
	at    time.Time
	run   string
	peers map[string][2]uint64
	total [values]*float64
}

type bucket struct {
	start time.Time
	sum   [values]float64
	n     [values]int
}

// Event is something that happened to protection as a whole.
type Event struct {
	At     time.Time      `json:"at"`
	Code   string         `json:"code"`
	Params map[string]any `json:"params"`
}

// New starts with empty memory. History is opened when it was on before.
func New(dir string, history bool, now func() time.Time) (*Recorder, error) {
	if now == nil {
		now = time.Now
	}
	r := &Recorder{dir: dir, now: now}
	if history {
		return r, r.History(true)
	}
	if f, err := os.Stat(r.file()); err == nil {
		r.left = f.ModTime()
	}
	return r, nil // the first sample deletes it, if it is too old
}

func (r *Recorder) file() string { return filepath.Join(r.dir, "history.db") }

// History turns the writing on or off. What was kept stays for the owner to
// delete, and goes by itself when it is older than any window.
func (r *Recorder) History(on bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case on == (r.db != nil):
		return nil
	case on:
		return r.open()
	}
	err := errors.Join(r.write("minutes", r.minute), r.write("hours", r.hour), r.db.Close())
	r.db, r.minute, r.hour, r.left = nil, nil, nil, r.now()
	return err
}

// Kept says whether numbers of the past are still on the disk.
func (r *Recorder) Kept() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.db != nil || !r.left.IsZero()
}

// expire deletes a file that was left behind, once all of it is too old to show.
func (r *Recorder) expire(now time.Time) error {
	if r.db != nil || r.left.IsZero() || now.Sub(r.left) < hourFor {
		return nil
	}
	return r.erase()
}

func (r *Recorder) open() error {
	q := url.Values{"_pragma": {"journal_mode(DELETE)", "synchronous(NORMAL)", "busy_timeout(2000)", "secure_delete(ON)", "max_page_count(8192)"}}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: r.file()}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	for _, t := range []string{"minutes", "hours"} {
		if _, err := db.Exec("CREATE TABLE IF NOT EXISTS " + t + " (at INTEGER PRIMARY KEY, rx REAL, tx REAL, queries REAL, blocked REAL, drops REAL, cpu REAL, memory REAL) STRICT"); err != nil {
			return errors.Join(err, db.Close())
		}
	}
	if err := os.Chmod(r.file(), 0o600); err != nil {
		return errors.Join(err, db.Close())
	}
	r.db, r.minute, r.hour, r.left = db, nil, nil, time.Time{}
	return nil
}

func (r *Recorder) erase() error {
	var err error
	if r.db != nil {
		err = r.db.Close()
		r.db = nil
	}
	r.minute, r.hour = nil, nil
	for _, f := range []string{r.file(), r.file() + "-journal"} {
		if e := os.Remove(f); e != nil && !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	if err == nil {
		r.left = time.Time{}
	}
	return err
}

// Clear deletes all history and keeps the setting.
func (r *Recorder) Clear() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	on := r.db != nil
	r.ring, r.latency, r.events = nil, nil, nil
	if err := r.erase(); err != nil || !on {
		return err
	}
	return r.open()
}

// Close ends the file.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.db == nil {
		return nil
	}
	return errors.Join(r.write("minutes", r.minute), r.write("hours", r.hour), r.db.Close())
}

// Note keeps an event for the screen, in memory only.
func (r *Recorder) Note(at time.Time, code string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, Event{At: at.UTC(), Code: code, Params: map[string]any{}})
	if len(r.events) > 100 {
		r.events = slices.Delete(r.events, 0, len(r.events)-100)
	}
}

func number[T ~uint64 | ~float64](v T) *float64 { f := float64(v); return &f }

func read(st nethelper.Status) reading {
	n := reading{at: st.At, run: st.RunID, peers: map[string][2]uint64{}}
	for _, p := range st.Peers {
		n.peers[p.ID] = [2]uint64{p.Rx, p.Tx}
	}
	var q, b uint64
	known := len(st.Resolvers) > 0
	for _, x := range st.Resolvers {
		if x.Queries == nil || x.Blocked == nil {
			known = false
			break
		}
		q, b = q+*x.Queries, b+*x.Blocked
	}
	if known {
		n.total[queries], n.total[blocked] = number(q), number(b)
	}
	var d uint64
	for _, v := range st.Drops {
		d += v
	}
	n.total[drops] = number(d)
	if st.CPUSeconds > 0 {
		n.total[cpu] = number(st.CPUSeconds)
	}
	if st.MemoryBytes > 0 {
		n.total[memory] = number(st.MemoryBytes)
	}
	return n
}

// Add takes one reading. A counter that went back, a restart or a long pause
// leaves a gap: an invented number would look like a measurement.
func (r *Recorder) Add(st nethelper.Status) error {
	now := read(st)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.since.IsZero() {
		r.since = now.at
	}
	for _, h := range st.Health {
		if h.UpstreamMs > 0 {
			r.latency = append(r.latency, h.UpstreamMs)
		}
	}
	if len(r.latency) > 1000 {
		r.latency = slices.Delete(r.latency, 0, len(r.latency)-1000)
	}
	was := r.last
	r.last = &now
	s := sample{at: now.at}
	s.val[memory] = now.total[memory]
	if was != nil && was.run == now.run && now.at.After(was.at) && now.at.Sub(was.at) <= maxGap {
		var got, sent uint64
		whole := true
		for id, v := range now.peers {
			o := was.peers[id] // a new device starts at zero
			if v[0] < o[0] || v[1] < o[1] {
				whole = false
				break
			}
			got, sent = got+v[0]-o[0], sent+v[1]-o[1]
		}
		if whole {
			s.val[rx], s.val[tx] = number(got), number(sent)
		}
		for _, i := range []int{queries, blocked, drops, cpu} {
			if a, b := was.total[i], now.total[i]; a != nil && b != nil && *b >= *a {
				s.val[i] = number(*b - *a)
			}
		}
	}
	r.ring = append(r.ring, s)
	if len(r.ring) > keep {
		r.ring = slices.Delete(r.ring, 0, len(r.ring)-keep)
	}
	if r.db == nil {
		return r.expire(now.at)
	}
	return errors.Join(r.collect(&r.minute, "minutes", time.Minute, minuteFor, s), r.collect(&r.hour, "hours", time.Hour, hourFor, s))
}

func (r *Recorder) collect(b **bucket, table string, size, life time.Duration, s sample) error {
	start := s.at.UTC().Truncate(size)
	var err error
	if *b != nil && !(*b).start.Equal(start) {
		err = r.write(table, *b)
		if _, e := r.db.Exec("DELETE FROM "+table+" WHERE at < ?", s.at.Add(-life).Unix()); e != nil {
			err = errors.Join(err, e)
		}
		*b = nil
	}
	if *b == nil {
		*b = &bucket{start: start}
	}
	for i, v := range s.val {
		if v != nil {
			(*b).sum[i] += *v
			(*b).n[i]++
		}
	}
	return err
}

func (b *bucket) value(i int) any {
	switch {
	case b.n[i] == 0:
		return nil
	case i == memory:
		return b.sum[i] / float64(b.n[i])
	}
	return b.sum[i]
}

func (r *Recorder) write(table string, b *bucket) error {
	if b == nil {
		return nil
	}
	args := []any{b.start.Unix()}
	for i := range values {
		args = append(args, b.value(i))
	}
	// A restart within the same minute adds to it.
	_, err := r.db.Exec("INSERT INTO "+table+` (at, rx, tx, queries, blocked, drops, cpu, memory) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (at) DO UPDATE SET
		rx = coalesce(rx + excluded.rx, rx, excluded.rx), tx = coalesce(tx + excluded.tx, tx, excluded.tx),
		queries = coalesce(queries + excluded.queries, queries, excluded.queries), blocked = coalesce(blocked + excluded.blocked, blocked, excluded.blocked),
		drops = coalesce(drops + excluded.drops, drops, excluded.drops), cpu = coalesce(cpu + excluded.cpu, cpu, excluded.cpu), memory = coalesce(excluded.memory, memory)`, args...)
	return err
}

// The shapes of the shared contract.
type (
	Point struct {
		At    time.Time `json:"at"`
		Value *float64  `json:"value"`
	}
	Series struct {
		Name        string            `json:"name"`
		Unit        string            `json:"unit"`
		Labels      map[string]string `json:"labels"`
		Points      []Point           `json:"points"`
		SampleCount int               `json:"sampleCount"`
		Available   bool              `json:"available"`
		ReasonCode  *string           `json:"reasonCode"`
	}
	Latency struct {
		P50Ms       *float64 `json:"p50Ms"`
		P95Ms       *float64 `json:"p95Ms"`
		SampleCount int      `json:"sampleCount"`
		Enough      bool     `json:"enough"`
	}
	DNS struct {
		Queries      *int64   `json:"queries"`
		Blocked      *int64   `json:"blocked"`
		BlockedRatio *float64 `json:"blockedRatio"`
		Available    bool     `json:"available"`
	}
	Summary struct {
		Window            string     `json:"window"`
		ResolutionSeconds int        `json:"resolutionSeconds"`
		HistoryEnabled    bool       `json:"historyEnabled"`
		SessionStartedAt  *time.Time `json:"sessionStartedAt"`
		LastSampleAt      *time.Time `json:"lastSampleAt"`
		Series            []Series   `json:"series"`
		Latency           Latency    `json:"latency"`
		DNS               DNS        `json:"dns"`
		Events            []Event    `json:"events"`
	}
)

// ErrOff means that longer windows need history, which is off.
var ErrOff = errors.New("history is off")

// Summary returns one window.
func (r *Recorder) Summary(ctx context.Context, window string) (Summary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := Summary{Window: window, HistoryEnabled: r.db != nil, Events: slices.Clone(r.events), Series: []Series{}}
	if out.Events == nil {
		out.Events = []Event{}
	}
	if !r.since.IsZero() {
		out.SessionStartedAt = &r.since
	}
	list := r.ring
	switch window {
	case "session":
		// By time and not by number, because the distance changes with the panel.
		for first := r.now().Add(-recent); len(list) > 0 && list[0].at.Before(first); {
			list = list[1:]
		}
		out.ResolutionSeconds = distance(list)
	case "24h", "7d":
		if r.db == nil {
			return out, ErrOff
		}
		table, open, size, life := "minutes", r.minute, time.Minute, minuteFor
		if window == "7d" {
			table, open, size, life = "hours", r.hour, time.Hour, hourFor
		}
		out.ResolutionSeconds = int(size / time.Second)
		var err error
		if list, err = r.stored(ctx, table, open, size, life); err != nil {
			return out, err
		}
	default:
		return out, errors.New("unknown window")
	}
	if n := len(list); n > 0 {
		at := list[n-1].at
		out.LastSampleAt = &at
	}
	for _, s := range []struct {
		i      int
		name   string
		unit   string
		labels map[string]string
	}{
		{rx, "vpn_transfer_bytes_total", "bytes", map[string]string{"direction": "rx", "leg": "local"}},
		{tx, "vpn_transfer_bytes_total", "bytes", map[string]string{"direction": "tx", "leg": "local"}},
		{queries, "vpn_dns_queries_total", "count", map[string]string{}},
		{blocked, "vpn_dns_blocked_total", "count", map[string]string{}},
		{drops, "vpn_firewall_drops_total", "count", map[string]string{}},
		{cpu, "vpn_process_cpu_seconds_total", "seconds", map[string]string{}},
		{memory, "vpn_memory_bytes", "bytes", map[string]string{}},
	} {
		x := Series{Name: s.name, Unit: s.unit, Labels: s.labels, Points: make([]Point, 0, len(list))}
		for _, v := range list {
			x.Points = append(x.Points, Point{v.at, v.val[s.i]})
			if v.val[s.i] != nil {
				x.SampleCount++
			}
		}
		if x.Available = x.SampleCount > 0; !x.Available {
			why := "NOT_FOUND"
			x.ReasonCode = &why
		}
		out.Series = append(out.Series, x)
	}
	out.DNS = lookups(list)
	out.Latency = r.latencies()
	return out, nil
}

// distance is the usual one between two samples, in seconds.
func distance(list []sample) int {
	var gaps []time.Duration
	for i := 1; i < len(list); i++ {
		gaps = append(gaps, list[i].at.Sub(list[i-1].at))
	}
	if len(gaps) == 0 {
		return int(Step / time.Second)
	}
	slices.Sort(gaps)
	return int(gaps[len(gaps)/2].Round(time.Second) / time.Second)
}

// lookups adds only steps in which both numbers are known, or the share would
// compare different periods.
func lookups(list []sample) DNS {
	var q, b float64
	var d DNS
	for _, s := range list {
		if s.val[queries] != nil && s.val[blocked] != nil {
			q, b, d.Available = q+*s.val[queries], b+*s.val[blocked], true
		}
	}
	if !d.Available {
		return d
	}
	qi, bi := int64(q), int64(b)
	d.Queries, d.Blocked = &qi, &bi
	if q > 0 {
		share := b / q
		d.BlockedRatio = &share
	}
	return d
}

func (r *Recorder) latencies() Latency {
	l := Latency{SampleCount: len(r.latency), Enough: len(r.latency) >= enough}
	if !l.Enough {
		return l
	}
	s := slices.Sorted(slices.Values(r.latency))
	at := func(p float64) *float64 { v := s[min(len(s)-1, int(p*float64(len(s))))]; return &v }
	l.P50Ms, l.P95Ms = at(0.5), at(0.95)
	return l
}

func (r *Recorder) stored(ctx context.Context, table string, open *bucket, size, life time.Duration) ([]sample, error) {
	end := r.now().UTC()
	rows, err := r.db.QueryContext(ctx, "SELECT at, rx, tx, queries, blocked, drops, cpu, memory FROM "+table+" WHERE at >= ? ORDER BY at", end.Add(-life).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []sample
	add := func(s sample) {
		// Missing steps become gaps instead of a straight line across them.
		if n := len(list); n > 0 && s.at.Sub(list[n-1].at) > size {
			list = append(list, sample{at: list[n-1].at.Add(size)})
		}
		list = append(list, s)
	}
	for rows.Next() {
		var at int64
		var v [values]sql.NullFloat64
		if err := rows.Scan(&at, &v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &v[6]); err != nil {
			return nil, err
		}
		s := sample{at: time.Unix(at, 0).UTC()}
		for i := range v {
			if v[i].Valid {
				s.val[i] = &v[i].Float64
			}
		}
		add(s)
	}
	if open != nil {
		s := sample{at: open.start}
		for i := range values {
			if v, ok := open.value(i).(float64); ok {
				s.val[i] = &v
			}
		}
		if n := len(list); n == 0 || list[n-1].at.Before(open.start) {
			add(s)
		}
	}
	return list, rows.Err()
}
