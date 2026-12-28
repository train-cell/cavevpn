// Package adapter: WindowsAdapter (P07-03, ADR-0003, ADR-0004, D-04 pending).
// Delegates strictly to the project-owned Windows Filtering Platform (WFP)
// provider/sublayer helper (native/windows/wfp_guard.go using fwpuclnt.dll
// persistent & boot-time filters) and wireguard.dll inside cavevpn-agent
// Windows service — NEVER uses fake `netsh wfp` commands or disables Defender
// Firewall / EDR / GPO. Runtime verification requires real Windows 11 x64 (D-04).
package adapter

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/policy"
)

const (
	WindowsProviderGUID = "{7c4d6f12-2d40-4a8e-9b7a-0f1d5a2b3c4e}"
	WindowsSublayerGUID = "{8e5f7023-3e51-4b9f-ac8b-102e6b3c4d5f}"
)

type WFPFilterSpec struct {
	ProviderGUID string   `json:"providerGuid"`
	SublayerGUID string   `json:"sublayerGuid"`
	Persistent   bool     `json:"persistent"`
	BootTime     bool     `json:"bootTime"`
	EndpointIP   string   `json:"endpointIp"`
	EndpointPort int      `json:"endpointPort"`
	TunnelIface  string   `json:"tunnelIface"`
	AllowLAN     []string `json:"allowLan,omitempty"`
	BlockOuter   bool     `json:"blockOuter"`
}

type WindowsAdapter struct {
	runner    Runner
	helperBin string
	iface     string
	now       func() time.Time
	ownedWFP  bool
}

func NewWindows(r Runner) *WindowsAdapter {
	if r == nil {
		r = ExecRunner
	}
	return &WindowsAdapter{
		runner:    r,
		helperBin: "cavevpn-win-service.exe",
		iface:     "CaveVPN",
		now:       time.Now,
	}
}

func (a *WindowsAdapter) Name() string { return "windows" }

func (a *WindowsAdapter) DetectCapabilities() Capabilities {
	_, svcErr := a.runner("", a.helperBin, "capabilities")
	ready := svcErr == nil
	prot := Unsupported
	reason := "D04_WINDOWS_X64_RUNNER_PENDING"
	if ready {
		prot = Full
		reason = ""
	}
	return Capabilities{
		Platform:   "windows-x64",
		Protection: prot,
		IPv4:       ready,
		IPv6:       ready,
		DNS:        ready,
		KillSwitch: ready,
		ReasonCode: reason,
		Items: []CapabilityItem{
			{Name: "windows-wfp-persistent-guard", Supported: true, Configured: a.ownedWFP, Verified: false, ReasonCode: "D04_WINDOWS_X64_RUNNER_PENDING", Requirements: []string{"Windows 11 x64", "fwpuclnt.dll", "cavevpn-agent service"}},
			{Name: "windows-wireguard-nt", Supported: true, Configured: ready, Verified: false, ReasonCode: "D04_WINDOWS_X64_RUNNER_PENDING", Requirements: []string{"wireguard.dll", "Authenticode signing"}},
		},
	}
}

func (a *WindowsAdapter) Inspect() (map[string]string, error) {
	out, err := a.runner("", a.helperBin, "wfp-inspect", "--provider", WindowsProviderGUID)
	return map[string]string{"wfp": out}, err
}

func (a *WindowsAdapter) Prepare(cfg map[string]string) error {
	if iface := cfg["iface"]; iface != "" {
		a.iface = iface
	}
	spec, err := a.buildWFPSpec(cfg)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(spec)
	if out, err := a.runner(string(raw), a.helperBin, "wfp-validate"); err != nil {
		return fmt.Errorf("wfp validate failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (a *WindowsAdapter) buildWFPSpec(cfg map[string]string) (WFPFilterSpec, error) {
	epIP := cfg["endpoint_ip"]
	epPort, err := strconv.Atoi(cfg["endpoint_port"])
	if err != nil || epIP == "" {
		return WFPFilterSpec{}, fmt.Errorf("PROFILE_UNSUPPORTED: endpoint_ip and endpoint_port required")
	}
	var lan []string
	if c := cfg["lan_allow_cidr"]; c != "" {
		if !policy.IsPrivateCIDR(c) {
			return WFPFilterSpec{}, fmt.Errorf("TunnelCrack guard: public CIDR %q forbidden in WFP LAN allow", c)
		}
		lan = append(lan, c)
	}
	return WFPFilterSpec{
		ProviderGUID: WindowsProviderGUID,
		SublayerGUID: WindowsSublayerGUID,
		Persistent:   true,
		BootTime:     true,
		EndpointIP:   epIP,
		EndpointPort: epPort,
		TunnelIface:  a.iface,
		AllowLAN:     lan,
		BlockOuter:   true,
	}, nil
}

// Guard installs project-owned persistent WFP filters via the signed Windows
// service helper (never touches Defender Firewall or GPO).
func (a *WindowsAdapter) Guard(cfg map[string]string) error {
	spec, err := a.buildWFPSpec(cfg)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(spec)
	if out, err := a.runner(string(raw), a.helperBin, "wfp-apply"); err != nil {
		return fmt.Errorf("wfp apply failed: %w (%s)", err, strings.TrimSpace(out))
	}
	a.ownedWFP = true
	return nil
}

func (a *WindowsAdapter) Activate(cfg map[string]string) error {
	if cfg["iface"] != "" {
		a.iface = cfg["iface"]
	}
	if cfg["wgconf"] == "" {
		return fmt.Errorf("PROFILE_UNSUPPORTED: missing wgconf")
	}
	if out, err := a.runner(cfg["wgconf"], a.helperBin, "wg-up", "--iface", a.iface); err != nil {
		return fmt.Errorf("wireguard-nt up failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

// Verify parses actual JSON health status from cavevpn-win-service.exe (never hardcoded true).
func (a *WindowsAdapter) Verify(cfg map[string]string) (VerifyResult, error) {
	res := VerifyResult{HandshakeAge: -1, CheckedAt: a.now().UTC()}
	out, err := a.runner("", a.helperBin, "verify", "--iface", a.iface, "--provider", WindowsProviderGUID)
	if err != nil {
		res.FailureReason = "AGENT_UNREACHABLE"
		return res, err
	}
	var parsed VerifyResult
	if jerr := json.Unmarshal([]byte(out), &parsed); jerr != nil {
		res.FailureReason = "AGENT_UNREACHABLE"
		return res, fmt.Errorf("invalid verify JSON from Windows service: %w", jerr)
	}
	parsed.CheckedAt = a.now().UTC()
	if !parsed.TunnelUp {
		parsed.FailureReason = "TUNNEL_DOWN"
		return parsed, fmt.Errorf("windows wireguard tunnel down")
	}
	if cfg["require_guard"] == "true" && !parsed.GuardActive {
		parsed.FailureReason = "GUARD_INACTIVE"
		return parsed, fmt.Errorf("windows WFP guard inactive")
	}
	return parsed, nil
}

func (a *WindowsAdapter) Observe() map[string]string {
	out, _ := a.runner("", a.helperBin, "observe", "--iface", a.iface)
	return map[string]string{"windows_observe": strings.TrimSpace(out)}
}

func (a *WindowsAdapter) Restore() error {
	_, _ = a.runner("", a.helperBin, "wg-down", "--iface", a.iface)
	_, err := a.runner("", a.helperBin, "wfp-remove", "--provider", WindowsProviderGUID)
	a.ownedWFP = false
	return err
}

func (a *WindowsAdapter) RemoveOwnedResources() error {
	return a.Restore()
}
