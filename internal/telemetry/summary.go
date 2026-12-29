package telemetry

import (
	"encoding/json"
	"math"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

// Reasons a series has no values. The app has a sentence for each.
const (
	NoSession      = "NO_SESSION"       // nothing is running
	NotMeasured    = "NOT_MEASURED"     // no value yet, or this system offers none
	HistoryOff     = "HISTORY_OFF"      // nothing is stored, and history is off
	HistoryMissing = "HISTORY_UNUSABLE" // the file cannot be read or written
)

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func ptr[T any](v T) *T { return &v }

// chart is a set of rows ready to become a summary.
type chart struct {
	width int64
	rows  []*row
	when  func(start int64) time.Time
	why   string // the reason when there are no rows
}

func utc(start int64) time.Time { return time.Unix(start, 0) }

func (c chart) fill(out *contracts.MetricSummary) {
	out.ResolutionSeconds = c.width
	out.Series = make([]contracts.MetricSummarySeriesItem, len(Catalog))
	for i, s := range Catalog {
		out.Series[i] = c.series(i, s)
	}
	latency := new(Histogram)
	var queries, blocked float64
	compared := false
	for _, r := range c.rows {
		for _, i := range []int{at(20), at(21)} {
			if h := r.cells[i].Hist; h != nil {
				latency.Merge(h)
			}
		}
		// Only buckets in which both counters ran can be compared.
		q, b := &r.cells[sQueries], &r.cells[sBlocked]
		if !q.empty() && !b.empty() && b.Sum <= q.Sum {
			queries, blocked, compared = queries+q.Sum, blocked+b.Sum, true
		}
	}
	out.Latency = latencyOf(latency)
	out.DNS = dnsOf(queries, blocked, compared)
}

func (c chart) series(i int, s Series) contracts.MetricSummarySeriesItem {
	labels := make(map[string]any, len(s.Labels))
	for k, v := range s.Labels {
		labels[k] = v
	}
	item := contracts.MetricSummarySeriesItem{
		Name: s.Metric.Name, Unit: s.Metric.Unit, Labels: labels,
		Points: []contracts.MetricSummarySeriesItemPointsItem{},
	}
	first, last := -1, -1
	for n, r := range c.rows {
		if !r.cells[i].empty() {
			if first < 0 {
				first = n
			}
			last = n
			item.SampleCount += int64(r.cells[i].Samples)
		}
	}
	if first < 0 {
		why := c.why
		if why == "" {
			why = NotMeasured
		}
		item.ReasonCode = &why
		return item
	}
	item.Available = true
	next := c.rows[first].start
	for _, r := range c.rows[first : last+1] {
		// A pause is one empty point, however long it was.
		if r.start > next {
			item.Points = append(item.Points, contracts.MetricSummarySeriesItemPointsItem{At: stamp(c.when(next))})
		}
		point := contracts.MetricSummarySeriesItemPointsItem{At: stamp(c.when(r.start))}
		if v, ok := r.cells[i].Value(s.Metric.Kind); ok {
			point.Value = ptr(tidy(v))
			// An amount says little without the time it took. The bucket that
			// is still running, the first one and those next to a sleep are
			// only partly measured.
			if t := r.cells[i].Covered; s.Metric.Kind == Total && t > 0 && t < 0.99*float64(c.width) {
				point.MeasuredSeconds = ptr(max(tidy(t), 0.001))
			}
		}
		item.Points = append(item.Points, point)
		next = r.start + c.width
	}
	return item
}

// tidy drops digits that only express rounding.
func tidy(v float64) float64 {
	if a := math.Abs(v); a >= 1000 || a == 0 {
		return math.Round(v)
	}
	return math.Round(v*1e4) / 1e4
}

func latencyOf(h *Histogram) contracts.MetricSummaryLatency {
	n := h.Count()
	out := contracts.MetricSummaryLatency{SampleCount: int64(n), Enough: n >= enough}
	if p50, ok := h.Quantile(0.5); ok {
		p95, _ := h.Quantile(0.95)
		out.P50Ms, out.P95Ms = ptr(tidy(p50*1000)), ptr(tidy(p95*1000))
	}
	return out
}

func dnsOf(queries, blocked float64, compared bool) contracts.MetricSummaryDNS {
	if !compared {
		return contracts.MetricSummaryDNS{}
	}
	out := contracts.MetricSummaryDNS{
		Queries: ptr(int64(math.Round(queries))), Blocked: ptr(int64(math.Round(blocked))), Available: true,
	}
	if queries >= 1 {
		out.BlockedRatio = ptr(math.Round(blocked/queries*1e4) / 1e4)
	}
	return out
}

func eventsOf(events []Event) []contracts.MetricSummaryEventsItem {
	out := make([]contracts.MetricSummaryEventsItem, 0, len(events))
	for _, e := range events {
		params := map[string]any{}
		if e.Reason != "" {
			params["reasonCode"] = e.Reason
		}
		if e.Value > 0 {
			params["seconds"] = math.Round(e.Value*10) / 10
		}
		out = append(out, contracts.MetricSummaryEventsItem{At: stamp(e.At), Code: e.Code, Params: params})
	}
	return out
}

// sessionChart shows the whole current session.
func (r *recorder) sessionChart() chart {
	if r.session == nil {
		return chart{width: sessionWidth, why: NoSession, when: utc}
	}
	t := r.session.track
	return chart{width: t.width, rows: t.rows, when: func(start int64) time.Time {
		return r.axis.wall(float64(start))
	}}
}

// reasonCodes repeats the list of the contract; a test compares them.
var reasonCodes = map[string]bool{
	"PERMISSION_DENIED":    true,
	"POLICY_MANAGED":       true,
	"AGENT_UNREACHABLE":    true,
	"PROFILE_UNSUPPORTED":  true,
	"STALE_REVISION":       true,
	"NO_SAFE_EXIT":         true,
	"DNS_UNAVAILABLE":      true,
	"EXIT_MISMATCH":        true,
	"VERIFIER_UNREACHABLE": true,
	"UPDATE_REJECTED":      true,
	"RESTORE_CONFLICT":     true,
	"STORAGE_FULL":         true,
	"INVALID_REQUEST":      true,
	"NOT_FOUND":            true,
	"CONFLICT":             true,
	"BUSY":                 true,
	"TIMEOUT":              true,
	"SCHEMA_UNSUPPORTED":   true,
	"NOT_IMPLEMENTED":      true,
	"INTERNAL":             true,
}

// known keeps a reason only when it is one of the contract. Anything else
// could be a message with a name in it.
func known(reason string) string {
	if reason == "" || reasonCodes[reason] {
		return reason
	}
	return "INTERNAL"
}

// asObject reads any value the engine publishes as its message.
func asObject[T any](data any) (T, bool) {
	var out T
	switch v := data.(type) {
	case T:
		return v, true
	case *T:
		if v != nil {
			return *v, true
		}
		return out, false
	}
	raw, err := json.Marshal(data)
	return out, err == nil && json.Unmarshal(raw, &out) == nil
}
