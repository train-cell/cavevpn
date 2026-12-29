// Package explain says in plain Greek and English what a reason code means and
// what a person can do. The recovery program prints these texts, and the table
// in docs/ipc.md is made from them, so an app can use the same words.
package explain

import "slices"

// Text is one explanation. Do is empty when there is nothing to do.
type Text struct{ What, Do string }

// Entry is one code in both languages.
type Entry struct {
	Code   string
	Group  string
	El, En Text
}

// Groups in the order they are documented.
const (
	Refusals = "Errors"
	States   = "Connection"
	Checks   = "Checks"
	Details  = "Details of an error"
	Files    = "Import files"
	Lists    = "Filter lists"
	Names    = "Why a name opens or not"
	Gateway  = "Home gateway"
	Updates  = "Updates"
	Numbers  = "Numbers that are missing"
	Notes    = "Notes and warnings"
)

// Lang picks a language from a locale such as el_GR.UTF-8. Everything that is
// not Greek reads English.
func Lang(locale string) string {
	if len(locale) >= 2 && (locale[0] == 'e' || locale[0] == 'E') && (locale[1] == 'l' || locale[1] == 'L') && (len(locale) == 2 || locale[2] == '_' || locale[2] == '-' || locale[2] == '.') {
		return "el"
	}
	return "en"
}

// For returns the text for a code. An unknown code gets a general one that
// names the code, because that is what somebody can search for.
func For(code, lang string) Text {
	if e, ok := index[code]; ok {
		if lang == "el" {
			return e.El
		}
		return e.En
	}
	if lang == "el" {
		return Text{"Άγνωστη αιτία: " + code + ".", "Άνοιξε τα διαγνωστικά."}
	}
	return Text{"Unknown reason: " + code + ".", "Open diagnostics."}
}

// Has reports whether a code has a text of its own.
func Has(code string) bool { _, ok := index[code]; return ok }

// All returns every entry in the order of the documentation.
func All() []Entry { return slices.Concat(table, lacking) }

var index = func() map[string]Entry {
	m := make(map[string]Entry, len(table)+len(lacking))
	for _, e := range All() {
		m[e.Code] = e
	}
	return m
}()
