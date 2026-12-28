// Package netstate describes what a gateway or exit server should look like
// and turns that description into kernel rules and resolver settings.
//
// It is pure: nothing here touches the system. The privileged helper is the
// only program that applies the result, and it checks every value here first,
// because the program that asks for a change has fewer rights than the helper.
package netstate

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
)

// SchemaVersion covers every document in this package.
const SchemaVersion = 1

// Role says what the machine does.
type Role string

const (
	RoleGateway Role = "gateway" // at home, for devices on the local network
	RoleExit    Role = "exit"    // elsewhere, reachable from the Internet
)

// Names of everything the project creates. Nothing else is ever touched.
const (
	Table        = "cavevpn"   // nftables table, in every namespace it is used
	TunnelLink   = "cavevpn0"  // devices connect here
	ResolverLink = "cavevpnd0" // holds resolver addresses that need no namespace

	SelfPort = 7880 // self service, only inside the tunnel
	markBase = 0xCA7E0000
	ruleBase = 17700 // policy routing priorities and table numbers start here
)

// Port is one TCP or UDP port.
type Port struct {
	Protocol string `json:"protocol"`
	Port     uint16 `json:"port"`
}

func (p Port) String() string { return fmt.Sprintf("%s/%d", p.Protocol, p.Port) }

// Host holds what only root may decide. The daemon can read it but cannot
// change it, so a broken daemon can never move the tunnel to another interface
// or open a port.
type Host struct {
	SchemaVersion int    `json:"schemaVersion"`
	Role          Role   `json:"role"`
	Name          string `json:"name"`
	WANIface      string `json:"wanInterface"`
	LANIface      string `json:"lanInterface,omitempty"` // same as WAN on a machine with one interface
	ListenPort    uint16 `json:"listenPort"`

	Tunnel4 netip.Prefix `json:"tunnel4"`
	Tunnel6 netip.Prefix `json:"tunnel6"`

	// Endpoints are the addresses devices dial.
	Endpoints []netip.Addr `json:"endpoints"`
	// Public addresses websites see, declared by the owner or read from the
	// interface. Only an exit declares them.
	Public4 netip.Addr `json:"public4,omitzero"`
	Public6 netip.Addr `json:"public6,omitzero"`

	// Dedicated means everything not listed is refused. Without it the project
	// filters only its own traffic and leaves the rest of the machine alone.
	Dedicated bool `json:"dedicated"`
	// Management ports stay reachable. On a gateway only from the local network.
	Management []Port `json:"management"`
	// KeepOpen are other services the owner chose to leave reachable.
	KeepOpen []Port `json:"keepOpen,omitempty"`

	Upstream Upstream `json:"upstream"`
	MTU      int      `json:"mtu"`
}

// Upstream is the encrypted resolver that answers what the local one does not
// know. There is no unencrypted alternative.
type Upstream struct {
	ProviderID string           `json:"providerId"`
	Servers    []netip.AddrPort `json:"servers"`
	TLSName    string           `json:"tlsName"`
	// CAFile and TrustAnchorFile serve people who run their own resolver.
	CAFile          string `json:"caFile,omitempty"`
	TrustAnchorFile string `json:"trustAnchorFile,omitempty"`
}

var (
	ifaceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,14}$`)
	dnsName   = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	safeID    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	safePath  = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,200}$`)
)

// ErrInvalid wraps every refusal, so callers can tell a bad request from a
// failure of the system.
var ErrInvalid = errors.New("invalid")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// ValidID says whether text can be used as an identifier.
func ValidID(s string) bool { return safeID.MatchString(s) }

func validPort(p Port) error {
	if p.Port == 0 || (p.Protocol != "tcp" && p.Protocol != "udp") {
		return invalid("port %q", p.String())
	}
	return nil
}

