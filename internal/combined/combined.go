// Package combined answers one question about a profile: does it protect the
// way it promises right now, and if not, what is missing.
//
// Combined protection means an exit in another network, names answered inside
// that tunnel, every filter in force, both address families covered and no
// other way out. One missing part closes the profile. It is never replaced by
// something weaker without the owner's decision.
package combined

import (
	"slices"

	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Check is one promise with what was observed.
type Check struct {
	Name   string            `json:"name"`
	Result nethelper.Finding `json:"result"`
	// Required checks close a combined profile when they fail.
	Required bool `json:"required"`
}

// Verdict is the state of one profile.
type Verdict struct {
	// Complete means that every required promise was seen to hold.
	Complete bool     `json:"complete"`
	Missing  []string `json:"missing"`
	Checks   []Check  `json:"checks"`
}

// Silent says that the encrypted name service does not answer. No promise is
// broken by it: nothing is asked anywhere else. New names stop working, and
// what is open goes on.
func (v Verdict) Silent() bool {
	return slices.ContainsFunc(v.Checks, func(c Check) bool { return c.Name == "upstream" && c.Result.Status == "fail" })
}

// Evaluate lists the promises of a profile in the order a person should read
// them.
func Evaluate(p netstate.Profile, h nethelper.Health) Verdict {
	exit := p.Mode == netstate.ModeExit
	v := Verdict{Missing: []string{}}
	add := func(name string, f nethelper.Finding, required bool) {
		if f.Status == "" {
			f.Status = "unknown"
		}
		v.Checks = append(v.Checks, Check{name, f, required})
		if required && f.Status != "pass" {
			v.Missing = append(v.Missing, name)
		}
	}
	if exit {
		add("tunnel", h.Tunnel, true)
	}
	add("route", h.Route, p.Mode != netstate.ModeDNSOnly)
	add("resolver", h.Resolver, true)
	add("filters", everyFilter(p, h.Filters), p.Combined)
	add("upstream", h.Upstream, false)
	add("ipv4", covered(h.IPv4, exit), p.Combined)
	add("ipv6", covered(h.IPv6, exit), p.Combined)
	if exit {
		// Without an answer from outside the local proof still counts. Only a
		// different address speaks against it.
		add("address", h.Address, h.Address.Status == "fail")
	}
	v.Complete = len(v.Missing) == 0
	return v
}

// covered turns "this exit does not carry the family" into good news, because
// the family is then refused instead of sent another way.
func covered(f nethelper.Finding, exit bool) nethelper.Finding {
	if exit && f.Status == "unsupported" {
		f.Status, f.Code = "pass", "refused"
	}
	return f
}

func everyFilter(p netstate.Profile, f nethelper.Finding) nethelper.Finding {
	if !p.Combined || f.Status != "pass" {
		return f
	}
	for _, c := range netstate.Categories {
		if !slices.Contains(p.Filters, c) {
			return nethelper.Finding{Status: "fail", At: f.At}
		}
	}
	return f
}
