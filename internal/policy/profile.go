// Package policy holds the rules that do not depend on an operating system:
// which connection profiles make sense, whether a plan is safe to apply, and
// what the guard lets through. The adapters turn the guard into nftables, PF or
// Windows filters. Nobody can pass in firewall text or shell commands.
package policy

import "fmt"

const PolicySchemaVersion = 1

type Mode string

const (
	LocalFilter Mode = "LOCAL_FILTER"
	Direct      Mode = "DIRECT"
	HomeGateway Mode = "HOME_GATEWAY"
	GatewayExit Mode = "GATEWAY_EXIT"
)

type Profile struct {
	SchemaVersion     int
	Mode              Mode
	PublicWiFiRule    bool // selection rule for DIRECT; requires lanAccess=false
	HasExit           bool
	HasGateway        bool
	Filters           bool
	UpstreamDoTChosen bool   // required for LOCAL_FILTER
	FailureMode       string // block | keep-last
	LanAccess         bool
	AppExclusions     []string
	Preset            string // none | movie | combined
}

// Validate returns every reason why a profile contradicts itself.
func Validate(p Profile) []string {
	var v []string
	if p.SchemaVersion != 0 && p.SchemaVersion != PolicySchemaVersion {
		v = append(v, fmt.Sprintf("unsupported policy schema version %d", p.SchemaVersion))
	}
	switch p.Mode {
	case LocalFilter:
		if p.HasExit {
			v = append(v, "LOCAL_FILTER must not carry an exit")
		}
		if p.HasGateway {
			v = append(v, "LOCAL_FILTER must not bind a gateway")
		}
		if !p.Filters {
			v = append(v, "LOCAL_FILTER requires filters")
		}
		if !p.UpstreamDoTChosen {
			v = append(v, "LOCAL_FILTER requires an explicitly chosen DoT upstream provider")
		}
		if p.PublicWiFiRule {
			v = append(v, "PUBLIC_WIFI rule applies only to DIRECT mode")
		}
	case Direct:
		if !p.HasExit {
			v = append(v, "DIRECT requires an exit")
		}
		if p.PublicWiFiRule && p.LanAccess {
			v = append(v, "PUBLIC_WIFI rule forbids LAN access")
		}
	case HomeGateway:
		if !p.HasGateway {
			v = append(v, "HOME_GATEWAY requires a gateway")
		}
		if p.PublicWiFiRule {
			v = append(v, "PUBLIC_WIFI rule applies only to DIRECT mode")
		}
	case GatewayExit:
		if !p.HasGateway || !p.HasExit {
			v = append(v, "GATEWAY_EXIT requires gateway and exit")
		}
		if !p.Filters {
			v = append(v, "GATEWAY_EXIT requires filters")
		}
	default:
		v = append(v, "unknown mode "+string(p.Mode))
	}

	if p.FailureMode != "block" && p.FailureMode != "keep-last" {
		v = append(v, "bad failure mode: must be block or keep-last")
	}

	switch p.Preset {
	case "", "none":
	case "combined":
		if !(p.Filters && p.HasExit) {
			v = append(v, "combined preset requires filters and exit")
		}
		if p.FailureMode != "block" {
			v = append(v, "combined preset locks failureMode=block")
		}
		if p.LanAccess {
			v = append(v, "combined preset locks lanAccess=false")
		}
		if len(p.AppExclusions) > 0 {
			v = append(v, "combined preset forbids app exclusions")
		}
	case "movie":
		// Movie preset optimizes probe stability and never relaxes mandatory safety.
		if p.Mode == LocalFilter && p.HasExit {
			v = append(v, "movie preset cannot attach exit to LOCAL_FILTER")
		}
	default:
		v = append(v, "unknown preset "+p.Preset)
	}

	if p.FailureMode == "block" && len(p.AppExclusions) > 0 {
		v = append(v, "strict block failure mode disables app exclusions")
	}
	return v
}

// ManagedOSPolicy describes settings that a device administrator has locked.
type ManagedOSPolicy struct {
	DNSLockedByOS      bool
	FirewallLockedByOS bool
}

// CheckManagedOSCompatibility names what an administrator made unavailable, so
// the app can say so instead of trying to override it.
func CheckManagedOSCompatibility(p Profile, osPol ManagedOSPolicy) []string {
	var warnings []string
	if osPol.DNSLockedByOS && p.Filters {
		warnings = append(warnings, "MANAGED_OS_DNS_LOCKED: enterprise OS policy locks DNS; local filter override unavailable")
	}
	if osPol.FirewallLockedByOS && p.FailureMode == "block" {
		warnings = append(warnings, "MANAGED_OS_FIREWALL_LOCKED: enterprise OS policy locks firewall; strict kill switch unavailable")
	}
	return warnings
}

// CheckAgentUISchemaSync refuses a different major schema instead of guessing.
func CheckAgentUISchemaSync(uiSchema, agentSchema int) error {
	if uiSchema != agentSchema {
		return fmt.Errorf("SCHEMA_VERSION_MISMATCH: ui=%d agent=%d (no silent downgrade or replay)", uiSchema, agentSchema)
	}
	return nil
}
