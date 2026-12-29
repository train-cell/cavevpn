package telemetry

import "math"

// Cell is what one series did during one bucket of time.
type Cell struct {
	Sum     float64 // Total: the amount. Otherwise the value.
	Covered float64 // seconds of the bucket that were measured
	Samples uint32
	Hist    *Histogram
}

func (c *Cell) empty() bool { return c.Covered == 0 && c.Samples == 0 }

// absorb adds a later cell of the same series.
func (c *Cell) absorb(k Kind, o *Cell) {
	if o.empty() {
		return
	}
	switch {
	case k == Total:
		c.Sum += o.Sum
	case c.empty() || k == Last:
		c.Sum = o.Sum
	case k == Lowest:
		c.Sum = math.Min(c.Sum, o.Sum)
	}
	c.Covered += o.Covered
	c.Samples += o.Samples
	if o.Hist != nil {
		if c.Hist == nil {
			c.Hist = new(Histogram)
		}
		c.Hist.Merge(o.Hist)
	}
}

// Value is what a chart shows for the bucket, or false for a gap.
func (c *Cell) Value(k Kind) (float64, bool) {
	if c == nil || c.empty() {
		return 0, false
	}
	if k == Spread {
		return c.Hist.Quantile(0.5)
	}
	return c.Sum, true
}

// row holds one bucket of every series.
type row struct {
	start int64 // Unix seconds, a multiple of the bucket width
	cells []Cell
}

func newRow(start int64) *row { return &row{start: start, cells: make([]Cell, len(Catalog))} }

func (r *row) absorb(o *row) {
	for i := range r.cells {
		r.cells[i].absorb(Catalog[i].Metric.Kind, &o.cells[i])
	}
}

// Track is a bounded series of rows. When it is full, neighbors merge and the
// buckets double in width, so a whole session always fits in the same memory.
type Track struct {
	width int64
	most  int
	rows  []*row
}

func newTrack(width int64, most int) *Track { return &Track{width: width, most: most} }

func floor(at, width int64) int64 { return at - ((at%width)+width)%width }

func (t *Track) at(start int64) *row {
	// Almost always the last row or a new one behind it.
	i := len(t.rows)
	for i > 0 && t.rows[i-1].start > start {
		i--
	}
	if i > 0 && t.rows[i-1].start == start {
		return t.rows[i-1]
	}
	r := newRow(start)
	t.rows = append(t.rows, nil)
	copy(t.rows[i+1:], t.rows[i:])
	t.rows[i] = r
	return r
}

// add spreads a value over the time it was measured for. Without that, a
// reading every 30 seconds would look like bursts with pauses in between.
func (t *Track) add(series int, from, to float64, value float64) {
	k := Catalog[series].Metric.Kind
	for t.crowded(from, to) {
		t.halve()
	}
	whole := to - from
	for start := floor(int64(from), t.width); float64(start) < to || whole == 0; start += t.width {
		covered := math.Min(to, float64(start+t.width)) - math.Max(from, float64(start))
		part := Cell{Sum: value, Covered: covered}
		if k == Total && whole > 0 {
			part.Sum = value * covered / whole
		}
		if whole == 0 || float64(start+t.width) >= to {
			part.Samples = 1
		}
		if part.Covered > 0 || part.Samples > 0 {
			t.at(start).cells[series].absorb(k, &part)
		}
		if whole == 0 {
			break
		}
	}
}

func (t *Track) observe(series int, at float64, h *Histogram) {
	for t.crowded(at, at) {
		t.halve()
	}
	part := Cell{Samples: 1, Hist: h}
	t.at(floor(int64(at), t.width)).cells[series].absorb(Spread, &part)
}

func (t *Track) crowded(from, to float64) bool {
	if len(t.rows) == 0 {
		return (to-from)/float64(t.width) > float64(t.most-2)
	}
	low := min(t.rows[0].start, floor(int64(from), t.width))
	high := max(t.rows[len(t.rows)-1].start, floor(int64(to), t.width))
	return (high-low)/t.width+1 > int64(t.most)
}

func (t *Track) halve() {
	t.width *= 2
	var out []*row
	for _, r := range t.rows {
		start := floor(r.start, t.width)
		if n := len(out); n > 0 && out[n-1].start == start {
			out[n-1].absorb(r)
		} else {
			r.start = start
			out = append(out, r)
		}
	}
	t.rows = out
}

// regroup returns the rows in wider buckets, without changing the track.
func regroup(rows []*row, width int64) []*row {
	var out []*row
	for _, r := range rows {
		start := floor(r.start, width)
		if n := len(out); n == 0 || out[n-1].start != start {
			out = append(out, newRow(start))
		}
		out[len(out)-1].absorb(r)
	}
	return out
}
