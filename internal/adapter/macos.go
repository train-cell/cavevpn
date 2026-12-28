// Package adapter: MacAdapter (P07-04, ADR-0002, D-02 pending).
// Implements the local privileged daemon path: utun + wireguard-go + PF anchor
// `cavevpn` (project-owned only). Network Extension (system extension) stays
// explicitly open and untested while D-02 is pending. Verify() inspects real
// utun + pfctl + wireguard-go UAPI output — NEVER returns hardcoded true.
package adapter

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/policy"
)

type MacAdapter struct {
	runner  Runner
	anchor  string
	utun    string
	now     func() time.Time
	ownedPF bool
}

func NewMac(r Runner) *MacAdapter {
	if r == nil {
		r = ExecRunner
	}
	return &MacAdapter{runner: r, anchor: "cavevpn", now: time.Now}
}

func (a *MacAdapter) Name() string { return "macos" }

func (a *MacAdapter) DetectCapabilities() Capabilities {
	_, pfErr := a.runner("", "which", "pfctl")
	_, wgGoErr := a.runner("", "which", "wireguard-go")
	hasPF := pfErr == nil
	hasWG := wgGoErr == nil
	prot := Partial
	reason := "D02_NE_OPEN_LOCAL_DAEMON_PATH"
	if !hasPF {
		prot = Unsupported
		reason = "PROFILE_UNSUPPORTED"
	}
	return Capabilities{
		Platform:   "macos-arm64",
		Protection: prot,
		IPv4:       hasWG,
		IPv6:       hasWG,
		DNS:        true,
		KillSwitch: false, // Honest: PF daemon kill switch unverified on disposable macOS VM (D-02)
		ReasonCode: reason,
		Items: []CapabilityItem{
			{Name: "macos-daemon-utun-pf", Supported: hasPF, Configured: a.ownedPF, Verified: false, ReasonCode: "REQUIRES_DISPOSABLE_MACOS_VM", Requirements: []string{"pfctl", "wireguard-go"}},
			{Name: "macos-network-extension", Supported: false, Configured: false, Verified: false, ReasonCode: "D02_APPLE_DEVELOPER_PENDING", Requirements: []string{"Developer ID", "Xcode", "NEPacketTunnelProvider"}},
		},
	}
}

func (a *MacAdapter) Inspect() (map[string]string, error) {
	pfOut, err := a.runner("", "pfctl", "-a", a.anchor, "-sr")
	dnsOut, _ := a.runner("", "scutil", "--dns")
	return map[string]string{"pf": pfOut, "dns": dnsOut}, err
}

func (a *MacAdapter) Prepare(cfg map[string]string) error {
	epIP := cfg["endpoint_ip"]
	epPort, _ := strconv.Atoi(cfg["endpoint_port"])
	utun := cfg["utun"]
	if utun == "" {
		utun = "utun9"
	}
	a.utun = utun
	if epIP != "" && epPort > 0 {
		pfRules, err := policy.RenderMacPFAnchor(epIP, epPort, utun, nil)
		if err != nil {
			return err
		}
		if out, err := a.runner(pfRules, "pfctl", "-n", "-a", a.anchor, "-f", "-"); err != nil {
			return fmt.Errorf("pfctl syntax check failed: %w (%s)", err, strings.TrimSpace(out))
		}
	}
	return nil
}

