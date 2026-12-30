package engine

import (
	"slices"

	"github.com/train-cell/cavevpn/internal/dns"
)

// Combined protection promises five things for the network the computer is on: a
// confirmed public address of an exit, a line where the provider sees only the
// tunnel, nothing open to the network around, an exit that is there, and every
// filter. The profile itself and the checks take care of all but the filters and
// of an address that a person went on without. Those two are looked at here.
//
// Whoever asks for it while something is missing is refused and told what. When
// something goes missing later, because a person turns a filter off or a list is
// damaged, the connection stays: cutting it off would take away the protection
// that is still there. It says "limited" from that moment, and names it.

// The names go to the app in a refusal and in the state.
var missingFilter = map[string]string{dns.Malware: "filter-malware", dns.Phishing: "filter-phishing", dns.Trackers: "filter-trackers", dns.Ads: "filter-ads"}

// filterOn reports whether a list of this computer is in force for a category.
func (e *Engine) filterOn(category string) bool {
	return e.lib.Usable(category) && e.lib.Record(category).Enabled
}

// filtersOff names the filters of combined protection that are not there.
func filtersOff(on func(category string) bool) (missing []string) {
	for _, c := range dns.Order {
		if name := missingFilter[c]; name != "" && !on(c) {
			missing = append(missing, name)
		}
	}
	return missing
}

// unready names what a person has to set up before combined protection can begin.
func (e *Engine) unready(t target, verifier string) (missing []string, next string) {
	if t.local() && t.resolver == "" {
		missing, next = append(missing, "dns-provider"), "resolver.setUpstream"
	}
	if verifier == "" {
		missing = append(missing, "exit-ip-verifier")
	}
	if t.local() {
		if off := filtersOff(e.filterOn); len(off) > 0 {
			missing, next = append(missing, off...), orElse(next, "filters.setCategory")
		}
	}
	return missing, next
}

// lacking names what the combined profile that is up does not have at this
// moment, and why it is not all there. The caller holds mu.
func (e *Engine) lacking() (missing []string, reason string) {
	m := &e.m
	if m.f.phase != phaseActive || !m.link.combined() {
		return nil, ""
	}
	if m.f.exitIP != ipVerified {
		missing = append(missing, "confirmed-address") // the state says so by itself
	}
	switch {
	case m.link.local():
		if off := filtersOff(e.filterOn); len(off) > 0 {
			return append(missing, off...), ReasonFilters
		}
	case m.gatewayFilters == nil:
		missing = append(missing, "gateway-filters")
		return missing, ReasonFiltersUnknown
	default:
		if off := filtersOff(func(c string) bool { return slices.Contains(m.gatewayFilters, c) }); len(off) > 0 {
			return append(missing, off...), ReasonFilters
		}
	}
	return missing, ""
}
