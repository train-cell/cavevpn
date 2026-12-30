// Package agentapi is the seam between the privileged agent and its modules.
//
// The engine owns the socket, revisions, idempotency and the connection state.
// A module only registers handlers for its own commands and talks back through
// Host, so modules can be built and tested without the engine.
package agentapi

import (
	"context"
	"encoding/json"
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

// Caller is the verified local peer. It comes from the operating system, never
// from the message.
type Caller struct {
	UID  string // numeric UID on Unix, SID on Windows
	PID  int
	Root bool
}

// Call is one validated request.
type Call struct {
	Caller    Caller
	Command   string
	RequestID string
	Payload   json.RawMessage
}

// Error is what a handler returns when it refuses or fails. Params must hold
// only values that are safe to show: no addresses, names, keys or OS messages.
type Error struct {
	Code       string // a reasonCode from error.schema.json
	Params     map[string]any
	Retryable  bool
	NextAction string
	Cause      error // for local tests only, never serialized or logged
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }

// Fail builds an Error with just a code.
func Fail(code string) *Error { return &Error{Code: code} }

// Handler serves one command. The result must match the command's response
// schema. The engine bumps the revision only when an accepted command changed
// stored settings or the requested connection. Opening a file or running a
// check never makes somebody's open edit stale.
type Handler func(ctx context.Context, c Call) (any, *Error)

// Host is what the engine offers to modules.
type Host interface {
	// Snapshot returns the current authoritative state.
	Snapshot() contracts.Snapshot
	// Publish sends an event declared in commands.json to every subscriber.
	Publish(event string, data any)
	// Preferences returns the stored user preferences.
	Preferences() contracts.Preferences
	// Now is the wall clock and Mono a monotonic reading; both are injectable.
	Now() time.Time
	Mono() time.Duration
	// DataDir is the agent's private directory (0700, owned by the service).
	DataDir() string
	// Draft returns the content behind a one-time import handle, so a module
	// can use a file the desktop shell sent through exits.inspect. With consume
	// the handle stops working. It fails with NOT_FOUND once expired.
	Draft(handle, format string, consume bool) ([]byte, *Error)
	// RunOperation starts a long task, returns its operation at once and
	// publishes operation.progress as fn reports stages.
	RunOperation(kind string, fn func(ctx context.Context, stage func(string)) *Error) (contracts.Operation, *Error)
}

// Module is a set of commands with a lifecycle.
type Module interface {
	Name() string
	Handlers() map[string]Handler
	Start(ctx context.Context, h Host) error
	Stop() error
}

// Observer is optional. The engine calls it for modules that want to see what
// it publishes, in order. Calls must return quickly and must not block.
type Observer interface {
	Observe(event string, data any) // the same values that go to Host.Publish
	ObserveProbe(p Probe)
}

// Probe is one finished health check. It never names its target.
type Probe struct {
	Check    string        // tunnel | route | dns | egressV4 | egressV6 | block | exitIp
	Outcome  string        // ok | error | timeout
	Duration time.Duration // monotonic
}

// Attention is optional for a Host. Modules slow down while nobody watches.
type Attention interface {
	Watched() bool // true while an app window is on screen
}

// Rechecker is optional for a Host. A module calls it when it learns that the
// running connection may no longer be the one the person chose. The engine then
// asks its TunnelSource again and stops calling the connection protected until
// the answer is in. A refusal ends the tunnel; a strict guard stays in place.
type Rechecker interface {
	Recheck()
}

// Waker is optional for a Module. The engine calls it when the first window
// becomes visible, so the module does not wait for its next slow tick.
type Waker interface {
	Wake()
}

// Counters is one reading of the tunnel. A nil field means "not available",
// which is different from zero.
type Counters struct {
	At               time.Duration // monotonic
	InterfaceUp      *bool
	RxBytes, TxBytes *uint64
	HandshakeAge     *time.Duration
	FirewallDrops    *uint64
	DNSQueries       *uint64
	DNSBlocked       *uint64
	// SessionID changes whenever counters may have been reset.
	SessionID string
}

// CounterSource is implemented by the platform side and read by telemetry.
type CounterSource interface {
	ReadCounters(ctx context.Context) (Counters, error)
}

// SecretStore keeps private keys and endpoints. Only references leave it.
type SecretStore interface {
	State() string // ready | locked | unavailable
	Put(ctx context.Context, kind string, secret []byte) (ref string, err error)
	Get(ctx context.Context, ref string) ([]byte, error)
	Delete(ctx context.Context, ref string) error
}

// SecretLister is optional for a SecretStore. The engine uses it at startup to
// remove secrets a crash left without an owner.
type SecretLister interface {
	List(ctx context.Context) (refs []string, err error)
}

// TunnelSource is implemented by the gateway client module. It tells the
// engine how to reach a joined gateway.
type TunnelSource interface {
	Tunnel(ctx context.Context, gatewayID, routingMode string) (TunnelSpec, *Error)
}

// TunnelSpec describes a tunnel without holding a secret: keys are references
// into the SecretStore.
type TunnelSpec struct {
	PrivateKeyRef, PresharedKeyRef string
	PublicKey                      []byte
	Endpoint                       string // host:port
	Addresses, AllowedIPs          []netip.Prefix
	DNS                            []netip.Addr
	MTU                            int
	Keepalive                      time.Duration
	ExpectedV4, ExpectedV6         netip.Addr // zero when not declared
	// Filters are the categories the gateway blocks for this computer. Nil means
	// that it did not say, which is not the same as none. When they change, the
	// module calls Rechecker.
	Filters []string
}