func (a *MacAdapter) Guard(cfg map[string]string) error {
	epIP := cfg["endpoint_ip"]
	epPort, err := strconv.Atoi(cfg["endpoint_port"])
	if err != nil || epIP == "" {
		return fmt.Errorf("PROFILE_UNSUPPORTED: endpoint_ip and endpoint_port required")
	}
	utun := cfg["utun"]
	if utun == "" {
		utun = "utun9"
	}
	a.utun = utun
	var lan []string
	if c := cfg["lan_allow_cidr"]; c != "" {
		lan = append(lan, c)
	}
	pfRules, err := policy.RenderMacPFAnchor(epIP, epPort, utun, lan)
	if err != nil {
		return err
	}
	if out, err := a.runner(pfRules, "pfctl", "-a", a.anchor, "-f", "-"); err != nil {
		return fmt.Errorf("pfctl load anchor failed: %w (%s)", err, strings.TrimSpace(out))
	}
	if out, err := a.runner("", "pfctl", "-E"); err != nil {
		return fmt.Errorf("pfctl enable failed: %w (%s)", err, strings.TrimSpace(out))
	}
	a.ownedPF = true
	return nil
}

func (a *MacAdapter) Activate(cfg map[string]string) error {
	utun := cfg["utun"]
	if utun == "" {
		return fmt.Errorf("PROFILE_UNSUPPORTED: missing utun")
	}
	if cfg["wgconf"] == "" {
		return fmt.Errorf("PROFILE_UNSUPPORTED: missing wgconf")
	}
	a.utun = utun
	if out, err := a.runner("", "wireguard-go", utun); err != nil {
		return fmt.Errorf("wireguard-go start failed: %w (%s)", err, strings.TrimSpace(out))
	}
	if out, err := a.runner(cfg["wgconf"], "wg", "setconf", utun, "/dev/stdin"); err != nil {
		return fmt.Errorf("wg setconf failed: %w (%s)", err, strings.TrimSpace(out))
	}
	if addr4 := cfg["addr_v4"]; addr4 != "" {
		if out, err := a.runner("", "ifconfig", utun, "inet", addr4, addr4, "up"); err != nil {
			return fmt.Errorf("ifconfig v4 failed: %w (%s)", err, strings.TrimSpace(out))
		}
	}
	if addr6 := cfg["addr_v6"]; addr6 != "" {
		if out, err := a.runner("", "ifconfig", utun, "inet6", addr6, "up"); err != nil {
			return fmt.Errorf("ifconfig v6 failed: %w (%s)", err, strings.TrimSpace(out))
		}
	}
	return nil
}

// Verify checks real ifconfig utun status, wg handshake, and PF anchor rules.
func (a *MacAdapter) Verify(cfg map[string]string) (VerifyResult, error) {
	res := VerifyResult{HandshakeAge: -1, CheckedAt: a.now().UTC()}
	utun := a.utun
	if utun == "" {
		utun = cfg["utun"]
	}
	if out, err := a.runner("", "ifconfig", utun); err == nil && strings.Contains(out, "UP") {
		res.TunnelUp = true
	}
	if out, err := a.runner("", "pfctl", "-a", a.anchor, "-sr"); err == nil && strings.Contains(out, "block drop out all") {
		res.GuardActive = true
	}
	if hsOut, err := a.runner("", "wg", "show", utun, "latest-handshakes"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(hsOut), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if ts, perr := strconv.ParseInt(f[1], 10, 64); perr == nil && ts > 0 {
					res.HandshakeAge = a.now().Unix() - ts
				}
			}
		}
	}
	if !res.TunnelUp {
		res.FailureReason = "TUNNEL_DOWN"
		return res, fmt.Errorf("macOS utun %s not UP", utun)
	}
	if cfg["require_guard"] == "true" && !res.GuardActive {
		res.FailureReason = "GUARD_INACTIVE"
		return res, fmt.Errorf("macOS PF anchor %s inactive", a.anchor)
	}
	return res, nil
}

func (a *MacAdapter) Observe() map[string]string {
	out, _ := a.runner("", "pfctl", "-a", a.anchor, "-vsr")
	return map[string]string{"pf_stats": strings.TrimSpace(out)}
}

func (a *MacAdapter) Restore() error {
	_, err := a.runner("", "pfctl", "-a", a.anchor, "-F", "all")
	a.ownedPF = false
	return err
}

func (a *MacAdapter) RemoveOwnedResources() error {
	return a.Restore()
}
