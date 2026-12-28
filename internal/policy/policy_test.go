package policy

import (
	"strings"
	"testing"
	"time"
)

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

func TestCompilerProtectionAndTunnelCrackGuard(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// Reject bypass of non-bypassable protection rule
	_, err := Compile([]Rule{
		{Name: "allow-override", Priority: 1, Action: ActionAccept, Scope: "malware"},
		{Name: "block-malware", Priority: 10, Protection: true, Action: ActionDrop, Scope: "malware"},
	}, now)
	if err == nil {
		t.Fatal("expected bypass error")
	}

	// Reject TunnelCrack public CIDR in lan-allow (E09-08)
	_, err = Compile([]Rule{
		{Name: "rogue-lan", Priority: 5, Action: ActionAccept, Scope: "lan-allow", DestCIDR: "198.51.100.0/24"},
	}, now)
	if err == nil {
		t.Fatal("expected TunnelCrack rejection for public CIDR")
	}

	// Allow valid RFC1918 LAN lease and drop expired lease
	compiled, err := Compile([]Rule{
		{Name: "valid-lan", Priority: 5, Action: ActionAccept, Scope: "lan-allow", DestCIDR: "192.168.1.0/24", ExpiresAt: now.Add(15 * time.Minute)},
		{Name: "expired-lan", Priority: 5, Action: ActionAccept, Scope: "lan-allow", DestCIDR: "10.0.0.0/24", ExpiresAt: now.Add(-1 * time.Minute)},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled) != 1 || compiled[0].Name != "valid-lan" {
		t.Fatalf("unexpected compiled rules: %+v", compiled)
	}

	// Render nftables & PF anchor safely
	nft, err := RenderNftables("10.77.20.30", 51820, "wg0", 51820, compiled)
	if err != nil || !strings.Contains(nft, "policy drop;") || !strings.Contains(nft, "192.168.1.0/24") {
		t.Fatalf("unexpected nftables output: %v\n%s", err, nft)
	}
	pf, err := RenderMacPFAnchor("10.77.20.30", 51820, "utun7", []string{"192.168.1.0/24"})
	if err != nil || !strings.Contains(pf, "block drop out all") {
		t.Fatalf("unexpected pf output: %v\n%s", err, pf)
	}
	if _, err := RenderMacPFAnchor("10.77.20.30", 51820, "utun7", []string{"8.8.8.0/24"}); err == nil {
		t.Fatal("expected PF TunnelCrack rejection")
	}
}

func TestE12_04AndE12_05SchemaSyncAndManagedOSPolicy(t *testing.T) {
	if err := CheckAgentUISchemaSync(1, 1); err != nil {
		t.Fatalf("matching schema should pass: %v", err)
	}
	if err := CheckAgentUISchemaSync(1, 2); err == nil {
		t.Fatal("E12-04 expected mismatch rejection without downgrade")
	}

	w := CheckManagedOSCompatibility(
		Profile{Mode: Direct, HasExit: true, Filters: true, FailureMode: "block"},
		ManagedOSPolicy{DNSLockedByOS: true, FirewallLockedByOS: true},
	)
	if len(w) != 2 {
		t.Fatalf("E12-05 expected 2 managed OS policy warnings, got %v", w)
	}
}
