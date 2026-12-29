// Package policy holds the rules that do not depend on an operating system:
// whether a plan is safe to apply, and what the guard lets through. The adapters
// turn the guard into nftables, PF or Windows filters. Nobody can pass in
// firewall text or shell commands.
package policy

import (
	"net/netip"
	"time"

	"go4.org/netipx"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform"
)

// localPrefixes are the only ranges a network may claim as "local". A hostile
// Wi-Fi can hand out public addresses as its own subnet, so the claim of the
// network is never enough.
var localPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// IsLocalPrefix reports whether every address of p is private or link-local.
func IsLocalPrefix(p netip.Prefix) bool {
	if !p.IsValid() || p.Addr().Is4In6() {
		return false
	}
	for _, l := range localPrefixes {
		if l.Bits() <= p.Bits() && l.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

// CoversFamily reports whether the prefixes together contain every address of
// one family. A profile may say 0.0.0.0/0 or any equivalent split.
func CoversFamily(ps []netip.Prefix, v6 bool) bool {
	var b netipx.IPSetBuilder
	for _, p := range ps {
		if p.Addr().Is6() == v6 {
			b.AddPrefix(p.Masked())
		}
	}
	set, err := b.IPSet()
	if err != nil {
		return false
	}
	whole := netip.MustParsePrefix("0.0.0.0/0")
	if v6 {
		whole = netip.MustParsePrefix("::/0")
	}
	return set.ContainsPrefix(whole)
}

func refuse(code, field string) *agentapi.Error {
	return &agentapi.Error{Code: code, Params: map[string]any{"field": field}}
}

// CheckPlan refuses a plan that no adapter could apply safely. It names the
// field, never its value.
func CheckPlan(p platform.Plan, now time.Time) *agentapi.Error {
	if t := p.Tunnel; t != nil {
		if err := checkTunnel(t); err != nil {
			return err
		}
	}
	if err := checkDNS(p); err != nil {
		return err
	}
	for _, b := range p.Bootstrap {
		if !usableRemote(b.Address.Addr()) || b.Address.Port() == 0 {
			return refuse("INVALID_REQUEST", "bootstrap")
		}
		if b.Protocol != "tcp" && b.Protocol != "udp" {
			return refuse("INVALID_REQUEST", "bootstrap.protocol")
		}
		// Plain DNS outside the tunnel is what the guard is there to stop.
		if b.Address.Port() == 53 {
			return refuse("INVALID_REQUEST", "bootstrap.port")
		}
	}
	for _, l := range p.LAN {
		if !IsLocalPrefix(l.Prefix) {
			return refuse("INVALID_REQUEST", "lan.prefix")
		}
		switch l.Protocol {
		case "tcp", "udp":
		case "":
			if l.Port != 0 {
				return refuse("INVALID_REQUEST", "lan.protocol")
			}
		default:
			return refuse("INVALID_REQUEST", "lan.protocol")
		}
		if l.Port == 53 || l.Port == 853 {
			return refuse("INVALID_REQUEST", "lan.port")
		}
		if HitsTunnel(l.Prefix, p) {
			return refuse("CONFLICT", "lan.prefix")
		}
	}
	return nil
}

func checkTunnel(t *platform.Tunnel) *agentapi.Error {
	if !validKey(t.PrivateKey) {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.privateKey")
	}
	if !validKey(t.PublicKey) {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.publicKey")
	}
	if len(t.PresharedKey) != 0 && len(t.PresharedKey) != 32 {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.presharedKey")
	}
	if !usableRemote(t.Endpoint.Addr()) || t.Endpoint.Port() == 0 {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.endpoint")
	}
	if len(t.Addresses) == 0 {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.addresses")
	}
	hasV6 := false
	for _, a := range t.Addresses {
		if !a.IsValid() || !usableRemote(a.Addr()) {
			return refuse("PROFILE_UNSUPPORTED", "tunnel.addresses")
		}
		hasV6 = hasV6 || a.Addr().Is6()
	}
	if len(t.AllowedIPs) == 0 {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.allowedIPs")
	}
	for _, a := range t.AllowedIPs {
		if !a.IsValid() || a.Addr().Is4In6() {
			return refuse("PROFILE_UNSUPPORTED", "tunnel.allowedIPs")
		}
	}
	lowest := 576
	if hasV6 {
		lowest = 1280
	}
	if t.MTU != 0 && (t.MTU < lowest || t.MTU > 65535-80) {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.mtu")
	}
	if t.Keepalive < 0 || t.Keepalive > 65535*time.Second {
		return refuse("PROFILE_UNSUPPORTED", "tunnel.keepalive")
	}
	return nil
}

func checkDNS(p platform.Plan) *agentapi.Error {
	if !p.DNS.Manage {
		return nil
	}
	if len(p.DNS.Servers) == 0 {
		return refuse("INVALID_REQUEST", "dns.servers")
	}
	loopback := p.DNS.Servers[0].IsLoopback()
	for _, s := range p.DNS.Servers {
		if !s.IsValid() || s.Is4In6() || s.IsUnspecified() || s.IsMulticast() {
			return refuse("INVALID_REQUEST", "dns.servers")
		}
		if s.IsLoopback() != loopback {
			return refuse("INVALID_REQUEST", "dns.servers")
		}
		if loopback {
			continue
		}
		// A resolver the tunnel does not carry would be asked in the open.
		if p.Tunnel == nil || !anyContains(p.Tunnel.AllowedIPs, s) {
			return refuse("PROFILE_UNSUPPORTED", "dns.servers")
		}
	}
	return nil
}

// HitsTunnel reports whether a local network contains an address or a name server
// of the tunnel. What is meant for those has to go through it.
func HitsTunnel(lan netip.Prefix, p platform.Plan) bool {
	if p.Tunnel == nil {
		return false
	}
	for _, a := range p.Tunnel.Addresses {
		if lan.Contains(a.Addr()) {
			return true
		}
	}
	for _, s := range p.DNS.Servers {
		if lan.Contains(s) {
			return true
		}
	}
	return false
}

// LocalNet is one network the computer is attached to.
type LocalNet struct {
	Prefix  netip.Prefix // address of this computer with the prefix length
	Gateway netip.Addr   // zero when unknown
}

// CheckOverlap refuses a tunnel whose own network cannot be told apart from a
// network the computer is already on.
//
// Two private ranges that merely overlap are common and harmless when the
// tunnel holds a single address, because the adapters route by policy and not by
// prefix. A real conflict is an identical address, a tunnel subnet that overlaps
// a connected one, or a resolver or gateway that both sides claim.
func CheckOverlap(p platform.Plan, nets []LocalNet) *agentapi.Error {
	if p.Tunnel == nil {
		return nil
	}
	for _, n := range nets {
		if n.Prefix.Addr().IsLinkLocalUnicast() || n.Prefix.Addr().IsLoopback() {
			continue
		}
		for _, a := range p.Tunnel.Addresses {
			if a.Addr() == n.Prefix.Addr() || (n.Gateway.IsValid() && a.Addr() == n.Gateway) {
				return refuse("CONFLICT", "tunnel.addresses")
			}
			if !a.IsSingleIP() && !n.Prefix.IsSingleIP() && a.Masked().Overlaps(n.Prefix.Masked()) {
				return refuse("CONFLICT", "tunnel.addresses")
			}
		}
		for _, s := range p.DNS.Servers {
			if s == n.Prefix.Addr() || (n.Gateway.IsValid() && s == n.Gateway) {
				return refuse("CONFLICT", "dns.servers")
			}
		}
	}
	return nil
}

func validKey(k []byte) bool {
	if len(k) != 32 {
		return false
	}
	var any byte
	for _, b := range k {
		any |= b
	}
	return any != 0
}

func usableRemote(a netip.Addr) bool {
	return a.IsValid() && !a.Is4In6() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast() &&
		a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

func anyContains(ps []netip.Prefix, a netip.Addr) bool {
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
