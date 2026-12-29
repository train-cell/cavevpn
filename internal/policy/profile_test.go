package policy

import "testing"

func TestModeInvariantsTable(t *testing.T) {
	cases := []struct {
		name    string
		profile Profile
		wantOK  bool
	}{
		{"valid local filters", Profile{Mode: LocalFilter, Filters: true, UpstreamDoTChosen: true, FailureMode: "keep-last"}, true},
		{"local filter missing DoT choice", Profile{Mode: LocalFilter, Filters: true, UpstreamDoTChosen: false, FailureMode: "keep-last"}, false},
		{"local filter with exit invalid", Profile{Mode: LocalFilter, Filters: true, UpstreamDoTChosen: true, HasExit: true, FailureMode: "keep-last"}, false},
		{"valid direct", Profile{Mode: Direct, HasExit: true, FailureMode: "block"}, true},
		{"direct without exit", Profile{Mode: Direct, HasExit: false, FailureMode: "block"}, false},
		{"public wifi with LAN forbidden", Profile{Mode: Direct, HasExit: true, PublicWiFiRule: true, LanAccess: true, FailureMode: "block"}, false},
		{"public wifi without LAN valid", Profile{Mode: Direct, HasExit: true, PublicWiFiRule: true, LanAccess: false, FailureMode: "block"}, true},
		{"valid home gateway", Profile{Mode: HomeGateway, HasGateway: true, FailureMode: "keep-last"}, true},
		{"valid gateway exit combined", Profile{Mode: GatewayExit, HasGateway: true, HasExit: true, Filters: true, FailureMode: "block", Preset: "combined"}, true},
		{"combined with LAN forbidden", Profile{Mode: GatewayExit, HasGateway: true, HasExit: true, Filters: true, FailureMode: "block", LanAccess: true, Preset: "combined"}, false},
		{"combined with keep-last forbidden", Profile{Mode: GatewayExit, HasGateway: true, HasExit: true, Filters: true, FailureMode: "keep-last", Preset: "combined"}, false},
		{"strict block with app exclusions forbidden", Profile{Mode: Direct, HasExit: true, FailureMode: "block", AppExclusions: []string{"app1"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := Validate(tc.profile)
			if tc.wantOK && len(errs) > 0 {
				t.Fatalf("expected valid, got %v", errs)
			}
			if !tc.wantOK && len(errs) == 0 {
				t.Fatalf("expected violation for %+v", tc.profile)
			}
		})
	}
}

func TestSchemaSyncAndManagedPolicy(t *testing.T) {
	if err := CheckAgentUISchemaSync(1, 1); err != nil {
		t.Fatalf("matching schema should pass: %v", err)
	}
	if err := CheckAgentUISchemaSync(1, 2); err == nil {
		t.Fatal("expected mismatch rejection without downgrade")
	}

	w := CheckManagedOSCompatibility(
		Profile{Mode: Direct, HasExit: true, Filters: true, FailureMode: "block"},
		ManagedOSPolicy{DNSLockedByOS: true, FirewallLockedByOS: true},
	)
	if len(w) != 2 {
		t.Fatalf("expected 2 managed OS policy warnings, got %v", w)
	}
}
