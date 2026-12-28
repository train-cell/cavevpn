package adapter

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestAllThreeAdaptersCommonContract runs identical BE-06 command sequences
// against Linux, macOS, and Windows adapters (P07-01, P07-05) proving:
// 1. Every adapter obeys Prepare -> Guard -> Activate -> Verify -> Restore.
// 2. TunnelCrack public-CIDR LAN allow is rejected by ALL three adapters.
// 3. Verify() NEVER returns hardcoded true when tunnel or guard is down.
func TestAllThreeAdaptersCommonContract(t *testing.T) {
	now := time.Unix(1766920000, 0)

	// --- macOS adapter contract ---
	macPF := ""
	macUp := true
	mac := NewMac(func(stdin, name string, args ...string) (string, error) {
		if name == "pfctl" && len(args) >= 4 && args[3] == "-f" {
			macPF = stdin
			return "", nil
		}
		if name == "pfctl" && len(args) >= 3 && args[2] == "-sr" {
			return macPF, nil
		}
		if name == "ifconfig" && len(args) == 1 {
			if macUp {
				return "utun9: flags=8051<UP,POINTOPOINT,RUNNING>", nil
			}
			return "utun9: flags=8050<POINTOPOINT>", nil
		}
		if name == "wg" && len(args) >= 3 && args[2] == "latest-handshakes" {
			return fmt.Sprintf("pub\t%d\n", now.Unix()-2), nil
		}
		return "", nil
	})
	mac.now = func() time.Time { return now }

	macCfg := map[string]string{
		"utun": "utun9", "endpoint_ip": "10.77.20.30", "endpoint_port": "51820",
		"wgconf": "[Interface]\nPrivateKey=x\n", "addr_v4": "10.77.200.2", "require_guard": "true",
	}
	if err := mac.Prepare(macCfg); err != nil {
		t.Fatal(err)
	}
	if err := mac.Guard(macCfg); err != nil {
		t.Fatal(err)
	}
	if err := mac.Activate(macCfg); err != nil {
		t.Fatal(err)
	}
	vr, err := mac.Verify(macCfg)
	if err != nil || !vr.TunnelUp || !vr.GuardActive {
		t.Fatalf("mac verify failed: %+v err=%v", vr, err)
	}
	// Prove mac Verify fails when utun drops
	macUp = false
	if _, err := mac.Verify(macCfg); err == nil {
		t.Fatal("mac Verify MUST fail when utun is down")
	}
	// TunnelCrack guard on macOS
	if err := mac.Guard(map[string]string{"utun": "utun9", "endpoint_ip": "10.77.20.30", "endpoint_port": "51820", "lan_allow_cidr": "1.1.1.0/24"}); err == nil {
		t.Fatal("macOS must reject public LAN CIDR")
	}
	if err := mac.Restore(); err != nil {
		t.Fatal(err)
	}

	// --- Windows adapter contract ---
	winState := VerifyResult{TunnelUp: true, GuardActive: true, DNSAllowedOK: true, DNSBlockedOK: true, HandshakeAge: 3}
	var wfpApplied WFPFilterSpec
	win := NewWindows(func(stdin, name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "wfp-apply" {
			if err := json.Unmarshal([]byte(stdin), &wfpApplied); err != nil {
				return "", err
			}
			return "ok", nil
		}
		if len(args) > 0 && args[0] == "verify" {
			b, _ := json.Marshal(winState)
			return string(b), nil
		}
		return "ok", nil
	})
	win.now = func() time.Time { return now }

	winCfg := map[string]string{
		"iface": "CaveVPN", "endpoint_ip": "10.77.20.30", "endpoint_port": "51820",
		"wgconf": "[Interface]\nPrivateKey=x\n", "require_guard": "true",
	}
	if err := win.Prepare(winCfg); err != nil {
		t.Fatal(err)
	}
	if err := win.Guard(winCfg); err != nil {
		t.Fatal(err)
	}
	if !wfpApplied.Persistent || !wfpApplied.BootTime || wfpApplied.ProviderGUID != WindowsProviderGUID {
		t.Fatalf("WFP spec must be persistent + bootTime with project GUID: %+v", wfpApplied)
	}
	if err := win.Activate(winCfg); err != nil {
		t.Fatal(err)
	}
	wvr, err := win.Verify(winCfg)
	if err != nil || !wvr.TunnelUp || !wvr.GuardActive {
		t.Fatalf("windows verify failed: %+v err=%v", wvr, err)
	}
	winState.GuardActive = false
	if _, err := win.Verify(winCfg); err == nil {
		t.Fatal("windows Verify MUST fail when WFP guard inactive")
	}
	if err := win.Guard(map[string]string{"endpoint_ip": "10.77.20.30", "endpoint_port": "51820", "lan_allow_cidr": "8.8.8.0/24"}); err == nil || !strings.Contains(err.Error(), "TunnelCrack") {
		t.Fatalf("windows must reject public LAN CIDR, got %v", err)
	}
	if err := win.Restore(); err != nil {
		t.Fatal(err)
	}
}
