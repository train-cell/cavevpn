package nethelper

import (
	"context"
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// System is the only door to the kernel and to other programs. The engine
// decides order and recovery, an implementation carries out one step.
//
// Every step is idempotent: running it again on a finished system changes
// nothing. That is what makes recovery the same code as the first run.
type System interface {
	// Check compiles and tests everything without changing the machine.
	Check(ctx context.Context, v netstate.View) error
	// Base turns on forwarding and creates the tunnel interface. The rules
	// must already be in place.
	Base(ctx context.Context, v netstate.View) error
	// Rules replaces the machine's ruleset in one step.
	Rules(ctx context.Context, v netstate.View) error
	// SetClosed changes which profile slots pass nothing, without a reload. A
	// pause, which only Rules can begin, ends with it for every slot.
	SetClosed(ctx context.Context, slots []int) error
	// Paths creates the namespaces, second tunnels and routes that v needs.
	Paths(ctx context.Context, v netstate.View) error
	// Resolvers writes settings and runs one resolver per profile in use.
	Resolvers(ctx context.Context, v netstate.View) error
	// Exceptions rewrites only the exception and own-block lists.
	Exceptions(ctx context.Context, v netstate.View) error
	// Tidy removes parts that v no longer uses.
	Tidy(ctx context.Context, v netstate.View) error

	// SyncPeers makes the tunnel accept exactly the devices in v.
	SyncPeers(ctx context.Context, v netstate.View) error
	// PutPeer adds or updates one device. DropPeer removes one with everything
	// it had open.
	PutPeer(ctx context.Context, v netstate.View, p netstate.Peer) error
	DropPeer(ctx context.Context, p netstate.Peer) error
	// ForgetFlows ends open connections of the given devices, so none of them
	// continues on a path that no longer applies.
	ForgetFlows(ctx context.Context, devices []netip.Addr) error

	// Probe tests one profile for real.
	Probe(ctx context.Context, v netstate.View, pr netstate.Profile) Health
	// ExitAddress asks a service which address it sees through an exit.
	ExitAddress(ctx context.Context, v netstate.View, e netstate.Exit, url string) (ExitIP, error)
	// Observe reads the current state of the kernel into st.
	Observe(ctx context.Context, v netstate.View, st *Status) error

	// Keys are files only this program reads.
	TunnelKey() (public string, err error)
	NewExitKey(id string) (public string, err error)
	StoreExitKey(id string, private, preshared []byte) (public string, err error)
	DropExitKey(id string) error

	WriteFilter(ctx context.Context, category string, domains []string) error
	Machine() (Machine, error)
	// Changes reports "network" when addresses change and "rules" when somebody
	// else touches the project's rules. It stays silent otherwise.
	Changes(ctx context.Context) (<-chan string, error)
	// Intact compares the rules in the kernel with the ones written last.
	Intact(ctx context.Context, v netstate.View) (bool, error)
	// Missing names a link or namespace that v needs and that is gone, or
	// nothing.
	Missing(v netstate.View) string
}

// Machine are facts about the computer that the rules depend on.
type Machine struct {
	OnLink            []netip.Prefix // public ranges of the local network
	OnlyOwnForwarding bool           // nothing was forwarded before the gateway
	SettingsLost      bool           // somebody turned off a kernel setting the gateway needs
}

// Clock is injectable, so tests do not wait for real minutes.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f once after d, on a clock that ignores wall time jumps.
	AfterFunc(d time.Duration, f func()) (stop func() bool)
	// Mono is a monotonic reading.
	Mono() time.Duration
}

var started = time.Now()

type realClock struct{}

func (realClock) Now() time.Time      { return time.Now() }
func (realClock) Mono() time.Duration { return time.Since(started) }
func (realClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, func() {
		defer crash.Report()
		f()
	}).Stop
}
