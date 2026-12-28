// Package adapter defines the unified BE-06 platform adapter contract
// (P07-01): detectCapabilities, inspect, prepare, guard, activate, verify,
// observe, restore, removeOwnedResources. Every adapter reports honest
// Full / Partial / Unsupported capabilities and NEVER returns hardcoded
// verification success.
package adapter

import "time"

type Protection string

const (
	Full        Protection = "full"
	Partial     Protection = "partial"
	Unsupported Protection = "unsupported"
)

type CapabilityItem struct {
	Name          string   `json:"name"`
	Supported     bool     `json:"supported"`
	Configured    bool     `json:"configured"`
	Verified      bool     `json:"verified"`
	LastCheckedAt string   `json:"lastCheckedAt,omitempty"`
	ReasonCode    string   `json:"reasonCode,omitempty"`
	Requirements  []string `json:"requirements,omitempty"`
}

type Capabilities struct {
	Platform   string           `json:"platform"`
	Protection Protection       `json:"protection"`
	IPv4       bool             `json:"ipv4"`
	IPv6       bool             `json:"ipv6"`
	DNS        bool             `json:"dns"`
	KillSwitch bool             `json:"killSwitch"`
	ReasonCode string           `json:"reasonCode,omitempty"`
	Items      []CapabilityItem `json:"items,omitempty"`
}

type VerifyResult struct {
	TunnelUp      bool      `json:"tunnelUp"`
	HandshakeAge  int64     `json:"handshakeAgeSec"` // -1 if no handshake observed
	GuardActive   bool      `json:"guardActive"`
	DNSAllowedOK  bool      `json:"dnsAllowedOk"`
	DNSBlockedOK  bool      `json:"dnsBlockedOk"`
	BypassRoutes  []string  `json:"bypassRoutes,omitempty"` // non-empty => TunnelVision warning
	CheckedAt     time.Time `json:"checkedAt"`
	FailureReason string    `json:"failureReason,omitempty"`
}

// Runner executes an OS command (optionally with stdin). Injectable for unit
// tests; production code binds exec.Command without shell interpolation.
type Runner func(stdin string, name string, args ...string) (string, error)

type Adapter interface {
	Name() string
	DetectCapabilities() Capabilities
	Inspect() (map[string]string, error)
	Prepare(cfg map[string]string) error
	Guard(cfg map[string]string) error
	Activate(cfg map[string]string) error
	Verify(cfg map[string]string) (VerifyResult, error)
	Observe() map[string]string
	Restore() error
	RemoveOwnedResources() error
}
