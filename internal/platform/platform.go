// Package platform is the contract between the engine and an operating system.
//
// The engine decides what should be true. An adapter makes it true, proves it,
// and can undo it. Adapters never decide policy and never report success they
// did not observe.
package platform

import (
	"context"
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// Plan is one complete desired state. The same plan can be applied twice.
type Plan struct {
	OperationID string
	Generation  uint64
	// Strict keeps traffic blocked across crashes, sleep and restarts.
	Strict bool
	// Hold lets only the agent and its DNS children use the tunnel. The engine
	// sets it while it checks a new tunnel, then calls Guard again without it to
	// let applications through. An adapter that cannot tell them apart reports
	// the capability "hold-until-verified" as unsupported and refuses such a plan
	// with PROFILE_UNSUPPORTED. It never ignores the flag.
	Hold bool
	// Tunnel is nil for local filters without a VPN.
	Tunnel *Tunnel
	DNS    DNS
	// LAN lists the only destinations allowed outside the tunnel.
	LAN []LANAllow
	// Bootstrap lists extra addresses allowed outside the tunnel, such as a
	// DNS-over-TLS provider when no tunnel exists.
	Bootstrap []Bootstrap
}

// Tunnel holds secrets. Do not log it, print it or store it.
type Tunnel struct {
	PrivateKey   []byte
	Addresses    []netip.Prefix
	MTU          int // 0 lets the adapter choose
	PublicKey    []byte
	PresharedKey []byte
	Endpoint     netip.AddrPort // already resolved by the engine
	AllowedIPs   []netip.Prefix
	Keepalive    time.Duration
}

// DNS says who answers name lookups while the plan is active.
type DNS struct {
	// Servers are inside the tunnel, or loopback for the local resolver.
	Servers []netip.Addr
	// Manage is false when the system resolver must stay untouched.
	Manage bool
}

// LANAllow is one bounded exception. Prefix must be private or link-local.
type LANAllow struct {
	Prefix    netip.Prefix
	Protocol  string // "tcp", "udp" or "" for any
	Port      uint16 // 0 for any
	ExpiresAt *time.Time
}

// Bootstrap is one address and port that may be reached without the tunnel: a
// DNS-over-TLS provider, or the host of a list download the person asked for.
type Bootstrap struct {
	Address  netip.AddrPort
	Protocol string
}

// Resource is something the project created or changed on the system.
type Resource struct {
	ID       string // stable, e.g. "nft-table-inet-cavevpn"
	Kind     string // interface | route | rule | dns | firewall | process | file
	Previous string // reference to the earlier value, never a secret
	Written  string // what the project wrote, to detect later outside changes
}

// Recorder is the recovery journal. An adapter calls Intend before every
// change that a crash could leave behind, and Observed once it checked it.
type Recorder interface {
	Intend(r Resource) error
	Observed(r Resource) error
	Released(resourceID string) error
}

// Finding is the outcome of one check with the time it was made.
type Finding struct {
	Status     string // pass | fail | pending | unknown | unsupported
	ReasonCode string
	CheckedAt  time.Time
}

// Verification is what the adapter actually observed.
type Verification struct {
	Tunnel, Route, DNS, Block, EgressV4, EgressV6 Finding
}

// ResourceState compares a recorded resource with the live system.
type ResourceState struct {
	Resource Resource
	State    string // owned | changed-by-other | missing
}

// EventKind names a system change that makes earlier evidence stale.
type EventKind string

const (
	EventNetworkChanged EventKind = "network-changed"
	EventSuspend        EventKind = "suspend"
	EventResume         EventKind = "resume"
	EventUserSwitched   EventKind = "user-switched"
	EventTunnelLost     EventKind = "tunnel-lost"
	EventGuardTampered  EventKind = "guard-tampered"
	EventPowerChanged   EventKind = "power-changed"
)

// NetworkInfo describes the current network without naming it.
type NetworkInfo struct {
	// ID is a keyed local hash over more than the network name, because anyone
	// can copy a name.
	ID string
	// Label is the network name for display in the app, empty when the system
	// does not allow reading it. Never log, store or measure it.
	Label         string
	Kind          string // wifi | wired | other
	Secured       *bool
	CaptivePortal *bool
	OnBattery     *bool
}

// Event is one observed system change.
type Event struct {
	Kind    EventKind
	Network NetworkInfo
	At      time.Time
}

// Adapter is implemented once per operating system.
//
// Order for a connection: Prepare, Guard, Activate, Verify. Guard must be in
// place and verified before Activate changes a route. After any failure the
// guard stays when Plan.Strict is set. Every method is idempotent and returns
// *agentapi.Error for expected failures.
type Adapter interface {
	Capabilities(ctx context.Context) contracts.Capabilities
	// Inspect compares recorded resources with the system. It changes nothing.
	Inspect(ctx context.Context, recorded []Resource) ([]ResourceState, error)
	Prepare(ctx context.Context, p Plan, rec Recorder) error
	Guard(ctx context.Context, p Plan, rec Recorder) error
	Activate(ctx context.Context, p Plan, rec Recorder) error
	Verify(ctx context.Context, p Plan) (Verification, error)
	// Observe streams system changes until ctx ends. It sends one
	// network-changed event with the current network right after it starts.
	Observe(ctx context.Context) (<-chan Event, error)
	// Restore undoes the given resources. It leaves a resource alone and
	// reports it when somebody else changed it, unless override is set.
	Restore(ctx context.Context, rs []Resource, override bool, rec Recorder) ([]ResourceState, error)
	// RemoveOwned removes everything that carries the project's ownership mark.
	RemoveOwned(ctx context.Context) error

	agentapi.CounterSource
}
