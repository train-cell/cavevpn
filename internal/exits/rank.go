package exits

import (
	"cmp"
	"slices"
	"time"
)

// Reasons for the place of an exit in the list.
const (
	RankMeasured    = "MEASURED"
	RankNotMeasured = "NOT_MEASURED"
	RankUnreachable = "UNREACHABLE"
	RankInUse       = "IN_USE"
	RankDisabled    = "DISABLED"
	RankExpired     = "EXPIRED"
)

// Option is an exit as far as choosing is concerned.
type Option struct {
	ID         string
	Enabled    bool
	Expired    bool
	InUse      bool
	Families   []string
	HasDNS     bool
	ExpectedIP bool
	// Samples are the measured round trips. No samples means nobody knows, which
	// is neither good nor bad.
	Samples []time.Duration
	Down    bool // the last measurement got no answer
}

// Median is the middle of the samples, so one slow answer does not decide.
func Median(s []time.Duration) (time.Duration, bool) {
	if len(s) == 0 {
		return 0, false
	}
	s = slices.Sorted(slices.Values(s))
	return s[(len(s)-1)/2], true
}

// Place is the position of an exit. Position 0 means it has none.
type Place struct {
	Position int
	Reason   string
}

// Rank orders exits by their median round trip. An exit without a measurement
// gets no position: it must not look fast or slow.
func Rank(options []Option) map[string]Place {
	out := map[string]Place{}
	var known []Option
	for _, o := range options {
		_, measured := Median(o.Samples)
		switch {
		case !o.Enabled:
			out[o.ID] = Place{0, RankDisabled}
		case o.Expired:
			out[o.ID] = Place{0, RankExpired}
		case o.Down:
			out[o.ID] = Place{0, RankUnreachable}
		case measured:
			known = append(known, o)
		case o.InUse:
			out[o.ID] = Place{0, RankInUse}
		default:
			out[o.ID] = Place{0, RankNotMeasured}
		}
	}
	slices.SortStableFunc(known, func(a, b Option) int {
		x, _ := Median(a.Samples)
		y, _ := Median(b.Samples)
		if c := cmp.Compare(x.Round(time.Millisecond), y.Round(time.Millisecond)); c != 0 {
			return c
		}
		if a.InUse != b.InUse { // a tie is no reason to change
			if a.InUse {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	for i, o := range known {
		out[o.ID] = Place{i + 1, RankMeasured}
	}
	return out
}

// Need is what a profile requires of an exit.
type Need struct {
	Allowed    []string // empty allows every exit
	DNS        bool     // names are resolved by the exit
	ExpectedIP bool     // the public address must be verifiable
	KeepInUse  bool     // do not change the exit while a movie plays
}

// Why an exit does not fit.
const (
	NoExit       = "no-exit"
	NotAllowed   = "not-allowed"
	Disabled     = "disabled"
	Expired      = "expired"
	NoDNS        = "no-dns"
	NoExpectedIP = "no-expected-ip"
)

// Fits explains what an exit lacks. Nothing means it fits.
func (n Need) Fits(o Option) (missing []string) {
	if len(n.Allowed) > 0 && !slices.Contains(n.Allowed, o.ID) {
		missing = append(missing, NotAllowed)
	}
	if !o.Enabled {
		missing = append(missing, Disabled)
	}
	if o.Expired {
		missing = append(missing, Expired)
	}
	if n.DNS && !o.HasDNS {
		missing = append(missing, NoDNS)
	}
	if n.ExpectedIP && !o.ExpectedIP {
		missing = append(missing, NoExpectedIP)
	}
	return missing
}

// Choose picks the best exit that fits. When none does, it says what is missing
// instead of lowering a requirement.
func (n Need) Choose(options []Option) (id string, missing []string) {
	var fit []Option
	why := map[string]bool{}
	for _, o := range options {
		m := n.Fits(o)
		if len(m) == 0 {
			fit = append(fit, o)
		}
		for _, w := range m {
			why[w] = true
		}
	}
	if len(fit) == 0 {
		if len(options) == 0 {
			why[NoExit] = true
		}
		for w := range why {
			missing = append(missing, w)
		}
		slices.Sort(missing)
		return "", missing
	}
	places := Rank(fit)
	score := func(o Option) int {
		p := places[o.ID]
		switch {
		case n.KeepInUse && o.InUse:
			return -1
		case p.Position > 0:
			return p.Position
		case o.Down:
			return 1 << 20
		}
		return 1 << 10
	}
	slices.SortStableFunc(fit, func(a, b Option) int { return cmp.Compare(score(a), score(b)) })
	return fit[0].ID, nil
}
