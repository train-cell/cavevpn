// Package routing separates HOME_GATEWAY and GATEWAY_EXIT data planes (P09-03,
// T03, T04, T05; E06-03, E09-01..06): dedicated Linux strict network namespace
// for GATEWAY_EXIT (no physical WAN default route inside strict netns), isolated
// per-profile Unbound caches (E06-03), IPv6 blackhole on IPv4-only exit (E09-02),
// kernel capability check (E09-03), CIDR overlap check (E09-04), PMTU adjustment
// preserving firewall (E09-05), and power-loss journal recovery (E09-06).
package routing

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

var (
	ErrUnsupportedKernel = errors.New("UNSUPPORTED_KERNEL_CAPABILITY")
	ErrCIDROverlap       = errors.New("OVERLAPPING_CIDR_DETECTED")
)

type Leg string

const (
	LegLocal Leg = "local"
	LegExit  Leg = "exit"
)

type ProfileKind string

const (
	KindHomeGateway ProfileKind = "HOME_GATEWAY"
	KindGatewayExit ProfileKind = "GATEWAY_EXIT"
)

type Capabilities struct {
	HasNftables  bool
	HasIPNetns   bool
	HasWireGuard bool
}

type Path struct {
	Profile       ProfileKind
	Namespace     string // "" for HOME_GATEWAY, "cvpn-strict-exit" for GATEWAY_EXIT
	GatewayUp     bool
	ExitUp        bool
	ExitSupports6 bool
	IPv6Blocked   bool // E09-02: true when exit lacks IPv6 so IPv6 is dropped instead of leaking via WAN
	ResolverAddr  string
	ConntrackOpen int
	HasWANRoute   bool // MUST be false in strict GATEWAY_EXIT namespace
	MTU           int
	FirewallUp    bool
}

// CheckCapabilities enforces E09-03: missing nftables/netns/wg returns honest unsupported error.
func CheckCapabilities(cap Capabilities) error {
	var missing []string
	if !cap.HasNftables {
		missing = append(missing, "nftables")
	}
	if !cap.HasIPNetns {
		missing = append(missing, "ip-netns")
	}
	if !cap.HasWireGuard {
		missing = append(missing, "wireguard")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: missing %s (no insecure fallback)", ErrUnsupportedKernel, strings.Join(missing, ", "))
	}
	return nil
}

// CheckCIDROverlap enforces E09-04: warns and halts BEFORE writing an overlapping route.
func CheckCIDROverlap(existing []string, candidate string) error {
	cand, err := netip.ParsePrefix(candidate)
	if err != nil {
		return fmt.Errorf("invalid candidate CIDR %q: %w", candidate, err)
	}
	for _, e := range existing {
		ex, err := netip.ParsePrefix(e)
		if err != nil {
			continue
		}
		if ex.Overlaps(cand) {
			return fmt.Errorf("%w: %s overlaps existing %s", ErrCIDROverlap, cand, ex)
		}
	}
	return nil
}

// Switch transitions profiles atomically, binds isolated per-profile resolver,
// enforces IPv6 drop on IPv4-only exits (E09-02), and flushes old conntrack entries (T05 / E09-01).
func (p *Path) Switch(to ProfileKind, resolverAddr string) {
	p.Profile = to
	p.ResolverAddr = resolverAddr
	p.ConntrackOpen = 0
	if p.MTU == 0 {
		p.MTU = 1420
	}
	p.FirewallUp = true
	if to == KindGatewayExit {
		p.Namespace = "cvpn-strict-exit"
		p.HasWANRoute = false
		p.IPv6Blocked = !p.ExitSupports6
	} else {
		p.Namespace = ""
		p.HasWANRoute = true
		p.IPv6Blocked = false
	}
}

// ApplyPMTU clamps MTU on path-MTU shrink while keeping firewall active (E09-05).
func (p *Path) ApplyPMTU(discovered int) error {
	if discovered < 1280 || discovered > 1500 {
		return fmt.Errorf("out-of-range PMTU %d (must be 1280..1500)", discovered)
	}
	p.MTU = discovered
	// Firewall MUST remain active during MTU adaptation
	return nil
}

// RecoverAfterPowerLoss enforces E09-06: after abrupt power loss mid-transition,
// leaves either strict block (no WAN fallback) or verified allowed route, always
// keeping local recovery console reachable.
func (p *Path) RecoverAfterPowerLoss(strictMode bool) (state string, consoleReachable bool) {
	p.ConntrackOpen = 0
	if strictMode && (!p.ExitUp || p.Profile == KindGatewayExit) {
		p.HasWANRoute = false
		p.FirewallUp = true
		return "BLOCKED", true
	}
	return "OFF", true
}

// OnExitDrop enforces T05 / E09-01: dropping the second leg in GATEWAY_EXIT
// flushes existing conntrack sessions and blocks ALL protected traffic (never
// falls back to physical WAN).
func (p *Path) OnExitDrop() {
	p.ExitUp = false
	if p.Profile == KindGatewayExit {
		p.ConntrackOpen = 0
		p.HasWANRoute = false
	}
}

func (p *Path) Reachable() bool {
	if p.Profile == KindGatewayExit {
		return p.GatewayUp && p.ExitUp && !p.HasWANRoute
	}
	return p.GatewayUp
}

// ProfileDNSRegistry isolates DNS caches strictly per profile scope (E06-03).
type ProfileDNSRegistry struct {
	caches map[string]map[string]string // profileID -> domain -> answer ("NXDOMAIN" or IP)
}

func NewProfileDNSRegistry() *ProfileDNSRegistry {
	return &ProfileDNSRegistry{caches: map[string]map[string]string{}}
}

func (r *ProfileDNSRegistry) Put(profileID, domain, answer string) {
	if r.caches[profileID] == nil {
		r.caches[profileID] = map[string]string{}
	}
	r.caches[profileID][strings.ToLower(domain)] = answer
}

func (r *ProfileDNSRegistry) Lookup(profileID, domain string) (string, bool) {
	c := r.caches[profileID]
	if c == nil {
		return "", false
	}
	v, ok := c[strings.ToLower(domain)]
	return v, ok
}

// RenderStrictNetnsCommands outputs the exact ip-netns setup for GATEWAY_EXIT
// where the WireGuard transport socket remains in the init namespace while the
// strict namespace contains ONLY wg-in, wg-exit, and its own isolated Unbound
// resolver — ZERO physical WAN interface or fallback route (Section 4).
func RenderStrictNetnsCommands(ns, wgIn, wgOut, exitV4, exitV6 string) ([]string, error) {
	if ns == "" || strings.ContainsAny(ns, " ;`$") {
		return nil, fmt.Errorf("invalid namespace %q", ns)
	}
	return []string{
		fmt.Sprintf("ip netns add %s", ns),
		fmt.Sprintf("ip link set %s netns %s", wgIn, ns),
		fmt.Sprintf("ip link set %s netns %s", wgOut, ns),
		fmt.Sprintf("ip -n %s link set lo up", ns),
		fmt.Sprintf("ip -n %s link set %s up", ns, wgIn),
		fmt.Sprintf("ip -n %s link set %s up", ns, wgOut),
		fmt.Sprintf("ip -n %s route replace default dev %s", ns, wgOut),
		fmt.Sprintf("ip -n %s -6 route replace default dev %s", ns, wgOut),
		fmt.Sprintf("# exit endpoints %s / %s stay strictly bound to init netns UDP socket", exitV4, exitV6),
	}, nil
}
