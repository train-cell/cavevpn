package presets

import (
	"errors"
	"strings"
	"testing"
)

func TestP11_02AndE11_04MoviePresetStabilityAndNoAutoSwitch(t *testing.T) {
	ms := StartMovie("exit-de-1", "DE", "quad9", true)
	if ms.NonEssentialProbes {
		t.Fatal("movie preset must suspend non-essential background probes")
	}
	// Latency spike reports buffering cause without switching node or relaxing strict security (E12-01)
	act := ms.OnLatencyFluctuation(420)
	if act != "report_buffering_cause_only_no_switch" || ms.LockedExitID != "exit-de-1" || !ms.StrictProtection {
		t.Fatalf("movie preset altered node/policy on latency spike: act=%s state=%+v", act, ms)
	}
	// E11-04 streaming service rejects VPN -> MUST NOT switch exit, country, DNS, or policy
	unchanged, notice := ms.OnVideoServiceVPNRejection("stream-demo.invalid")
	if !unchanged || ms.LockedExitID != "exit-de-1" || ms.LockedCountry != "DE" || ms.LockedDNSProvider != "quad9" || !strings.Contains(notice, "Δεν έγινε αυτόματη αλλαγή") {
		t.Fatalf("E11-04 failed: unchanged=%v notice=%q state=%+v", unchanged, notice, ms)
	}
}

func TestP11_03AndE11_05ScopedDeviceGroupsTVAndCastingBoundary(t *testing.T) {
	gp := NewGroupPolicy()
	gp.Upsert(Device{ID: "dev-laptop", Group: "home", Mode: "full-tunnel"})
	gp.Upsert(Device{ID: "dev-tv", Group: "tv", Mode: "dns-only"})
	gp.Upsert(Device{ID: "dev-guest", Group: "", Mode: "unenrolled"})

	// E11-05: subnet/global LAN casting MUST be rejected; single private host /32 allowed on specific device
	if err := gp.AllowScopedCasting("dev-laptop", "192.168.1.0/24"); !errors.Is(err, ErrGlobalLANForbidden) {
		t.Fatalf("E11-05 must forbid global/subnet LAN allow for casting, got %v", err)
	}
	if err := gp.AllowScopedCasting("dev-laptop", "8.8.8.8"); !errors.Is(err, ErrGlobalLANForbidden) {
		t.Fatalf("E11-05 must forbid public IP casting target, got %v", err)
	}
	if err := gp.AllowScopedCasting("dev-laptop", "192.168.1.55"); err != nil {
		t.Fatalf("single private LAN TV host should succeed: %v", err)
	}

	// Unenrolled device remains completely unaffected (P11-03)
	if err := gp.AllowScopedCasting("dev-guest", "192.168.1.55"); !errors.Is(err, ErrUnenrolledDevice) {
		t.Fatalf("unenrolled device must not be modified: %v", err)
	}
	if gp.CoverageForDevice("dev-guest") != "untouched-unenrolled" {
		t.Fatal("guest device must report untouched-unenrolled")
	}
	if gp.CoverageForDevice("dev-tv") != "dns-filtering-only-no-ip-tunnel" {
		t.Fatal("TV must honestly report DNS-only coverage")
	}
	if gp.CoverageForDevice("dev-laptop") != "full-tunnel-with-scoped-cast-host" {
		t.Fatal("laptop must report full-tunnel-with-scoped-cast-host")
	}
}