// Validate checks everything the compiler later writes into rules.
func (h Host) Validate() error {
	if h.SchemaVersion != SchemaVersion {
		return invalid("host schema version %d", h.SchemaVersion)
	}
	if h.Role != RoleGateway && h.Role != RoleExit {
		return invalid("role %q", h.Role)
	}
	if !ifaceName.MatchString(h.WANIface) {
		return invalid("internet interface name")
	}
	if h.Role == RoleGateway && !ifaceName.MatchString(h.LANIface) {
		return invalid("local network interface name")
	}
	if h.ListenPort == 0 {
		return invalid("listen port")
	}
	if !h.Tunnel4.IsValid() || !h.Tunnel4.Addr().Is4() || h.Tunnel4 != h.Tunnel4.Masked() || h.Tunnel4.Bits() < 16 || h.Tunnel4.Bits() > 24 || !h.Tunnel4.Addr().IsPrivate() {
		return invalid("IPv4 tunnel range")
	}
	if !h.Tunnel6.IsValid() || !h.Tunnel6.Addr().Is6() || h.Tunnel6 != h.Tunnel6.Masked() || h.Tunnel6.Bits() != 64 || !h.Tunnel6.Addr().IsPrivate() {
		return invalid("IPv6 tunnel range")
	}
	if len(h.Endpoints) == 0 {
		return invalid("no address for devices to dial")
	}
	for _, a := range h.Endpoints {
		if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.Zone() != "" {
			return invalid("endpoint address")
		}
	}
	for _, p := range append(append([]Port{}, h.Management...), h.KeepOpen...) {
		if err := validPort(p); err != nil {
			return err
		}
	}
	if h.MTU != 0 && (h.MTU < 1280 || h.MTU > 9000) {
		return invalid("MTU")
	}
	return h.Upstream.Validate()
}

// Validate refuses anything that is not an authenticated encrypted resolver.
func (u Upstream) Validate() error {
	if !ValidID(u.ProviderID) {
		return invalid("resolver provider")
	}
	if len(u.Servers) == 0 || len(u.Servers) > 8 {
		return invalid("resolver needs between one and eight addresses")
	}
	for _, s := range u.Servers {
		if !s.IsValid() || s.Port() == 0 || s.Port() == 53 || s.Addr().Zone() != "" || s.Addr().IsUnspecified() {
			return invalid("resolver address, only encrypted ports are allowed")
		}
	}
	if !dnsName.MatchString(u.TLSName) {
		return invalid("resolver certificate name")
	}
	for _, p := range []string{u.CAFile, u.TrustAnchorFile} {
		if p != "" && !safePath.MatchString(p) {
			return invalid("resolver file path")
		}
	}
	return nil
}

// firstDevice leaves room for the gateway itself and one resolver per slot.
const firstDevice = MaxSlots + 2

// Gateway4 and Gateway6 are the machine's own addresses in the tunnel. Devices
// use them for name lookups and for the self service.
func (h Host) Gateway4() netip.Addr { return at4(h.Tunnel4, 1) }
func (h Host) Gateway6() netip.Addr { return at6(h.Tunnel6, 1) }

// Resolver4 and Resolver6 are where the resolver of one slot listens.
func (h Host) Resolver4(slot int) netip.Addr { return at4(h.Tunnel4, uint32(1+slot)) }
func (h Host) Resolver6(slot int) netip.Addr { return at6(h.Tunnel6, uint32(1+slot)) }

// DeviceSlots is how many devices fit in the tunnel range.
func (h Host) DeviceSlots() int { return 1<<(32-h.Tunnel4.Bits()) - 1 - firstDevice }

// Device returns the address pair with the given index, starting at zero.
func (h Host) Device(index int) (v4, v6 netip.Prefix, ok bool) {
	if index < 0 || index >= h.DeviceSlots() {
		return v4, v6, false
	}
	n := uint32(firstDevice + index)
	return netip.PrefixFrom(at4(h.Tunnel4, n), 32), netip.PrefixFrom(at6(h.Tunnel6, n), 128), true
}

func at4(p netip.Prefix, n uint32) netip.Addr {
	b := p.Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v += n
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

func at6(p netip.Prefix, n uint32) netip.Addr {
	b := p.Addr().As16()
	b[12], b[13], b[14], b[15] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
	return netip.AddrFrom16(b)
}
