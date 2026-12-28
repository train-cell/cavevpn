// Package rank implements verifiable Recommended Exit ordering (P09-05, section 6):
//  1. Strict policy compatibility filter (country, trust, filters, IPv6, lockdown) —
//     incompatible exits are EXCLUDED, never silently chosen.
//  2. Availability + valid RTT samples (missing RTT = Infinity, NEVER 0 ms).
//  3. Ties prefer the currently active exit for stability (especially in Movie preset).
package rank

import (
	"math"
	"sort"
)

type Exit struct {
	ID         string
	Country    string
	Trusted    bool
	Filters    bool
	IPv6       bool
	Lockdown   bool
	Available  bool
	RttSamples []int // median RTT computed from valid samples; empty => unmeasured
	Active     bool
}

type Requirements struct {
	Country         string // optional; if set, NEVER silently switches to another country
	RequireTrusted  bool
	RequireFilters  bool
	RequireIPv6     bool
	RequireLockdown bool
	MovieLocked     bool // locks currently active compliant exit to avoid playback interruption
}

type Ranked struct {
	Exit      Exit
	MedianRTT *int
	Reason    string
}

func MedianRTT(samples []int) *int {
	valid := make([]int, 0, len(samples))
	for _, s := range samples {
		if s > 0 {
			valid = append(valid, s)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	sort.Ints(valid)
	m := valid[len(valid)/2]
	return &m
}

// Order filters exits by strict policy compatibility and ranks compliant exits.
func Order(exits []Exit, req Requirements) []Ranked {
	var eligible []Ranked
	for _, e := range exits {
		if !e.Available {
			continue
		}
		if req.Country != "" && e.Country != req.Country {
			continue
		}
		if req.RequireTrusted && !e.Trusted {
			continue
		}
		if req.RequireFilters && !e.Filters {
			continue
		}
		if req.RequireIPv6 && !e.IPv6 {
			continue
		}
		if req.RequireLockdown && !e.Lockdown {
			continue
		}
		med := MedianRTT(e.RttSamples)
		reason := "no_measurement"
		if med != nil {
			reason = "measured_median_rtt"
		}
		if e.Active && req.MovieLocked {
			reason = "movie_locked_active_exit"
		}
		eligible = append(eligible, Ranked{Exit: e, MedianRTT: med, Reason: reason})
	}

	sort.SliceStable(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		// Movie preset locks compliant active exit at #1
		if req.MovieLocked && a.Exit.Active != b.Exit.Active {
			return a.Exit.Active
		}
		// Measured RTT always beats unmeasured (unmeasured = MaxInt, NEVER 0!)
		ar := math.MaxInt
		if a.MedianRTT != nil {
			ar = *a.MedianRTT
		}
		br := math.MaxInt
		if b.MedianRTT != nil {
			br = *b.MedianRTT
		}
		if ar != br {
			return ar < br
		}
		// Tie-break prefers already active exit
		if a.Exit.Active != b.Exit.Active {
			return a.Exit.Active
		}
		return a.Exit.ID < b.Exit.ID
	})
	return eligible
}
