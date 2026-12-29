package advice

import (
	"regexp"
	"strings"
	"testing"
)

func TestRulesExplainTheState(t *testing.T) {
	f := Facts{Topic: State, State: "BLOCKED", Reason: "TUNNEL_LOST", Checks: []Check{
		{"tunnel", "fail", "NO_HANDSHAKE"}, {"dns", "unknown", ""}, {"block", "pass", ""}, {"egressV6", "pass", "FAMILY_BLOCKED"}, {"route", "fail", "TUNNEL_LOST"}}}
	got := f.Rules("en")
	for _, want := range []string{"Traffic is stopped for protection.", "Tunnel: ", "IPv6: ", "Not confirmed yet: DNS."} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	if strings.Contains(got, "Block") || strings.Contains(got, "Route") {
		t.Errorf("a check that passed, or the same reason twice:\n%s", got)
	}
	if greek := f.Rules("el"); !strings.Contains(greek, "Σήραγγα: ") || regexp.MustCompile(`\b[A-Z]+_[A-Z]+\b`).MatchString(greek+got) {
		t.Errorf("not in Greek, or a code instead of a sentence:\n%s", greek)
	}
}

func TestRulesCompareOnlyWhatWasMeasured(t *testing.T) {
	x := func(rank string, ms int64) Exit { return Exit{Rank: rank, Ms: ms, V4: true, IP: "verified"} }
	for name, c := range map[string]struct {
		exits     []Exit
		want, not string
	}{
		"none measured": {[]Exit{x("NOT_MEASURED", 0), x("NOT_MEASURED", 0)}, "it is not known which one is faster", "comes first"},
		"one measured":  {[]Exit{x("MEASURED", 20), x("UNREACHABLE", 0)}, "there is no comparison of speed", "comes first"},
		"two measured":  {[]Exit{x("MEASURED", 20), x("MEASURED", 45)}, "Exit 1 comes first in the measurement.", "not known"},
	} {
		got := Facts{Topic: Exits, Exits: c.exits}.Rules("en")
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	got := Facts{Topic: Exits, Exits: []Exit{x("MEASURED", 20), {Rank: "IN_USE", V4: true, V6: true, IP: "mismatch", InUse: true}}, More: 3}.Rules("en")
	for _, want := range []string{"Exit 1: answered in 20 ms, carries only IPv4, the public address is confirmed.", "in use now", "not the expected one", "3 more fit", "stays with the exit in use"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	if got := (Facts{Topic: Exits, Missing: []string{"no-dns"}}).Rules("en"); !strings.Contains(got, "brings no DNS of its own") || strings.Contains(got, "Exit 1") {
		t.Errorf("no exit fits:\n%s", got)
	}
}
