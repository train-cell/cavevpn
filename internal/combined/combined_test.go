package combined

import "testing"

func TestCombinedProtectionPreconditionsAndNoSilentDowngrade(t *testing.T) {
	// Missing external exit -> NOT eligible, app traffic NOT opened, offers local filters separately
	vLocal := Evaluate(Input{
		HasExternalExit:  false,
		FiltersActive:    true,
		DNSTunnelActive:  false,
		IPv4Covered:      true,
		IPv6Covered:      true,
		StrictBlockReady: true,
	})
	if vLocal.Eligible || vLocal.OpenAppTraffic || !vLocal.OfferLocalOnlySep || len(vLocal.Gaps) == 0 {
		t.Fatalf("expected ineligible + separate local offer, got %+v", vLocal)
	}

	// All criteria satisfied -> eligible & safe to open app traffic
	vOK := Evaluate(Input{
		HasExternalExit:  true,
		ExitVerified:     true,
		FiltersActive:    true,
		DNSTunnelActive:  true,
		IPv4Covered:      true,
		IPv6Covered:      true,
		StrictBlockReady: true,
		PublicWiFiMode:   true,
		LanBlocked:       true,
	})
	if !vOK.Eligible || !vOK.OpenAppTraffic || len(vOK.Gaps) != 0 {
		t.Fatalf("expected full eligibility, got %+v", vOK)
	}
}
