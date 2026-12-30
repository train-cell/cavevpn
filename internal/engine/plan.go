package engine

import (
	"cmp"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/backoff"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/wgconf"
)

// target is what a person asked for.
type target struct {
	profile  contracts.Profile
	exit     string
	resolver string // the provider chosen when it was asked for
	skipIP   bool   // go on when the public address cannot be confirmed
	by       string // the account that asked for it, see control.go
}

func (t target) mode() string {
	if t.profile.RoutingMode == profileFilters {
		return ModeFilters
	}
	return t.profile.RoutingMode
}

func (t target) strict() bool   { return t.profile.FailureMode == "strict" && t.mode() != ModeFilters }
func (t target) combined() bool { return t.profile.Preset == "combined" }

// needsIP reports whether the profile stops traffic without a confirmed
// address.
func (t target) needsIP() bool {
	return t.combined() || t.profile.BlockWithoutExitIP != nil && *t.profile.BlockWithoutExitIP
}

// local reports whether this computer answers name lookups itself.
func (t target) local() bool {
	return t.mode() == ModeFilters || t.profile.DNSPolicy == "local-filter"
}

// link is a target worked out to the last address. It holds keys, so it stays
// in memory and is never printed.
type link struct {
	target
	plan     platform.Plan // as it is once everything was checked
	hold     bool          // applications wait until then
	canHold  bool          // the system can let them wait and still answer us
	provider resolver.Provider
	families []string
	filters  []string            // that the home gateway uses, nil when it did not say
	expect   addresses           // what the public address should be, if somebody said so
	inside   netip.Addr          // of the exit itself, behind the tunnel
	byName   bool                // the exit is known by name, not by address
	around   []platform.LANAllow // the exceptions that the routes know
	down     bool                // it was lost already when another target took over
}

// sameWay reports whether a target is reached like this link, so everything about
// the way there is known already.
func (l *link) sameWay(t target) bool {
	return l.mode() == t.mode() && l.exit == t.exit && val(l.profile.GatewayID) == val(t.profile.GatewayID)
}

func (*link) String() string   { return "link" }
func (*link) GoString() string { return "link" }

// failure is why an attempt did not work. reason is the kind a person knows,
// detail the exact finding.
type failure struct {
	reason, detail string
	interrupted    bool
	untouched      bool // it ended before anything was changed
	silent         bool // nobody answered, and nobody said anything wrong
}

func (f *failure) before() *failure { f.untouched = true; return f }

func (f *failure) exact() string { return orElse(f.detail, f.reason) }

// shown is the reason next to a state that goes on. "Lost" is only said while
// the agent brings back what was there. A first attempt has lost nothing, and
// after the last one nobody should wait for the next.
func (f *failure) shown(returning bool) string {
	if !returning && (f.reason == ReasonTunnel || f.reason == ReasonRoute) {
		return f.exact()
	}
	return f.reason
}

func (f *failure) retry() bool {
	return backoff.ShouldRetry(f.reason) && (f.detail == "" || backoff.ShouldRetry(f.detail))
}

func broken(reason, detail string) *failure { return &failure{reason: reason, detail: detail} }

// failedWith names an error. Text of the operating system ends here.
func failedWith(ctx context.Context, err error) *failure {
	var ae *agentapi.Error
	switch {
	case interrupted(ctx):
		return &failure{interrupted: true}
	case errors.Is(err, errLimit), errors.Is(err, context.DeadlineExceeded):
		return &failure{reason: "TIMEOUT"}
	case errors.As(err, &ae):
		detail, _ := ae.Params["reason"].(string)
		if missing, ok := ae.Params["missing"].([]string); ok && len(missing) > 0 && !slices.ContainsFunc(missing, notRoute) {
			return broken(ReasonOffline, "NO_ROUTE_TO_EXIT")
		}
		return broken(ae.Code, detail)
	}
	return &failure{reason: "INTERNAL"}
}

func notRoute(missing string) bool {
	return missing != "ipv4-route-to-exit" && missing != "ipv6-route-to-exit"
}

var dnsReasons = []struct {
	err    error
	detail string
}{
	{resolver.ErrPortInUse, "DNS_PORT_IN_USE"}, {resolver.ErrMissing, "DNS_PROGRAM_MISSING"}, {resolver.ErrFilter, "FILTER_NOT_WORKING"},
	{resolver.ErrUntrusted, "DNS_PROVIDER_UNTRUSTED"}, {resolver.ErrValidation, "DNSSEC_FAILED"}, {resolver.ErrUnreachable, "DNS_PROVIDER_UNREACHABLE"},
	{resolver.ErrNotRunning, "DNS_NOT_RUNNING"}, {resolver.ErrNoAnswer, "DNS_NO_ANSWER"},
}

