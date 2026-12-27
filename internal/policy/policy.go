// Package policy implements routing-mode invariants (P04-01) and the
// declarative firewall/policy compiler (P06-01). No user shell or raw nft
// script text is ever accepted or executed.
package policy

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"time"
)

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
	UpstreamDoTChosen bool   // required for LOCAL_FILTER (section 5.9)
	FailureMode       string // block | keep-last
	LanAccess         bool
	AppExclusions     []string
	Preset            string // none | movie | combined
}

// Validate checks every BE-05 / P04-01 invariant and mutual exclusion rule.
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

// ManagedOSPolicy captures read-only enterprise MDM/GPO OS restrictions (E12-05).
type ManagedOSPolicy struct {
	DNSLockedByOS      bool
	FirewallLockedByOS bool
}

// CheckManagedOSCompatibility respects mandatory OS policies and explains
// unavailable features instead of trying to override enterprise controls (E12-05).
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

// CheckAgentUISchemaSync enforces E12-04: rejects incompatible major schema
// between web/desktop UI and agent/gateway without silent downgrade or replay.
func CheckAgentUISchemaSync(uiSchema, agentSchema int) error {
	if uiSchema != agentSchema {
		return fmt.Errorf("SCHEMA_VERSION_MISMATCH: ui=%d agent=%d (no silent downgrade or replay)", uiSchema, agentSchema)
	}
	return nil
}

// Declarative firewall rule schema (P06-01, section 4).
type Action string

const (
	ActionAccept Action = "accept"
	ActionDrop   Action = "drop"
)

type Rule struct {
	Name       string
	Priority   int
	Protection bool   // non-bypassable base invariant
	SourceZone string // lo | peer | lan | wan | wg0
	DestCIDR   string // optional IP/CIDR
	Protocol   string // udp | tcp | icmp | icmpv6 | any
	Port       int    // 0 = any
	Action     Action
	Scope      string
	Reason     string
	ExpiresAt  time.Time
}

var privateV4Nets = mustParseCIDRs("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16")
var privateV6Nets = mustParseCIDRs("fc00::/7", "fe80::/10")

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

// IsPrivateCIDR verifies a CIDR is strictly inside RFC1918/ULA/link-local
// (TunnelCrack defense E09-08: public IPs are NEVER allowed as LAN access).
func IsPrivateCIDR(cidr string) bool {
	ip, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return false
	}
	ones, bits := ipnet.Mask.Size()
	if ip4 := ip.To4(); ip4 != nil {
		for _, priv := range privateV4Nets {
			pOnes, _ := priv.Mask.Size()
			if priv.Contains(ip4) && ones >= pOnes && bits == 32 {
				return true
			}
		}
		return false
	}
	for _, priv := range privateV6Nets {
		pOnes, _ := priv.Mask.Size()
		if priv.Contains(ip) && ones >= pOnes && bits == 128 {
			return true
		}
	}
	return false
}

// Compile deterministically orders rules, filters expired leases, rejects
// public-CIDR LAN exceptions (TunnelCrack), and rejects any rule bypassing
// a non-bypassable protection rule in the same scope.
func Compile(rules []Rule, now time.Time) ([]Rule, error) {
	var active []Rule
	for _, r := range rules {
		if !r.ExpiresAt.IsZero() && now.After(r.ExpiresAt) {
			continue
		}
		if r.Name == "" || strings.ContainsAny(r.Name, ";\n\r{}`$") {
			return nil, fmt.Errorf("invalid rule name %q", r.Name)
		}
		if r.Action != ActionAccept && r.Action != ActionDrop {
			return nil, fmt.Errorf("invalid action %q in rule %q", r.Action, r.Name)
		}
		if r.Port < 0 || r.Port > 65535 {
			return nil, fmt.Errorf("invalid port %d in rule %q", r.Port, r.Name)
		}
		if r.DestCIDR != "" {
			if _, _, err := net.ParseCIDR(r.DestCIDR); err != nil {
				return nil, fmt.Errorf("invalid DestCIDR %q in rule %q", r.DestCIDR, r.Name)
			}
		}
		if r.Scope == "lan-allow" && r.Action == ActionAccept {
			if !IsPrivateCIDR(r.DestCIDR) {
				return nil, fmt.Errorf("TunnelCrack guard: public CIDR %q forbidden in lan-allow", r.DestCIDR)
			}
		}
		active = append(active, r)
	}

	sort.SliceStable(active, func(i, j int) bool {
		if active[i].Priority != active[j].Priority {
			return active[i].Priority < active[j].Priority
		}
		return active[i].Name < active[j].Name
	})

	seenAccept := map[string]bool{}
	for _, r := range active {
		if r.Protection && r.Action == ActionDrop && seenAccept[r.Scope] {
			return nil, fmt.Errorf("protection rule %q bypassed by higher-priority accept in scope %q", r.Name, r.Scope)
		}
		if r.Action == ActionAccept && r.Scope != "" {
			seenAccept[r.Scope] = true
		}
	}
	return active, nil
}

