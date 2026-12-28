package adapter

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLinuxAdapterRealVerifyAndNotHardcoded(t *testing.T) {
	now := time.Unix(1766920000, 0)
	var calls []string
	var nftApplied string
	wgUp := true
	guardActive := true

	runner := func(stdin string, name string, args ...string) (string, error) {
		cmd := name + " " + strings.Join(args, " ")
		calls = append(calls, cmd)
		switch {
		case name == "which":
			if args[0] == "nmcli" {
				return "", fmt.Errorf("not found")
			}
			return "/usr/bin/" + args[0], nil
		case name == "nft" && args[0] == "-f":
			nftApplied = stdin
			return "", nil
		case name == "nft" && args[0] == "list":
			if !guardActive {
				return "", fmt.Errorf("no such table")
			}
			return nftApplied, nil
		case name == "ip" && len(args) >= 3 && args[0] == "link" && args[1] == "show":
			if !wgUp {
				return "3: wg0: <POINTOPOINT,NOARP> mtu 1420 state DOWN", nil
			}
			return "3: wg0: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 state UNKNOWN", nil
		case name == "wg" && len(args) >= 3 && args[2] == "latest-handshakes":
			return fmt.Sprintf("peerPubKey\t%d\n", now.Unix()-4), nil
		case name == "dig" && strings.Contains(cmd, "ok.test"):
			return "10.77.99.10\n", nil
		case name == "dig" && strings.Contains(cmd, "blocked.test"):
			return "status: NXDOMAIN", nil
		case name == "ip" && len(args) >= 2 && args[0] == "route" && args[1] == "show":
			return "10.77.99.0/25 via 10.77.10.254 dev eth0\n", nil
		}
		return "", nil
	}

	a := NewLinux(runner)
	a.now = func() time.Time { return now }

	// E07-05: Missing NetworkManager reports honest Partial, not Full
	caps := a.DetectCapabilities()
	if caps.Protection != Partial || caps.ReasonCode != "NETWORK_MANAGER_OR_RESOLVED_MISSING" {
		t.Fatalf("expected honest Partial when nmcli absent, got %+v", caps)
	}

	cfg := map[string]string{
		"iface":                "wg0",
		"endpoint_ip":          "10.77.20.30",
		"endpoint_port":        "51820",
		"wgconf":               "[Interface]\nPrivateKey=test\n",
		"addr_v4":              "10.77.200.2/24",
		"addr_v6":              "fd77:200::2/64",
		"route_v4":             "10.77.99.0/24",
		"route_v6":             "fd77:99::/64",
		"dns_server":           "10.77.200.1",
		"require_guard":        "true",
		"detect_bypass_prefix": "10.77.99.0/25",
	}

	if err := a.Prepare(cfg); err != nil {
		t.Fatal(err)
	}
	if err := a.Guard(cfg); err != nil {
		t.Fatal(err)
	}
	if err := a.Activate(cfg); err != nil {
		t.Fatal(err)
	}

	vr, err := a.Verify(cfg)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if !vr.TunnelUp || !vr.GuardActive || !vr.DNSAllowedOK || !vr.DNSBlockedOK || vr.HandshakeAge != 4 {
		t.Fatalf("unexpected verify result: %+v", vr)
	}
	if len(vr.BypassRoutes) != 1 {
		t.Fatalf("expected TunnelVision bypass route detected, got %+v", vr.BypassRoutes)
	}

	// Prove Verify() is NOT hardcoded: turning tunnel DOWN must FAIL Verify()!
	wgUp = false
	vrDown, err := a.Verify(cfg)
	if err == nil || vrDown.TunnelUp || vrDown.FailureReason != "TUNNEL_DOWN" {
		t.Fatalf("Verify MUST fail when wg0 is down! got %+v err=%v", vrDown, err)
	}

	// TunnelCrack guard rejects public CIDR in lan_allow_cidr
	badCfg := map[string]string{"endpoint_ip": "10.77.20.30", "endpoint_port": "51820", "lan_allow_cidr": "203.0.113.0/24"}
	if err := a.Guard(badCfg); err == nil {
		t.Fatal("expected TunnelCrack rejection for public LAN CIDR")
	}

	if err := a.Restore(); err != nil {
		t.Fatal(err)
	}
}