func dnsDetail(err error) string {
	for _, r := range dnsReasons {
		if errors.Is(err, r.err) {
			return r.detail
		}
	}
	return "DNS_NO_ANSWER"
}

// The only networks an exception can ever be about.
var privateNets = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
}

// lan lists what stays reachable around the tunnel. General access only counts
// on a network the person marked as trusted: on any other one, whoever runs it
// decides what a private address leads to. A private range that the tunnel of the
// plan uses itself is left out, because no system takes both. The systems do not
// say which part of it this network uses, so all of it stays closed.
func (e *Engine) lan(t target, plan platform.Plan) []platform.LANAllow {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.combined() || t.mode() == ModeFilters {
		return nil
	}
	var out []platform.LANAllow
	if id := e.m.network.ID; t.profile.LanAccess && id != "" && slices.Contains(t.profile.AutoConnect.TrustedNetworkIDs, id) {
		for _, p := range privateNets {
			if !policy.HitsTunnel(p, plan) {
				out = append(out, platform.LANAllow{Prefix: p})
			}
		}
	}
	for _, l := range e.m.leases {
		if r, ok := readRule(l); ok && !e.lanClosed() && r.inactive(e.m.network.ID) == "" {
			out = append(out, r.allow(l.ExpiresAt)...)
		}
	}
	// The order is complete, so the same rules always give the same guard.
	slices.SortFunc(out, func(a, b platform.LANAllow) int {
		return cmp.Or(a.Prefix.Addr().Compare(b.Prefix.Addr()), cmp.Compare(a.Prefix.Bits(), b.Prefix.Bits()),
			cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Port, b.Port), when(a.ExpiresAt).Compare(when(b.ExpiresAt)))
	})
	return out
}

