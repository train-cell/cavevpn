//go:build linux

package main

import "testing"

func TestConfined(t *testing.T) {
	for profiles, want := range map[string][2]string{
		"":                                {"", ""},
		"unbound (enforce)\nother (kill)": {"", "enforce"},
		"unbound (enforce)\ncavevpn-resolver (enforce)\n":                {"enforce", "enforce"},
		"cavevpn-resolver (complain)\n/usr/sbin/unbound (complain)\n":    {"complain", "complain"},
		"cavevpn-resolver-old (enforce)\nunbound//null-x (enforce)\nx\n": {"", ""},
	} {
		if ours, theirs := confined(profiles); ours != want[0] || theirs != want[1] {
			t.Errorf("%q: %q and %q, want %q", profiles, ours, theirs, want)
		}
	}
}
