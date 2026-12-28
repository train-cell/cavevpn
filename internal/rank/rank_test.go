package rank

import "testing"

func TestRankExcludesIncompatibleNeverZeroesMissingRTTAndLocksMovie(t *testing.T) {
	exits := []Exit{
		{ID: "e-unmeasured", Country: "DE", Trusted: true, Filters: true, IPv6: true, Lockdown: true, Available: true, RttSamples: nil},
		{ID: "e-fast-no-v6", Country: "DE", Trusted: true, Filters: true, IPv6: false, Lockdown: true, Available: true, RttSamples: []int{5, 6, 7}},
		{ID: "e-slow-active", Country: "DE", Trusted: true, Filters: true, IPv6: true, Lockdown: true, Available: true, RttSamples: []int{40, 42, 44}, Active: true},
		{ID: "e-fast-v6", Country: "DE", Trusted: true, Filters: true, IPv6: true, Lockdown: true, Available: true, RttSamples: []int{18, 20, 22}},
		{ID: "e-other-country", Country: "NL", Trusted: true, Filters: true, IPv6: true, Lockdown: true, Available: true, RttSamples: []int{3}},
	}

	req := Requirements{Country: "DE", RequireTrusted: true, RequireFilters: true, RequireIPv6: true, RequireLockdown: true}
	got := Order(exits, req)
	if len(got) != 3 {
		t.Fatalf("expected 3 policy-compliant DE exits, got %d", len(got))
	}
	// Fastest measured beats slow active, which beats unmeasured (never 0 ms!)
	if got[0].Exit.ID != "e-fast-v6" || got[1].Exit.ID != "e-slow-active" || got[2].Exit.ID != "e-unmeasured" {
		t.Fatalf("unexpected order: %+v", got)
	}
	if got[2].MedianRTT != nil || got[2].Reason != "no_measurement" {
		t.Fatalf("unmeasured exit must remain nil/no_measurement: %+v", got[2])
	}

	// Movie preset keeps active compliant exit locked at #1
	req.MovieLocked = true
	gotMovie := Order(exits, req)
	if gotMovie[0].Exit.ID != "e-slow-active" {
		t.Fatalf("movie preset must lock active exit, got %s", gotMovie[0].Exit.ID)
	}
}