func when(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// links works out every way to reach the target, best first. It changes
// nothing.
func (e *Engine) links(ctx context.Context, t target) ([]*link, *failure) {
	l := &link{target: t}
	l.plan = platform.Plan{Strict: t.strict(), DNS: platform.DNS{Manage: true}}
	if t.local() {
		p, ok := resolver.LookupProvider(t.resolver)
		if !ok {
			return nil, broken("PROFILE_UNSUPPORTED", "DNS_PROVIDER_NOT_CHOSEN")
		}
		l.provider = p
		at, err := e.o.Resolver.Reserve()
		if err != nil {
			return nil, e.dnsFailure(ctx, err)
		}
		for _, a := range at {
			l.plan.DNS.Servers = append(l.plan.DNS.Servers, a.Addr())
		}
	}
	if t.mode() == ModeFilters {
		for _, a := range l.provider.Endpoints() {
			l.plan.Bootstrap = append(l.plan.Bootstrap, platform.Bootstrap{Address: a, Protocol: "tcp"})
		}
		return []*link{l}, nil
	}

	wait, _ := e.ability(ctx, "hold-until-verified")
	if unsure(wait) { // without it a strict profile would be less than it says
		return nil, broken("TIMEOUT", ReasonSystem)
	}
	l.canHold = wait.Supported
	l.hold = l.canHold && (t.strict() || t.needsIP())
	if t.needsIP() && !l.hold {
		return nil, broken("PROFILE_UNSUPPORTED", "HOLD_UNAVAILABLE")
	}
	spec, ref, f := e.route(ctx, t, &l.filters)
	if f != nil {
		return nil, f
	}
	l.families = spec.Families()
	l.expect = addresses{v4: spec.ExpectedV4, v6: spec.ExpectedV6}
	l.inside = insideOf(spec)
	if !t.local() {
		if len(spec.DNS) == 0 {
			return nil, broken("PROFILE_UNSUPPORTED", "EXIT_HAS_NO_DNS")
		}
		l.plan.DNS.Servers = spec.DNS
	}
	_, perr := netip.ParseAddrPort(spec.Endpoint)
	l.byName = perr != nil
	at, f := e.endpoints(ctx, spec.Endpoint, ref)
	if f != nil {
		return nil, f
	}
	var out []*link
	for _, a := range at {
		c := *l
		c.plan.Tunnel = &platform.Tunnel{
			PrivateKey: spec.PrivateKey[:], Addresses: spec.Addresses, MTU: spec.MTU, PublicKey: spec.PublicKey[:],
			Endpoint: a, AllowedIPs: spec.AllowedIPs, Keepalive: time.Duration(spec.Keepalive) * time.Second,
		}
		if spec.PresharedKey != nil {
			c.plan.Tunnel.PresharedKey = spec.PresharedKey[:]
		}
		c.plan.LAN = e.lan(t, c.plan)
		out = append(out, &c)
	}
	return out, nil
}

// route finds the tunnel of a target: a stored exit, or the home gateway. That one
// also says which filters it uses.
func (e *Engine) route(ctx context.Context, t target, used *[]string) (s exits.Spec, addressRef string, f *failure) {
	if t.mode() != ModeDirect {
		if e.o.Tunnels == nil || val(t.profile.GatewayID) == "" {
			return s, "", broken("PROFILE_UNSUPPORTED", "NO_GATEWAY")
		}
		g, aerr := e.o.Tunnels.Tunnel(ctx, *t.profile.GatewayID, t.mode())
		if aerr != nil {
			return s, "", failedWith(ctx, aerr)
		}
		*used = g.Filters
		private, f := e.key(ctx, g.PrivateKeyRef)
		if f != nil {
			return s, "", f
		}
		s = exits.Spec{PrivateKey: *private, Endpoint: g.Endpoint, Addresses: g.Addresses, AllowedIPs: g.AllowedIPs, DNS: g.DNS, MTU: g.MTU,
			Keepalive: int(g.Keepalive / time.Second), ExpectedV4: g.ExpectedV4, ExpectedV6: g.ExpectedV6}
		if copy(s.PublicKey[:], g.PublicKey) != len(s.PublicKey) {
			return s, "", broken("PROFILE_UNSUPPORTED", "NO_GATEWAY")
		}
		if g.PresharedKeyRef != "" {
			if s.PresharedKey, f = e.key(ctx, g.PresharedKeyRef); f != nil {
				return s, "", f
			}
		}
		return s, "", nil
	}
	e.mu.Lock()
	x := e.m.exits[t.exit]
	e.mu.Unlock()
	if x == nil {
		return s, "", &failure{reason: ReasonExitGone}
	}
	s, f = e.spec(ctx, x.SecretRef)
	return s, x.AddressRef, f
}

func (e *Engine) key(ctx context.Context, ref string) (*wgconf.Key, *failure) {
	b, err := e.o.Secrets.Get(ctx, ref)
	if err != nil {
		return nil, e.secretFailure(ctx)
	}
	defer clear(b)
	k := new(wgconf.Key)
	if len(b) != len(k) {
		return nil, &failure{reason: "SECRET_MISSING"}
	}
	copy(k[:], b)
	return k, nil
}

func (e *Engine) secretFailure(ctx context.Context) *failure {
	if interrupted(ctx) {
		return &failure{interrupted: true}
	}
	if e.o.Secrets.State() != "ready" {
		return &failure{reason: "SECRET_STORE_LOCKED"}
	}
	return &failure{reason: "SECRET_MISSING"}
}

const lookupLimit = 5 * time.Second

// endpoints finds the addresses of an exit. While our guard is up without a
// working tunnel no name can be looked up: the question would have to go
// through the tunnel it is needed for. Then the last known address has to do.
// While an exit is exchanged for another one, the old tunnel still works, and a
// tunnel that is held back still works for the agent.
func (e *Engine) endpoints(ctx context.Context, endpoint, ref string) ([]netip.AddrPort, *failure) {
	if a, err := netip.ParseAddrPort(endpoint); err == nil {
		return []netip.AddrPort{a}, nil
	}
	host, p, err := net.SplitHostPort(endpoint)
	port, perr := strconv.ParseUint(p, 10, 16)
	if err != nil || perr != nil {
		return nil, &failure{reason: "SECRET_MISSING"}
	}
	var out []netip.AddrPort
	names := e.heldNames()
	if e.co.cur != nil || e.co.back != nil || !e.holding() || len(names) > 0 {
		c, cancel := context.WithTimeout(ctx, lookupLimit)
		found, _ := e.o.Lookup(c, host, names)
		cancel()
		if interrupted(ctx) {
			return nil, &failure{interrupted: true}
		}
		// IPv4 first: more networks carry it. The other one is tried when this
		// network has no way there.
		slices.SortStableFunc(found, func(a, b netip.Addr) int { return a.Unmap().BitLen() - b.Unmap().BitLen() })
		for _, a := range found[:min(len(found), 4)] {
			out = append(out, netip.AddrPortFrom(a.Unmap(), uint16(port)))
		}
		if len(out) > 0 {
			e.co.found.name, e.co.found.at = endpoint, slices.Clone(out)
		}
	}
	if len(out) == 0 && ref != "" {
		if b, err := e.o.Secrets.Get(ctx, ref); err == nil {
			if b, ok := unseal(sealAddress, b); ok {
				if a, err := netip.ParseAddrPort(string(b)); err == nil {
					out = append(out, a)
				}
			}
		}
	}
	// An exit that never worked has no known address. The first attempt found
	// one before the guard was up, and the next ones go on with it. Otherwise a
	// silent exit would be called a missing network from the second attempt on.
	if len(out) == 0 && e.co.found.name == endpoint {
		out = slices.Clone(e.co.found.at)
	}
	if len(out) == 0 {
		return nil, broken(ReasonOffline, "EXIT_NOT_FOUND")
	}
	return out, nil
}

// heldNames are the name servers behind a tunnel that only the agent may use for
// now. The system waits together with all applications, so it cannot be asked.
// Without this nobody could go from a wrong exit to one that is given by name,
// other than by giving up the protection first. Without a tunnel, after a pause
// for example, asking them would only take time.
func (e *Engine) heldNames() []netip.Addr {
	if g := e.co.guard; g != nil && g.Hold && g.Tunnel != nil && !e.co.bare {
		return g.DNS.Servers
	}
	return nil
}

const abilityTime = time.Minute

// abilities remembers for a minute what the system can do.
type abilities struct {
	mu    sync.Mutex
	at    time.Duration
	items map[string]contracts.CapabilitiesItemsItem
	lost  int // how often they were forgotten
}

func (a *abilities) forget() {
	a.mu.Lock()
	a.items = nil
	a.lost++
	a.mu.Unlock()
}

func (e *Engine) ability(ctx context.Context, name string) (contracts.CapabilitiesItemsItem, bool) {
	it, ok := e.able(ctx)[name]
	return it, ok
}

func (e *Engine) can(ctx context.Context, name string) bool {
	it, ok := e.ability(ctx, name)
	return ok && it.Supported
}

// able asks the system. That can take as long as ctx allows, so nobody else
// waits for the answer meanwhile.
func (e *Engine) able(ctx context.Context) map[string]contracts.CapabilitiesItemsItem {
	a := &e.abilities
	a.mu.Lock()
	known, lost := a.items, a.lost
	if known != nil && e.mono()-a.at > abilityTime {
		known = nil
	}
	a.mu.Unlock()
	if known != nil {
		return known
	}
	at := e.mono()
	items, answered := map[string]contracts.CapabilitiesItemsItem{}, ctx.Err() == nil
	for _, it := range e.o.Adapter.Capabilities(ctx).Items {
		items[it.Name] = it
		answered = answered && !unsure(it)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// Without an answer it is worth nothing in a minute, or in a second. The same
	// goes when somebody said in between that things have changed.
	if answered && ctx.Err() == nil && a.lost == lost {
		a.items, a.at = items, at
	}
	return items
}

// ReasonSystem is about something that may be there: the system did not say.
const ReasonSystem = "SYSTEM_SILENT"

func unsure(it contracts.CapabilitiesItemsItem) bool {
	return !it.Supported && val(it.ReasonCode) == ReasonSystem
}

// lacks names what the system is missing for a target, so a person can install
// it. Something the adapter does not mention is left for it to decide, and so is
// what the system did not say in time: an attempt asks again, more than once.
//
// Whoever asks here keeps every other change waiting, also the one to disconnect.
// So a system that says nothing at all is not waited for.
func (e *Engine) lacks(ctx context.Context, t target) []string {
	ctx, cancel := context.WithTimeout(ctx, probeLimit)
	defer cancel()
	able := e.able(ctx)
	need := []string{"dns"}
	if t.mode() != ModeFilters {
		need = append(need, "wireguard")
	}
	if t.strict() {
		need = append(need, "strict-killswitch")
	}
	if t.needsIP() {
		// Until the address is known, only our own questions may use the tunnel.
		need = append(need, "hold-until-verified")
	}
	if t.local() {
		need = append(need, "local-filters")
	}
	var out []string
	for _, n := range need {
		it, ok := able[n]
		if ok && it.Supported || !ok && n != "hold-until-verified" || unsure(it) {
			continue
		}
		if len(it.Requirements) == 0 {
			it.Requirements = []string{n}
		}
		for _, r := range it.Requirements {
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
}

// holding reports whether something of ours is on the system.
func (e *Engine) holding() bool { return e.jn() != nil && len(e.jn().Owned()) > 0 }
