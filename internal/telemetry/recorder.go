package telemetry

import (
	"math"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// moment is one instant on both clocks. Durations always come from mono.
type moment struct {
	mono time.Duration
	wall time.Time
}

const (
	sessionWidth = 5   // seconds per bucket at the start of a session
	sessionMost  = 360 // buckets, so a chart never gets more points than pixels
	enough       = 20  // samples below which a percentile says little
	eventsMost   = 200
	// A jump of the wall clock beyond this is sleep or a changed clock, and no
	// reading spans it.
	jump = 2 * time.Second
)

// Event is one line of the timeline. The texts live in the app.
type Event struct {
	At     time.Time
	Code   string
	Reason string  // a known reason code, or empty
	Value  float64 // seconds, when the code has a duration
}

// axis turns both clocks into one line of seconds that never runs backwards.
// Sleep moves it forward. When somebody sets the clock back, the past is
// relabeled instead of being written twice.
type axis struct {
	last moment
	x    float64
	set  bool
}

// step moves to an instant. It returns the position, and whether the time
// since the last instant can be trusted.
func (a *axis) step(m moment) (x float64, steady bool) {
	if !a.set {
		a.last, a.set = m, true
		return 0, false
	}
	mono := m.mono - a.last.mono
	off := m.wall.Round(0).Sub(a.last.wall.Round(0)) - mono
	steady = mono >= 0 && off < jump && off > -jump
	if off >= jump {
		mono += off
	}
	a.x += max(0, mono.Seconds())
	a.last = m
	return a.x, steady
}

func (a *axis) wall(x float64) time.Time {
	return a.last.wall.Add(-time.Duration((a.x - x) * float64(time.Second)))
}

// meter remembers one counter between readings.
type meter struct {
	value   uint64
	at      moment
	session string
	known   bool
}

// advance returns the growth since the last reading, or false when there is
// nothing to compare with: the first reading or a reset. After readings that
// failed the growth covers their time as well, so nothing is missing from a
// total.
func (m *meter) advance(v *uint64, session string, now moment) (float64, time.Duration, bool) {
	old := *m
	if v == nil {
		return 0, 0, false
	}
	*m = meter{*v, now, session, true}
	span := now.mono - old.at.mono
	if !old.known || old.session != session || *v < old.value || span <= 0 {
		return 0, 0, false
	}
	return float64(*v - old.value), span, true
}

// recorder holds what is known about the current session. It has no clock, no
// file and no goroutine of its own, and its owner guards it with a lock.
type recorder struct {
	axis    axis
	session *session
	// history collects whole minutes for the file, or is nil without consent.
	// Turning it off drops what was not written yet.
	history *Track
	// since is the moment of consent or of the last deletion. Nothing from
	// before it may enter the history, also not as part of a later reading.
	since time.Duration

	snapshot *contracts.Snapshot
	checks   []check
	attempt  *attempt
	lost     *loss
	recent   []Event // the last minutes, for a report the person asks for

	rx, tx, queries, blocked, drops, cpu meter
	// began is what the engine read when the present tunnel came into use.
	began *agentapi.Counters
	// steady is false when nobody looked for a while, or the clocks disagree.
	// Then a state cannot be claimed for the time since the last reading.
	steady     bool
	due        map[*Metric]time.Duration
	lastSample time.Time
}

type session struct {
	class   string
	started moment
	track   *Track
	events  []Event
	leg     leg
	// Totals over the session, through every reset.
	rx, tx           float64
	moved            bool
	queries, blocked float64
	ratio            bool
	age              *float64
}

type attempt struct {
	generation int64
	since      time.Duration
}

type loss struct {
	since time.Duration
	cause string
}

func newRecorder() *recorder { return &recorder{due: map[*Metric]time.Duration{}} }

func (r *recorder) setHistory(on bool, now moment) {
	if on && r.history == nil {
		r.history, r.since = newTrack(60, 1440), now.mono
	} else if !on {
		r.history = nil
	}
}

// startOver drops the minutes that are not in the file yet.
func (r *recorder) startOver(now moment) {
	if r.history != nil {
		r.history.rows, r.since = nil, now.mono
	}
}

// finished takes the minutes that are over out of memory, or all of them.
func (r *recorder) finished(now time.Time, everything bool) []*row {
	t := r.history
	if t == nil {
		return nil
	}
	n := 0
	for n < len(t.rows) && (everything || t.rows[n].start+t.width <= now.Unix()) {
		n++
	}
	rows := append([]*row{}, t.rows[:n]...)
	t.rows = append([]*row{}, t.rows[n:]...)
	return rows
}

// putBack keeps minutes that could not be written for another try. When the
// disk stays full, only the newest are worth their memory.
func (r *recorder) putBack(rows []*row) {
	const most = 30
	if t := r.history; t != nil {
		t.rows = append(append([]*row{}, rows...), t.rows...)
		t.rows = t.rows[max(0, len(t.rows)-most):]
	}
}

func (r *recorder) step(m moment) float64 {
	x, steady := r.axis.step(m)
	// A bad interval stays bad until a reading has started over from it.
	r.steady = r.steady && steady
	return x
}

func (r *recorder) add(series int, x float64, span time.Duration, value float64) {
	r.session.track.add(series, max(0, x-span.Seconds()), x, value)
	// A reading covers the time since the one before it.
	fresh := r.axis.last.mono - r.since
	if r.history == nil || fresh < 0 || (fresh == 0 && span > 0) {
		return
	}
	if span > fresh {
		if Catalog[series].Metric.Kind == Total {
			value *= fresh.Seconds() / span.Seconds()
		}
		span = fresh
	}
	to := float64(r.axis.last.wall.UnixNano()) / 1e9
	r.history.add(series, to-span.Seconds(), to, value)
}

func (r *recorder) spread(series int, x float64, d time.Duration) {
	h := new(Histogram)
	h.Add(d)
	r.session.track.observe(series, x, h)
	if r.history != nil && r.axis.last.mono >= r.since {
		r.history.observe(series, float64(r.axis.last.wall.UnixNano())/1e9, h)
	}
}

func (r *recorder) note(m moment, code, reason string, value float64) {
	e := Event{At: m.wall, Code: code, Reason: known(reason), Value: value}
	if s := r.session; s != nil {
		if len(s.events) == eventsMost {
			s.events = append(s.events[:0], s.events[1:]...)
		}
		s.events = append(s.events, e)
	}
	r.recent = append(r.prune(m), e)
	if len(r.recent) > 64 {
		r.recent = append(r.recent[:0], r.recent[1:]...)
	}
}

// prune forgets codes older than ten minutes.
func (r *recorder) prune(m moment) []Event {
	kept := r.recent[:0]
	for _, e := range r.recent {
		if age := m.wall.Sub(e.At); age >= 0 && age <= keepCodes {
			kept = append(kept, e)
		}
	}
	clear(r.recent[len(kept):])
	r.recent = kept
	return kept
}

func classOf(s *contracts.Snapshot) string {
	switch {
	case s.State == "OFF" || s.Desired == "OFF":
		return ""
	case s.Desired == "LOCAL_FILTERS":
		return "filters"
	default:
		return "vpn"
	}
}

func active(state string) bool {
	return state == "HOME_ACTIVE" || state == "EXIT_ACTIVE" || state == "DEGRADED"
}

// observe takes a new state from the engine.
func (r *recorder) observe(s *contracts.Snapshot, m moment) {
	x := r.step(m)
	old := r.snapshot
	r.snapshot = s
	r.checks = checksOf(s)
	class := classOf(s)
	switch {
	case class == "":
		// The end of a session ends its numbers too.
		r.session, r.attempt, r.lost = nil, nil, nil
		return
	case r.session == nil || r.session.class != class:
		r.session = &session{class: class, started: m, track: newTrack(sessionWidth, sessionMost)}
		r.lost = nil
		r.forget()
	}
	r.session.leg = toGateway
	if s.Desired == "DIRECT" {
		r.session.leg = toExit
	}
	r.protection(x, 0, m)
	r.follow(old, s, m, x)
}

// forget makes every counter start over.
func (r *recorder) forget() {
	r.rx, r.tx, r.queries, r.blocked, r.drops, r.cpu = meter{}, meter{}, meter{}, meter{}, meter{}, meter{}
	clear(r.due)
}

// follow turns changes of state into durations, counts and timeline entries.
func (r *recorder) follow(old, s *contracts.Snapshot, m moment, x float64) {
	before := ""
	if old != nil {
		before = old.State
	}
	op := s.Operation
	pending := op != nil && op.Result == "pending" &&
		(op.Type == "connect" || op.Type == "switch" || op.Type == "resume")
	if pending && (r.attempt == nil || r.attempt.generation != op.Generation) {
		r.attempt = &attempt{op.Generation, m.mono}
		r.lost = nil
	}
	reason := ""
	if s.ReasonCode != nil {
		reason = *s.ReasonCode
	}
	if active(before) && !active(s.State) && !pending && s.State != "PAUSED" && s.State != "DISCONNECTING" {
		if r.lost == nil {
			r.lost = &loss{m.mono, causeOf(reason)}
		}
	}
	good := s.State == "HOME_ACTIVE" || s.State == "EXIT_ACTIVE"
	if good && r.attempt != nil {
		took := m.mono - r.attempt.since
		r.spread(at(10), x, took)
		r.note(m, "CONNECTED", "", took.Seconds())
		r.attempt = nil
	} else if good && r.lost != nil {
		took := m.mono - r.lost.since
		r.add(at(map[string]uint8{"dns": 14, "exit": 15, "other": 16}[r.lost.cause]), x, 0, 1)
		r.note(m, "RECONNECTED", "", took.Seconds())
		r.lost = nil
	} else if good && (before == "DEGRADED" || before == "ERROR") {
		r.note(m, "PROTECTION_RESTORED", "", 0)
	}
	if s.State == before {
		return
	}
	switch s.State {
	case "DEGRADED":
		r.note(m, "PROTECTION_LIMITED", reason, 0)
	case "BLOCKED":
		r.fail(m, x, pending)
		r.note(m, "TRAFFIC_BLOCKED", reason, 0)
	case "ERROR":
		r.fail(m, x, pending)
		r.note(m, "PROTECTION_UNCONFIRMED", reason, 0)
	case "PAUSED":
		r.note(m, "PAUSED", "", 0)
	}
}

func (r *recorder) fail(m moment, x float64, pending bool) {
	if r.attempt == nil || pending {
		return
	}
	r.spread(at(11), x, m.mono-r.attempt.since)
	r.attempt = nil
}

// finish ends an attempt the engine reported as failed or cancelled.
func (r *recorder) finish(op *contracts.Operation, m moment) {
	x := r.step(m)
	if r.attempt == nil || r.session == nil || op.Generation != r.attempt.generation {
		return
	}
	switch op.Result {
	case "error":
		r.fail(m, x, false)
		reason := ""
		if op.ReasonCode != nil {
			reason = *op.ReasonCode
		}
		r.note(m, "CONNECT_FAILED", reason, 0)
	case "cancelled":
		// Changing one's mind is not a failure.
		r.attempt = nil
	}
}

func (r *recorder) rolledBack(m moment) {
	x := r.step(m)
	if r.session != nil {
		r.add(sRollbacks, x, 0, 1)
	}
	r.note(m, "SETTINGS_ROLLED_BACK", "", 0)
}

func causeOf(reason string) string {
	switch reason {
	case "DNS_UNAVAILABLE":
		return "dns"
	case "NO_SAFE_EXIT", "EXIT_MISMATCH":
		return "exit"
	default:
		return "other"
	}
}

// check is one test of the protection and how long its result counts.
type check struct {
	series int
	status string
	until  time.Time
}

func checksOf(s *contracts.Snapshot) []check {
	c := s.Checks
	proofs := map[string]*check{"tunnel": {at(41), c.Tunnel, time.Time{}}, "dns": {at(42), c.DNS, time.Time{}}, "egressV4": {at(43), c.EgressV4, time.Time{}},
		"egressV6": {at(44), c.EgressV6, time.Time{}}, "block": {at(45), c.Block, time.Time{}}, "route": {series: at(46)}, "exitIp": {series: at(47)}}
	for _, e := range s.Evidence {
		p := proofs[e.Check]
		if p == nil {
			continue
		}
		if e.ExpiresAt != nil {
			if t, err := time.Parse(time.RFC3339, *e.ExpiresAt); err == nil {
				p.until = t
			}
		}
		switch {
		case e.Check == "route":
			p.status = e.Status
		case e.Check == "exitIp" && (e.Status == "pass" || e.ReasonCode != nil && *e.ReasonCode == "EXIT_MISMATCH"):
			// A service that does not answer has not seen a wrong address.
			p.status = e.Status
		}
	}
	out := make([]check, 0, len(proofs))
	for _, p := range proofs {
		out = append(out, *p)
	}
	return out
}

// protection records the checks. A check that is pending, unknown or whose
// proof has expired leaves a gap, never a zero.
func (r *recorder) protection(x float64, span time.Duration, m moment) {
	for _, c := range r.checks {
		if !c.until.IsZero() && m.wall.After(c.until) {
			continue
		}
		switch c.status {
		case "pass":
			r.add(c.series, x, span, 1)
		case "fail":
			r.add(c.series, x, span, 0)
		}
	}
}

func (r *recorder) probe(p agentapi.Probe, m moment) {
	x := r.step(m)
	if r.session == nil || p.Duration < 0 {
		return
	}
	switch p.Check {
	case "egressV4", "egressV6":
		base := uint8(0)
		if p.Check == "egressV6" {
			base = 1
		}
		switch p.Outcome {
		case "ok":
			r.spread(at(20+base), x, p.Duration)
		case "error":
			r.add(at(22+2*base), x, 0, 1)
		case "timeout":
			r.add(at(23+2*base), x, 0, 1)
		}
	case "dns":
		if i, ok := map[string]uint8{"ok": 32, "error": 33, "timeout": 34}[p.Outcome]; ok {
			r.spread(at(i), x, p.Duration)
		}
	}
}

// process is what the agent uses itself.
type process struct {
	cpu    time.Duration
	memory uint64
	ok     bool
}

// isDue keeps slower readings at their own pace.
func (r *recorder) isDue(m *Metric, now moment, watched bool) bool {
	every := m.Idle
	if watched {
		every = m.Every
	}
	next, seen := r.due[m]
	// Half a second of slack, or a timer that fires a moment early would skip
	// every other reading.
	if seen && now.mono+500*time.Millisecond < next {
		return false
	}
	r.due[m] = now.mono + every
	return true
}

// reads is isDue for numbers that may be missing. What was not there does not
// count as a reading, so the next one need not wait. It has nothing before it to
// compare with.
func (r *recorder) reads(m *Metric, there bool, now moment, watched bool, of ...*meter) bool {
	if there {
		return r.isDue(m, now, watched)
	}
	for _, x := range of {
		*x = meter{}
	}
	return false
}

// begin lets a tunnel that is new here count from where the engine began, however
// late the first reading comes.
func (r *recorder) begin(session string, now moment) {
	b := r.began
	if b == nil || b.SessionID != session || b.At > now.mono {
		return
	}
	at := moment{b.At, now.wall.Add(b.At - now.mono)}
	for m, v := range map[*meter]*uint64{&r.rx: b.RxBytes, &r.tx: b.TxBytes, &r.queries: b.DNSQueries, &r.blocked: b.DNSBlocked, &r.drops: b.FirewallDrops} {
		if v != nil && (!m.known || m.session != session) {
			*m = meter{*v, at, session, true}
		}
	}
}

// sample takes one reading. A missing reading is passed as nil.
func (r *recorder) sample(c *agentapi.Counters, p process, filterAge *time.Duration, now moment, watched bool) {
	x := r.step(now)
	if r.session == nil {
		return
	}
	s := r.session
	if c == nil {
		r.steady = false
		s.age = nil
		return
	}
	steady := r.steady
	r.steady = true
	r.lastSample = now.wall
	session := c.SessionID
	r.begin(session, now)
	rx, span, rxOK := r.rx.advance(c.RxBytes, session, now)
	tx, _, txOK := r.tx.advance(c.TxBytes, session, now)
	sure := span // for how long a state is known
	if !steady {
		sure = 0
	}
	if s.class == "vpn" {
		if rxOK {
			r.add(s.leg.rx, x, span, rx)
			s.rx, s.moved = s.rx+rx, true
		}
		if txOK {
			r.add(s.leg.tx, x, span, tx)
			s.tx, s.moved = s.tx+tx, true
		}
		if c.InterfaceUp != nil {
			up := 0.0
			if *c.InterfaceUp {
				up = 1
			}
			r.add(s.leg.up, x, sure, up)
		}
		s.age = nil
		if c.HandshakeAge != nil && *c.HandshakeAge >= 0 {
			age := c.HandshakeAge.Seconds()
			s.age = &age
			if r.isDue(&handshakeAge, now, watched) {
				r.add(s.leg.age, x, 0, age)
			}
		}
	}
	r.protection(x, sure, now)
	if sure > 0 {
		// Nothing happened is also a result, and different from not looking.
		for i := range Catalog {
			if m := Catalog[i].Metric; m.Every == 0 && m.Kind == Total && s.class == "vpn" {
				r.add(i, x, sure, 0)
			}
		}
	}
	if r.reads(&dnsQueries, c.DNSQueries != nil, now, watched, &r.queries, &r.blocked) {
		q, qs, qOK := r.queries.advance(c.DNSQueries, session, now)
		b, bs, bOK := r.blocked.advance(c.DNSBlocked, session, now)
		if qOK {
			r.add(sQueries, x, qs, q)
		}
		if bOK {
			r.add(sBlocked, x, bs, b)
		}
		if qOK && bOK && b <= q {
			s.queries, s.blocked, s.ratio = s.queries+q, s.blocked+b, true
		}
	}
	if r.reads(&fwDrops, c.FirewallDrops != nil, now, watched, &r.drops) {
		if d, ds, ok := r.drops.advance(c.FirewallDrops, session, now); ok {
			r.add(sDrops, x, ds, d)
		}
	}
	if p.ok && r.isDue(&processCPU, now, watched) {
		micros := uint64(max(0, p.cpu.Microseconds()))
		if used, us, ok := r.cpu.advance(&micros, "", now); ok {
			r.add(sCPU, x, us, used/1e6)
		}
		r.add(sMemory, x, 0, float64(p.memory))
	}
	if filterAge != nil && *filterAge >= 0 && r.isDue(&filterAgeMetric, now, watched) {
		r.add(sFilterAge, x, 0, math.Round(filterAge.Seconds()))
	}
}