// RenderNftables renders a safe atomic nftables script for table `inet cavevpn`.
// Endpoint IP and port are strictly validated before rendering.
func RenderNftables(endpointIP string, endpointPort int, wgIface string, fwMark int, rules []Rule) (string, error) {
	ip := net.ParseIP(endpointIP)
	if ip == nil {
		return "", fmt.Errorf("invalid endpoint IP %q", endpointIP)
	}
	if endpointPort <= 0 || endpointPort > 65535 {
		return "", fmt.Errorf("invalid endpoint port %d", endpointPort)
	}
	if wgIface == "" || strings.ContainsAny(wgIface, " \t\n;\"'") {
		return "", fmt.Errorf("invalid wg interface %q", wgIface)
	}
	var b strings.Builder
	b.WriteString("table inet cavevpn\n")
	b.WriteString("flush table inet cavevpn\n")
	b.WriteString("table inet cavevpn {\n")
	b.WriteString("  counter guard_drops {}\n")
	b.WriteString("  counter dns_leak_drops {}\n")
	b.WriteString("  chain output {\n")
	b.WriteString("    type filter hook output priority 0; policy drop;\n")
	b.WriteString("    oifname \"lo\" accept\n")
	b.WriteString(fmt.Sprintf("    oifname \"%s\" accept\n", wgIface))
	if ip.To4() != nil {
		b.WriteString(fmt.Sprintf("    ip daddr %s udp dport %d meta mark %d accept\n", ip.String(), endpointPort, fwMark))
	} else {
		b.WriteString(fmt.Sprintf("    ip6 daddr %s udp dport %d meta mark %d accept\n", ip.String(), endpointPort, fwMark))
	}
	// RFC 4890 ICMPv6 NDP + DHCP bootstrap
	b.WriteString("    ip protocol icmp accept\n")
	b.WriteString("    ip6 nexthdr icmpv6 accept\n")
	b.WriteString("    udp sport 68 udp dport 67 accept\n")
	b.WriteString("    udp sport 546 udp dport 547 accept\n")
	for _, r := range rules {
		if r.Scope == "lan-allow" && r.Action == ActionAccept && IsPrivateCIDR(r.DestCIDR) {
			dip, _, _ := net.ParseCIDR(r.DestCIDR)
			if dip.To4() != nil {
				b.WriteString(fmt.Sprintf("    ip daddr %s accept\n", r.DestCIDR))
			} else {
				b.WriteString(fmt.Sprintf("    ip6 daddr %s accept\n", r.DestCIDR))
			}
		}
	}
	b.WriteString("    udp dport { 53, 853 } counter name dns_leak_drops drop\n")
	b.WriteString("    tcp dport { 53, 853 } counter name dns_leak_drops drop\n")
	b.WriteString("    counter name guard_drops drop\n")
	b.WriteString("  }\n")
	b.WriteString("}\n")
	return b.String(), nil
}

// RenderMacPFAnchor renders safe PF anchor rules for anchor "cavevpn" (ADR-0002).
func RenderMacPFAnchor(endpointIP string, endpointPort int, utunIface string, lanCIDRs []string) (string, error) {
	ip := net.ParseIP(endpointIP)
	if ip == nil {
		return "", fmt.Errorf("invalid endpoint IP %q", endpointIP)
	}
	if endpointPort <= 0 || endpointPort > 65535 {
		return "", fmt.Errorf("invalid endpoint port %d", endpointPort)
	}
	if !strings.HasPrefix(utunIface, "utun") {
		return "", fmt.Errorf("invalid utun interface %q", utunIface)
	}
	var b strings.Builder
	b.WriteString("# Cave VPN PF anchor (project-owned only)\n")
	b.WriteString("block drop out all\n")
	b.WriteString("pass quick on lo0 all\n")
	b.WriteString(fmt.Sprintf("pass quick on %s all\n", utunIface))
	b.WriteString(fmt.Sprintf("pass out quick proto udp to %s port %d\n", ip.String(), endpointPort))
	b.WriteString("pass out quick proto udp from port 68 to port 67\n")
	b.WriteString("pass out quick proto ipv6-icmp all\n")
	for _, c := range lanCIDRs {
		if !IsPrivateCIDR(c) {
			return "", fmt.Errorf("TunnelCrack guard: public CIDR %q forbidden in PF anchor", c)
		}
		b.WriteString(fmt.Sprintf("pass out quick to %s\n", c))
	}
	return b.String(), nil
}
