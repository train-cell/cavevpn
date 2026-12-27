package routing

import (
	"errors"
	"strings"
	"testing"
)

func TestStrictGatewayExitDropsWithoutWANFallbackAndFlushesConntrack(t *testing.T) {
	p := &Path{GatewayUp: true, ExitUp: true, ExitSupports6: true, ConntrackOpen: 14}
	p.Switch(KindGatewayExit, "10.77.200.1")
	if p.Namespace != "cvpn-strict-exit" || p.HasWANRoute || p.ConntrackOpen != 0 {
		t.Fatalf("strict GATEWAY_EXIT must isolate netns, remove WAN route, flush conntrack: %+v", p)
	}
	if !p.Reachable() {
		t.Fatal("expected GATEWAY_EXIT reachable while both legs up")
	}
	p.ConntrackOpen = 9
	p.OnExitDrop()
	if p.Reachable() || p.ConntrackOpen != 0 || p.HasWANRoute {
		t.Fatalf("T05/E09-01 violation: exit drop must block traffic without WAN fallback: %+v", p)
	}

	cmds, err := RenderStrictNetnsCommands("cvpn-strict-exit", "wg-home", "wg-exit", "10.77.20.30", "fd77:20::30")
	if err != nil || len(cmds) < 8 || !strings.Contains(cmds[6], "dev wg-exit") {
		t.Fatalf("unexpected strict netns commands: %v err=%v", cmds, err)
	}
}

func TestE06_03AndE09_02To06EdgeCases(t *testing.T) {
	// E06-03: Isolated per-profile DNS caches never leak policy across profiles
	reg := NewProfileDNSRegistry()
	reg.Put("profile-home", "tracker.test", "10.77.99.50")
	reg.Put("profile-strict", "tracker.test", "NXDOMAIN")
	vHome, _ := reg.Lookup("profile-home", "tracker.test")
	vStrict, _ := reg.Lookup("profile-strict", "tracker.test")
	if vHome != "10.77.99.50" || vStrict != "NXDOMAIN" {
		t.Fatalf("E06-03 cache isolation failed: home=%q strict=%q", vHome, vStrict)
	}
	if _, ok := reg.Lookup("profile-other", "tracker.test"); ok {
		t.Fatal("E06-03 unknown profile must not see cached entries from another profile")
	}

	// E09-02: IPv4-only exit blocks IPv6 instead of leaking over WAN
	p4 := &Path{GatewayUp: true, ExitUp: true, ExitSupports6: false}
	p4.Switch(KindGatewayExit, "10.77.200.1")
	if !p4.IPv6Blocked || p4.HasWANRoute {
		t.Fatalf("E09-02 IPv4-only exit must block IPv6 without WAN leak: %+v", p4)
	}

	// E09-03: Missing kernel capability reports honest unsupported error
	if err := CheckCapabilities(Capabilities{HasNftables: false, HasIPNetns: true, HasWireGuard: true}); !errors.Is(err, ErrUnsupportedKernel) {
		t.Fatalf("E09-03 expected ErrUnsupportedKernel, got %v", err)
	}
	if err := CheckCapabilities(Capabilities{HasNftables: true, HasIPNetns: true, HasWireGuard: true}); err != nil {
		t.Fatalf("expected full capabilities ok, got %v", err)
	}

	// E09-04: Overlapping CIDR detected BEFORE route mutation
	if err := CheckCIDROverlap([]string{"10.77.100.0/24", "192.168.1.0/24"}, "10.77.100.128/25"); !errors.Is(err, ErrCIDROverlap) {
		t.Fatalf("E09-04 expected ErrCIDROverlap, got %v", err)
	}
	if err := CheckCIDROverlap([]string{"10.77.100.0/24"}, "10.77.200.0/24"); err != nil {
		t.Fatalf("non-overlapping CIDR must succeed, got %v", err)
	}

	// E09-05: PMTU clamping keeps firewall active
	if err := p4.ApplyPMTU(1280); err != nil || p4.MTU != 1280 || !p4.FirewallUp {
		t.Fatalf("E09-05 PMTU adjustment must keep firewall up: %+v err=%v", p4, err)
	}
	if err := p4.ApplyPMTU(500); err == nil {
		t.Fatal("expected rejection of unsafe sub-1280 MTU")
	}

	// E09-06: Power loss mid-transition recovers strictly to BLOCKED with recovery console reachable
	p4.ExitUp = false
	st, console := p4.RecoverAfterPowerLoss(true)
	if st != "BLOCKED" || !console || p4.HasWANRoute || !p4.FirewallUp {
		t.Fatalf("E09-06 power loss recovery failed: state=%s console=%v path=%+v", st, console, p4)
	}
}
