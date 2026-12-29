// Package advice writes a short text for a person: what the state of the
// connection means, or how the exits compare.
//
// Everything starts from Facts, which hold only fixed codes and numbers. There
// is no field for the name of an exit, an address or a domain, so none can get
// into a text or to a model.
package advice

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/train-cell/cavevpn/internal/explain"
)

// Topics a person can ask about.
const (
	State = "state"
	Exits = "exits"
)

// Facts are all that a text is made from.
type Facts struct {
	Topic   string
	State   string // of the connection
	Reason  string
	Checks  []Check
	Numbers []Number
	Exits   []Exit   // the ones that fit the profile, best first
	More    int      // how many others fit as well
	Missing []string // why none fits
}

// Check is one finding behind the state.
type Check struct{ Name, Status, Reason string }

// Number is one aggregate of the session, named as in the telemetry contract.
type Number struct {
	Name  string
	Value int64
}

// Exit is an exit without its name. People and models call it by its place in
// the list, starting with 1.
type Exit struct {
	Rank   string // why it stands where it stands, as in exits.Rank
	Ms     int64  // median round trip, when it was measured
	V4, V6 bool
	IP     string // status of the public address
	InUse  bool
}

// Same reports whether both describe the same moment of the connection.
func (f Facts) Same(g Facts) bool { return f.State == g.State && f.Reason == g.Reason }

type pair struct{ el, en string }

func (p pair) in(lang string) string {
	if lang == "el" {
		return p.el
	}
	return p.en
}

var checkNames = map[string]pair{
	"tunnel": {"Σήραγγα", "Tunnel"}, "route": {"Διαδρομή", "Route"}, "block": {"Φραγμός", "Block"},
	"dns": {"DNS", "DNS"}, "egressV4": {"IPv4", "IPv4"}, "egressV6": {"IPv6", "IPv6"},
}

// Rules is what the fixed rules say. It never fails and never guesses: what is
// not known is named as not known.
func (f Facts) Rules(lang string) string {
	if f.Topic == Exits {
		return f.exitRules(lang)
	}
	lines := []string{explain.State(f.State, lang)}
	add := func(prefix, code string) {
		t := explain.For(code, lang)
		lines = append(lines, prefix+strings.TrimSpace(t.What+" "+t.Do))
	}
	if f.Reason != "" {
		add("", f.Reason)
	}
	var open []string
	for _, c := range f.Checks {
		name, ok := checkNames[c.Name]
		switch {
		case !ok || c.Status == "pass" && c.Reason == "" || c.Reason != "" && c.Reason == f.Reason:
		case c.Reason != "":
			add(name.in(lang)+": ", c.Reason)
		case c.Status == "pending" || c.Status == "unknown":
			open = append(open, name.in(lang))
		}
	}
	if len(open) > 0 {
		lines = append(lines, pair{"Δεν έχει επιβεβαιωθεί ακόμη: ", "Not confirmed yet: "}.in(lang)+strings.Join(open, ", ")+".")
	}
	return strings.Join(lines, "\n")
}

func (f Facts) exitRules(lang string) string {
	if len(f.Exits) == 0 {
		lines := []string{explain.For("NO_SAFE_EXIT", lang).What}
		for _, m := range f.Missing {
			t := explain.For(m, lang)
			lines = append(lines, strings.TrimSpace(t.What+" "+t.Do))
		}
		return strings.Join(lines, "\n")
	}
	var lines []string
	measured, kept := 0, 0
	for i, x := range f.Exits {
		var parts []string
		say := func(p pair) { parts = append(parts, p.in(lang)) }
		switch {
		case x.Rank == "MEASURED":
			measured++
			ms := strconv.FormatInt(x.Ms, 10)
			say(pair{"απάντησε σε " + ms + " ms", "answered in " + ms + " ms"})
		case x.Rank == "UNREACHABLE":
			say(pair{"δεν απάντησε στη μέτρηση", "did not answer the measurement"})
		default:
			say(pair{"δεν έχει μετρηθεί", "not measured"})
		}
		switch {
		case x.V4 && x.V6:
			say(pair{"μεταφέρει IPv4 και IPv6", "carries IPv4 and IPv6"})
		case x.V4:
			say(pair{"μεταφέρει μόνο IPv4", "carries only IPv4"})
		case x.V6:
			say(pair{"μεταφέρει μόνο IPv6", "carries only IPv6"})
		}
		switch x.IP {
		case "verified":
			say(pair{"η δημόσια διεύθυνση είναι επιβεβαιωμένη", "the public address is confirmed"})
		case "mismatch":
			say(pair{"η δημόσια διεύθυνση δεν είναι η αναμενόμενη", "the public address is not the expected one"})
		default:
			say(pair{"η δημόσια διεύθυνση δεν είναι επιβεβαιωμένη", "the public address is not confirmed"})
		}
		if x.InUse {
			kept = i + 1
			say(pair{"χρησιμοποιείται τώρα", "in use now"})
		}
		lines = append(lines, fmt.Sprintf("%s %d: %s.", pair{"Έξοδος", "Exit"}.in(lang), i+1, strings.Join(parts, ", ")))
	}
	if f.More > 0 {
		lines = append(lines, fmt.Sprintf(pair{"Ταιριάζουν και άλλες %d.", "%d more fit as well."}.in(lang), f.More))
	}
	switch {
	case measured == 0:
		lines = append(lines, pair{"Καμία δεν έχει απαντήσει σε μέτρηση, οπότε δεν είναι γνωστό ποια είναι πιο γρήγορη. Κάνε μια μέτρηση.",
			"None has answered a measurement, so it is not known which one is faster. Measure them."}.in(lang))
	case f.Exits[0].Rank == "MEASURED" && measured > 1:
		lines = append(lines, pair{"Πρώτη στη μέτρηση είναι η έξοδος 1.", "Exit 1 comes first in the measurement."}.in(lang))
	case measured == 1:
		lines = append(lines, pair{"Μόνο μία έχει απαντήσει σε μέτρηση, οπότε δεν υπάρχει σύγκριση ταχύτητας.",
			"Only one has answered a measurement, so there is no comparison of speed."}.in(lang))
	}
	if kept > 1 {
		lines = append(lines, pair{"Η σύνδεση μένει στην έξοδο που χρησιμοποιείται, μέχρι να διαλέξεις άλλη.",
			"The connection stays with the exit in use until you choose another one."}.in(lang))
	}
	return strings.Join(lines, "\n")
}
