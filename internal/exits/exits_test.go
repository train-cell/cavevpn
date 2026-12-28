package exits

import (
	"errors"
	"testing"
)

func TestE04_03DuplicateFriendlyNameDisambiguationAndIDSelection(t *testing.T) {
	cat := NewCatalog()
	e1, err := cat.Add(Exit{ID: "exit-de-1", FriendlyName: "Frankfurt", CountryCode: "DE", SupportsIPv6: true, SupportsStrict: true})
	if err != nil {
		t.Fatal(err)
	}
	e2, err := cat.Add(Exit{ID: "exit-de-2", FriendlyName: "Frankfurt", CountryCode: "DE", SupportsIPv6: false, SupportsStrict: true})
	if err != nil {
		t.Fatal(err)
	}
	if e1.FriendlyName != "Frankfurt" || e2.FriendlyName != "Frankfurt (2)" {
		t.Fatalf("E04-03 expected disambiguated suffix, got %q and %q", e1.FriendlyName, e2.FriendlyName)
	}
	if err := cat.SelectByID("exit-de-2"); err != nil {
		t.Fatal(err)
	}
	if cat.SelectedID() != "exit-de-2" {
		t.Fatalf("selection must track ID, got %q", cat.SelectedID())
	}
}

func TestE04_04ConcurrentDeleteRevisionErrorAndNoPositionalShift(t *testing.T) {
	cat := NewCatalog()
	_, _ = cat.Add(Exit{ID: "exit-1", FriendlyName: "One", CountryCode: "DE"})
	_, _ = cat.Add(Exit{ID: "exit-2", FriendlyName: "Two", CountryCode: "NL"})
	_ = cat.SelectByID("exit-1")
	rev := cat.Revision()

	// First admin deletes exit-1 at current revision -> selectedID MUST clear (never jump to exit-2!)
	if err := cat.Delete("exit-1", rev); err != nil {
		t.Fatal(err)
	}
	if cat.SelectedID() != "" {
		t.Fatalf("E04-04 failed: deleting selected exit must clear selection, never connect/select next item by index (got %q)", cat.SelectedID())
	}

	// Second concurrent admin using stale revision MUST get STALE_REVISION
	if err := cat.Delete("exit-2", rev); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("E04-04 expected STALE_REVISION, got %v", err)
	}
	if len(cat.List()) != 1 || cat.List()[0].ID != "exit-2" {
		t.Fatalf("stale delete must not mutate catalog: %+v", cat.List())
	}
}

func TestE04_06PolicyWithoutEligibleEndpointExplainsWithoutSilentFallback(t *testing.T) {
	cat := NewCatalog()
	_, _ = cat.Add(Exit{ID: "exit-de", FriendlyName: "DE", CountryCode: "DE", SupportsIPv6: false, SupportsStrict: true})
	rep, err := cat.EvaluatePolicy(PolicyRequirement{CountryCode: "JP", RequireIPv6: true, RequireStrict: true})
	if !errors.Is(err, ErrNoEligible) {
		t.Fatalf("E04-06 expected ErrNoEligible, got %v (%+v)", err, rep)
	}
	if len(rep.EligibleIDs) != 0 || len(rep.Missing) < 2 {
		t.Fatalf("E04-06 expected clear missing reasons without silent country/policy downgrade: %+v", rep)
	}
}

func TestE06_06IndependentTunnelAndAppPrivateResolverCoverage(t *testing.T) {
	rep := AssessCoverage(true, true, true)
	if rep.TunnelStatus != "verified" || rep.DNSCategoryCoverage != "partial-app-private-resolver" || rep.Notice == "" {
		t.Fatalf("E06-06 expected independent tunnel=verified and partial DNS coverage: %+v", rep)
	}
	repFull := AssessCoverage(true, true, false)
	if repFull.DNSCategoryCoverage != "complete" {
		t.Fatalf("expected complete coverage when no app-private DoH bypass: %+v", repFull)
	}
}
