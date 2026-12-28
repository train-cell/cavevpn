package telemetry

import (
	"encoding/binary"
	"errors"
	"math"
	"time"
)

// Histogram counts durations in fixed buckets, each a quarter wider than the
// one before. A percentile is therefore never off by more than an eighth.
// Because the limits never change, histograms add up exactly.
type Histogram [buckets]uint32

const (
	buckets = 52
	first   = 0.001 // seconds; the last limit is about 87 s
	growth  = 1.25
)

func bucketOf(seconds float64) int {
	if !(seconds > first) {
		return 0
	}
	i := int(math.Ceil(math.Log(seconds/first)/math.Log(growth) - 1e-9))
	return min(i, buckets-1)
}

// Add counts one duration.
func (h *Histogram) Add(d time.Duration) {
	i := bucketOf(d.Seconds())
	if h[i] < math.MaxUint32 {
		h[i]++
	}
}

// Merge adds the counts of another histogram.
func (h *Histogram) Merge(o *Histogram) {
	for i, n := range o {
		h[i] = uint32(min(uint64(h[i])+uint64(n), math.MaxUint32))
	}
}

// Count is the number of durations in it.
func (h *Histogram) Count() uint64 {
	var n uint64
	for _, c := range h {
		n += uint64(c)
	}
	return n
}

// Quantile estimates a percentile in seconds. It is false without samples.
func (h *Histogram) Quantile(q float64) (float64, bool) {
	total := h.Count()
	if total == 0 {
		return 0, false
	}
	rank := q * float64(total)
	var before float64
	for i, c := range h {
		if c == 0 {
			continue
		}
		if before+float64(c) >= rank {
			high := first * math.Pow(growth, float64(i))
			low := high / growth
			if i == 0 {
				low = 0
			}
			return low + (high-low)*max(0, (rank-before)/float64(c)), true
		}
		before += float64(c)
	}
	return first * math.Pow(growth, buckets-1), true
}

// pack writes only the buckets in use, as pairs of position and count.
func (h *Histogram) pack() []byte {
	var out []byte
	for i, c := range h {
		if c > 0 {
			out = append(out, byte(i))
			out = binary.AppendUvarint(out, uint64(c))
		}
	}
	return out
}

var errDamaged = errors.New("damaged histogram")

func unpack(b []byte) (*Histogram, error) {
	if len(b) == 0 {
		return nil, nil
	}
	var h Histogram
	for len(b) > 0 {
		i := int(b[0])
		c, n := binary.Uvarint(b[1:])
		if i >= buckets || n <= 0 || c > math.MaxUint32 {
			return nil, errDamaged
		}
		h[i] = uint32(c)
		b = b[1+n:]
	}
	return &h, nil
}
