package linux

import (
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/wgctrl"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

// Options configures the adapter. The zero value is right for the service.
type Options struct {
	StateDir string // survives a restart, 0700
	RunDir   string // gone after a restart
}

// Adapter implements platform.Adapter.
type Adapter struct {
	o Options

	mu sync.Mutex // one change at a time

	busMu sync.Mutex
	bus   *dbus.Conn

	wgOnce sync.Once
	wg     *wgctrl.Client
	wgErr  error

	// state is what the last successful calls left behind.
	stateMu sync.Mutex
	state   struct {
		plan    *platform.Plan // guard currently wanted, for self-repair
		opts    guardOptions
		guard   noted
		leases  []string
		tunnel  bool     // a tunnel is supposed to be up
		routing *routing // routes and rules currently wanted, for self-repair
		refused string   // the NetworkManager process that would not run our links
		facts   Facts
		factsAt time.Time
		probes  uint64 // packets our own tests had dropped
		checks  map[string]platform.Finding
	}
	instance string
	held     map[pair]time.Time // where containers were found, under mu
}

var _ platform.Adapter = (*Adapter)(nil)

// New returns an adapter. It changes nothing until a plan is applied.
func New(o Options) *Adapter {
	if o.StateDir == "" {
		o.StateDir = DefaultStateDir
	}
	if o.RunDir == "" {
		o.RunDir = DefaultRunDir
	}
	a := &Adapter{o: o, instance: strconv.FormatInt(time.Now().UnixNano(), 36)}
	a.state.checks = map[string]platform.Finding{}
	return a
}

// noJournal is used when the caller keeps no journal.
type noJournal struct{}

func (noJournal) Intend(platform.Resource) error   { return nil }
func (noJournal) Observed(platform.Resource) error { return nil }
func (noJournal) Released(string) error            { return nil }

func orNoJournal(r platform.Recorder) platform.Recorder {
	if r == nil {
		return noJournal{}
	}
	return r
}

func isAdmin() bool {
	if os.Geteuid() != 0 {
		return false
	}
	for _, line := range strings.Split(readTrim("/proc/self/status"), "\n") {
		if v, ok := strings.CutPrefix(line, "CapEff:"); ok {
			caps, err := strconv.ParseUint(strings.TrimSpace(v), 16, 64)
			return err == nil && caps&(1<<unix.CAP_NET_ADMIN) != 0
		}
	}
	return false
}

func kernelWireGuard() bool {
	_, err := netlink.GenlFamilyGet("wireguard")
	return err == nil
}

func readResolvConf() ResolvConf {
	target, _ := os.Readlink("/etc/resolv.conf")
	content, _ := os.ReadFile("/etc/resolv.conf")
	return ClassifyResolvConf(target, string(content))
}

// factsNow reuses a reading for a few seconds, so that the four steps of one
// connection decide on the same picture.
func (a *Adapter) factsNow(ctx context.Context, fresh bool) (Facts, Choice) {
	a.stateMu.Lock()
	f, at := a.state.facts, a.state.factsAt
	a.stateMu.Unlock()
	if fresh || time.Since(at) > 5*time.Second {
		f = a.findFacts(ctx)
		a.stateMu.Lock()
		if a.state.facts, a.state.factsAt = f, time.Now(); f.BusSilent {
			a.state.factsAt = time.Time{} // ask again the next time
		}
		a.stateMu.Unlock()
	}
	return f, Choose(f)
}

// fail turns a system error into a reason code. The original error stays in
// Cause, which is never shown or stored.
func fail(err error) error {
	if err == nil {
		return nil
	}
	var ae *agentapi.Error
	if errors.As(err, &ae) {
		return ae
	}
	code, retry := "INTERNAL", false
	switch {
	case errors.Is(err, errForeignTable), errors.Is(err, errForeignLink), errors.Is(err, errForeignRoutes):
		code = "CONFLICT"
	case errors.Is(err, unix.EPERM), errors.Is(err, unix.EACCES), refused(err):
		code = "PERMISSION_DENIED"
	case noSpace(err):
		code = "STORAGE_FULL"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code, retry = "TIMEOUT", true
	case errors.Is(err, unix.EBUSY), errors.Is(err, unix.EAGAIN):
		code, retry = "BUSY", true
	}
	return &agentapi.Error{Code: code, Retryable: retry, Cause: err}
}

func missing(what []string) error {
	return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": what}}
}

// Capabilities names what this machine can do and what exactly is missing.
func (a *Adapter) Capabilities(ctx context.Context) contracts.Capabilities {
	f, c := a.factsNow(ctx, true)
	plat := "linux-x64"
	if runtime.GOARCH == "arm64" {
		plat = "linux-arm64"
	}
	live, _ := readGuard()
	tunnelUp := false
	if l, err := ownLink(tunnelLink); err == nil && l != nil {
		tunnelUp = l.Attrs().Flags&unix.IFF_UP != 0
	}
	armed := a.armed()
	noV6 := append([]string(nil), c.MissingTunnel...)
	if !f.IPv6 {
		noV6 = append(noV6, "kernel-ipv6")
	}
	noDNS := c.MissingDNS
	if !f.Admin {
		noDNS = append([]string{"administrator-rights"}, noDNS...)
	}
	return contracts.Capabilities{SchemaVersion: 1, Platform: plat, Items: []contracts.CapabilitiesItemsItem{
		a.capability(c, "wireguard", c.MissingTunnel, tunnelUp, "tunnel"),
		a.capability(c, "firewall-guard", c.MissingTunnel, live.Ours, "block"),
		a.capability(c, "hold-until-verified", append(slices.Clone(c.MissingTunnel), c.MissingAccount...), live.Ours, "block"),
		a.capability(c, "strict-killswitch", c.MissingStrict, armed && live.Ours, "block"),
		a.capability(c, "hostile-routes", c.MissingTunnel, tunnelUp, "route"),
		a.capability(c, "dns", noDNS, tunnelUp && len(noDNS) == 0, "dns"),
		a.capability(c, "local-filters", append(slices.Clone(noDNS), c.MissingAccount...), fileLink(dnsLink), "dns"),
		a.capability(c, "ipv4-egress", c.MissingTunnel, tunnelUp, "egressV4"),
		a.capability(c, "ipv6-egress", noV6, tunnelUp && f.IPv6, "egressV6"),
		a.capability(c, "lan-exceptions", c.MissingTunnel, len(live.Leases) > 0, ""),
		a.capability(c, "traffic-counters", c.MissingTunnel, tunnelUp, ""),
	}}
}

func fileLink(name string) bool {
	l, err := ownLink(name)
	return err == nil && l != nil
}

func (a *Adapter) capability(c Choice, name string, miss []string, configured bool, check string) contracts.CapabilitiesItemsItem {
	it := contracts.CapabilitiesItemsItem{Name: name, Supported: len(miss) == 0, Configured: configured}
	if len(miss) > 0 {
		var r string
		r, it.Requirements = c.why(miss)
		it.ReasonCode = &r
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if fd, ok := a.state.checks[check]; ok && configured {
		at := fd.CheckedAt.UTC().Format(time.RFC3339)
		it.LastCheckedAt = &at
		it.Verified = fd.Status == "pass"
		if fd.Status != "pass" && it.ReasonCode == nil && fd.ReasonCode != "" {
			r := fd.ReasonCode
			it.ReasonCode = &r
		}
	}
	return it
}

// Prepare decides whether the plan can work here. It changes nothing.
func (a *Adapter) Prepare(ctx context.Context, p platform.Plan, _ platform.Recorder) error {
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return err
	}
	f, c := a.factsNow(ctx, true)
	switch {
	case p.Strict && len(c.MissingStrict) > 0:
		return c.lacks(c.MissingStrict)
	case p.Tunnel != nil && len(c.MissingTunnel) > 0, !f.Netfilter:
		return c.lacks(c.MissingTunnel)
	case p.DNS.Manage && len(c.MissingDNS) > 0:
		return c.lacks(c.MissingDNS)
	}
	if err := checkAccount(p, c); err != nil {
		return err
	}
	live, err := readGuard()
	if err != nil {
		return fail(err)
	}
	if live.Exists && !live.Ours {
		return fail(errForeignTable)
	}
	own := 0
	for _, name := range []string{tunnelLink, dnsLink} {
		l, err := ownLink(name)
		if err != nil {
			return fail(err)
		}
		if l != nil {
			own = l.Attrs().Index
		}
	}
	if err := checkTableIsFree(own); err != nil {
		return fail(err)
	}
	if p.Tunnel == nil {
		return nil
	}
	if err := policy.CheckOverlap(p, localNets()); err != nil {
		return err
	}
	// With the transport mark the lookup skips our own table and shows whether
	// this network can reach the exit at all.
	if _, _, err := routeTo(p.Tunnel.Endpoint.Addr(), transportMark, 0); err != nil {
		fam := "ipv4-route-to-exit"
		if p.Tunnel.Endpoint.Addr().Is6() {
			fam = "ipv6-route-to-exit"
		}
		return missing([]string{fam})
	}
	return nil
}

// checkAccount refuses a plan whose promise depends on recognising the local
// resolver when its account is missing. Going on would either stop the resolver
// or let every program through.
func checkAccount(p platform.Plan, c Choice) error {
	local := p.DNS.Manage && slices.ContainsFunc(p.DNS.Servers, netip.Addr.IsLoopback)
	if (p.Hold || local) && len(c.MissingAccount) > 0 {
		return c.lacks(c.MissingAccount)
	}
	return nil
}

func localNets() []policy.LocalNet {
	up := findUplink()
	var out []policy.LocalNet
	links, err := netlink.LinkList()
	if err != nil {
		return nil
	}
	for _, l := range links {
		if isOurs(l) || l.Attrs().Flags&unix.IFF_LOOPBACK != 0 {
			continue
		}
		addrs, err := netlink.AddrList(l, netlink.FAMILY_ALL)
		if err != nil {
			continue
		}
		for _, ad := range addrs {
			ip, ok := netip.AddrFromSlice(ad.IP)
			if !ok {
				continue
			}
			ones, _ := ad.Mask.Size()
			n := policy.LocalNet{Prefix: netip.PrefixFrom(ip.Unmap(), ones)}
			if l.Attrs().Index == up.index && up.gateway.IsValid() && up.gateway.Is4() == n.Prefix.Addr().Is4() {
				n.Gateway = up.gateway
			}
			out = append(out, n)
		}
	}
	return out
}

// Guard puts the firewall rules in place and proves that they stop a packet.
func (a *Adapter) Guard(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	rec = orNoJournal(rec)
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// Everything may be open while this waits, so it does not wait long for the
	// services of the system. Whether the next start can be closed is their answer,
	// and without it the guard is set all the same. Prepare insists on it before a
	// connection begins.
	fctx, cancel := context.WithTimeout(ctx, time.Second)
	f, c := a.factsNow(fctx, false)
	cancel()
	if p.Strict && len(c.certain(c.MissingStrict)) > 0 {
		return c.lacks(c.MissingStrict)
	}
	if err := checkAccount(p, c); err != nil {
		return err
	}
	var old []netip.AddrPort
	if p.Tunnel != nil {
		// Until Activate has moved the tunnel, the old exit stays reachable for
		// the tunnel itself. Programs never see a gap, only one new handshake.
		if s, err := a.peer(); err == nil && s.endpoint != p.Tunnel.Endpoint && a.lets(s.endpoint) {
			old = append(old, s.endpoint)
		}
	}
	if err := a.setGuard(ctx, p, f, rec, old...); err != nil {
		return fail(err)
	}
	if p.Hold {
		// Only here, not whenever the guard is set: Activate sets it again after a
		// change of the exit, and would throw away the handshake it has just begun.
		if err := a.dropStaged(); err != nil {
			return fail(err)
		}
	}
	return fail(a.setBootGuard(p.Strict, rec))
}

// lets reports whether the guard that this process has set lets the tunnel go to
// an exit. The link alone does not tell whose exit is on it: another program can
// have put its own there, and the guard must not open for that one. After a start
// nothing is known yet, and then the answer is no.
func (a *Adapter) lets(exit netip.AddrPort) bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return slices.Contains(a.state.opts.Endpoints, exit)
}

func (a *Adapter) setGuard(ctx context.Context, p platform.Plan, f Facts, rec platform.Recorder, old ...netip.AddrPort) error {
	now := time.Now()
	g := policy.BuildGuard(p, now, old...)
	res := platform.Resource{ID: resGuard, Kind: "firewall"}
	if g.Empty() {
		if live, err := readGuard(); err != nil || !live.Ours {
			return err
		}
		// First the tunnel, which has no place in such a plan. Without the guard
		// it would be open to the exit until Activate removes it.
		if err := a.dropTunnel(ctx, rec); err != nil {
			return err
		}
		a.rememberGuard(nil, guardOptions{}, liveGuard{})
		if err := removeGuard(); err != nil {
			return err
		}
		return rec.Released(resGuard)
	}
	o := guardOptions{Hold: p.Hold, Accounts: map[policy.Account]uint32{policy.AccountAgent: 0}}
	if f.DNSAccount != nil {
		o.Accounts[policy.AccountDNS] = *f.DNSAccount
	}
	if p.Tunnel != nil {
		o.Endpoints = append([]netip.AddrPort{p.Tunnel.Endpoint}, old...)
	}
	o.Inside = a.insideNow(notInside(p, o.Endpoints))
	planned := []platform.Resource{res}
	if p.Strict && !a.armed() {
		planned = append(planned, bootGuard) // follows right after, in setBootGuard
	}
	if err := local.IntendAll(rec, planned...); err != nil {
		return err
	}
	live, err := applyGuard(g, o, now)
	if err != nil {
		return err
	}
	if err := noteGuard(a.o.RunDir, live); err != nil {
		return err
	}
	a.rememberGuard(&p, o, live)
	// A container that has just gone is no reason to give up the connection. The
	// observer comes back to it.
	_ = a.setInside()
	if v4, v6 := a.probe(g.Block); v4 == probeOpen || v6 == probeOpen {
		return &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": ReasonGuardIneffect}}
	}
	if err := dropWaiting(); err != nil {
		return err
	}
	res.Written = writtenGuard(live)
	return rec.Observed(res)
}

func writtenGuard(l liveGuard) string {
	return "nft:" + l.Digest + ":" + strings.Join(l.Leases, ",")
}

func (a *Adapter) wantTunnel(on bool) {
	a.stateMu.Lock()
	a.state.tunnel = on
	a.stateMu.Unlock()
}

// routing is what sends traffic into the tunnel.
type routing struct {
	allowed    []netip.Prefix
	lan        []platform.LANAllow
	ipv6       bool
	peerRoutes bool // added by this adapter, not by NetworkManager
	routes     string
	rules      string
}

func (a *Adapter) wantRouting(r *routing) {
	a.stateMu.Lock()
	a.state.routing = r
	a.stateMu.Unlock()
}

// repairRouting puts back routes and rules that somebody else removed. A network
// manager that reconfigures a card may delete every rule it did not add itself
// (systemd-networkd does so by default). The guard keeps such a moment closed,
// but without the rules nothing reaches the tunnel either.
func (a *Adapter) repairRouting() (repaired bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stateMu.Lock()
	want := a.state.routing
	a.stateMu.Unlock()
	if want == nil {
		return false
	}
	l, err := ownLink(tunnelLink)
	if err != nil || l == nil || l.Attrs().Flags&unix.IFF_UP == 0 {
		return false // reported as a lost tunnel, and the rules still say "unreachable"
	}
	fixed := *want
	rules := ourRules(policy.ActiveLAN(want.lan, time.Now()), want.ipv6)
	keys := make([]string, 0, len(rules))
	for _, r := range rules {
		keys = append(keys, ruleKey(*r))
	}
	live, err := liveRules()
	if err != nil {
		return false
	}
	have := make([]string, 0, len(live))
	for _, r := range live {
		have = append(have, ruleKey(r))
	}
	if entryMarks(keys) != entryMarks(have) {
		if fixed.rules, err = setRules(rules); err != nil {
			return false
		}
		repaired = true
	}
	if now, _, _, err := routesByKind(); err == nil && now != want.routes {
		if setRoutes(l.Attrs().Index, want.allowed, want.ipv6, want.peerRoutes) != nil {
			return repaired
		}
		if fixed.routes, _, _, err = routesByKind(); err != nil {
			return repaired
		}
		repaired = repaired || fixed.routes == want.routes
	}
	a.wantRouting(&fixed)
	return repaired
}

// setInside gives the networks that the guard leaves open their routes, once
// there are routes at all.
func (a *Adapter) setInside() error {
	a.stateMu.Lock()
	want, nets := a.state.routing, a.state.opts.Inside
	a.stateMu.Unlock()
	if want == nil {
		return nil
	}
	return setInside(nets, want.ipv6)
}

// followInside keeps guard and routes in step with the networks of containers
// and virtual machines. The guard comes first in both directions: a link that
// has just got a real card is closed before anything else happens, and one that
// is new only gets traffic that is already allowed.
func (a *Adapter) followInside() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stateMu.Lock()
	plan, opts := a.state.plan, a.state.opts
	a.stateMu.Unlock()
	if plan == nil {
		return
	}
	before := opts.Inside
	if opts.Inside = a.insideNow(notInside(*plan, opts.Endpoints)); !sameInside(before, opts.Inside) {
		now := time.Now()
		live, err := applyGuard(policy.BuildGuard(*plan, now, opts.Endpoints...), opts, now)
		if err != nil {
			return // the next message or the closing timer tries again
		}
		_ = noteGuard(a.o.RunDir, live)
		a.rememberGuard(plan, opts, live)
		closed := func(n insideNet) bool {
			return !slices.ContainsFunc(opts.Inside, func(m insideNet) bool { return m.index == n.index })
		}
		if slices.ContainsFunc(before, closed) {
			_ = dropWaiting()
		}
	}
	_ = a.setInside()
}

func (a *Adapter) tunnelWanted() bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.state.tunnel
}

func (a *Adapter) rememberGuard(p *platform.Plan, o guardOptions, g liveGuard) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if p != nil {
		c := *p
		if c.Tunnel != nil { // the guard needs no keys, so none are kept here
			t := *c.Tunnel
			t.PrivateKey, t.PresharedKey = nil, nil
			c.Tunnel = &t
		}
		p = &c
	}
	a.state.plan, a.state.opts = p, o
	a.state.guard, a.state.leases = noted{Digest: g.Digest, Epoch: g.Epoch}, g.Leases
}

var bootGuard = platform.Resource{ID: resBoot, Kind: "file", Previous: "absent", Written: "armed"}

func (a *Adapter) armed() bool { return fileExists(filepath.Join(a.o.StateDir, armedFile)) }

// setBootGuard decides whether the next start of the computer is blocked too.
// setGuard has recorded the change together with its own.
func (a *Adapter) setBootGuard(strict bool, rec platform.Recorder) error {
	path := filepath.Join(a.o.StateDir, armedFile)
	switch {
	case strict:
		if !a.armed() {
			if err := local.WriteFile(path, []byte("1\n")); err != nil {
				return err
			}
		}
		return rec.Observed(bootGuard)
	case a.armed():
		if err := local.RemoveFile(path); err != nil {
			return err
		}
		return rec.Released(resBoot)
	}
	return nil
}

// Activate creates the tunnel, its routes and its resolver.
func (a *Adapter) Activate(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	rec = orNoJournal(rec)
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, c := a.factsNow(ctx, false)
	if p.DNS.Manage && len(c.MissingDNS) > 0 {
		return c.lacks(c.MissingDNS)
	}
	if err := checkAccount(p, c); err != nil {
		return err
	}
	if p.Tunnel == nil {
		return fail(a.activateDNSOnly(ctx, p, f, c, rec))
	}
	return fail(a.activateTunnel(ctx, p, f, c, rec))
}

func (a *Adapter) activateDNSOnly(ctx context.Context, p platform.Plan, f Facts, c Choice, rec platform.Recorder) error {
	if err := a.dropTunnel(ctx, rec); err != nil {
		return err
	}
	if !p.DNS.Manage {
		return a.dropLink(ctx, dnsLink, resDNSOwn, rec)
	}
	res := platform.Resource{ID: resDNSOwn, Kind: "dns", Written: digest(p.DNS.Servers)}
	if err := rec.Intend(res); err != nil {
		return err
	}
	useNM := c.DNS == ManagerNM
	if useNM {
		var err error
		if useNM, err = a.nmLink(ctx, dnsLink, &netlink.Dummy{}, nmSettings(p, 0, false), f); err != nil {
			return err
		}
	}
	if !useNM {
		l, err := ensureDNSLink()
		if err != nil {
			return err
		}
		if err := a.setResolved(ctx, l.Attrs().Index, p.DNS.Servers); err != nil {
			return err
		}
	}
	if err := a.waitDNS(ctx, dnsLink, p.DNS.Servers); err != nil {
		return err
	}
	return rec.Observed(res)
}

func (a *Adapter) activateTunnel(ctx context.Context, p platform.Plan, f Facts, c Choice, rec platform.Recorder) error {
	t := p.Tunnel
	if err := a.dropLink(ctx, dnsLink, resDNSOwn, rec); err != nil {
		return err
	}
	link := platform.Resource{ID: resLink, Kind: "interface"}
	routes := platform.Resource{ID: resRoutes, Kind: "route"}
	rules := platform.Resource{ID: resRules, Kind: "rule"}
	dns := platform.Resource{ID: resDNS, Kind: "dns"}
	planned := []platform.Resource{link, routes, rules}
	if p.DNS.Manage {
		planned = append(planned, dns)
	}
	replies, mark := markedReplies(f)
	if mark {
		planned = append(planned, replies)
	}
	// Everything at once, because every entry waits for the disk. After a crash
	// the ones that were never reached are looked for and not found. What is
	// written where is only known later, so nothing is claimed about it here.
	if err := local.IntendAll(rec, planned...); err != nil {
		return err
	}
	if mark {
		if err := a.allowMarkedReplies(replies, rec); err != nil {
			return err
		}
	}
	before, _ := a.peer()

	waitSource(ctx, t.Endpoint.Addr())
	up := findUplink()
	outer := up.mtu
	if _, m, err := routeTo(t.Endpoint.Addr(), transportMark, 0); err == nil && m > 0 {
		outer = m
	}
	// A plan without managed DNS leaves NetworkManager nothing to do that the
	// kernel cannot do directly.
	useNM := c.Link == ManagerNM && p.DNS.Manage
	if useNM {
		mtu := t.MTU
		if mtu == 0 {
			mtu = tunnelMTU(outer, f.IPv6)
		}
		if err := a.useKey(t); err != nil {
			return err
		}
		var err error
		if useNM, err = a.nmLink(ctx, tunnelLink, &netlink.Wireguard{}, nmSettings(p, mtu, f.IPv6), f); err != nil {
			return err
		}
		if useNM {
			if err := a.dropOthers(t); err != nil {
				return err
			}
		}
	}
	if !useNM {
		if _, err := a.ensureTunnelLink(t, outer, f.IPv6); err != nil {
			return err
		}
	}
	l, err := netlink.LinkByName(tunnelLink)
	if err != nil {
		return err
	}
	idx := l.Attrs().Index
	link.Written = writtenLink(idx)
	if err := rec.Observed(link); err != nil {
		return err
	}
	a.wantTunnel(true)
	// The first packet starts the handshake while the rest is still set up.
	kick(idx, t.Addresses)

	if err := setRoutes(idx, t.AllowedIPs, f.IPv6, !useNM); err != nil {
		return err
	}
	now, _, _, err := routesByKind()
	if err != nil {
		return err
	}
	routes.Written = now + insideMark // those may come later
	if err := rec.Observed(routes); err != nil {
		return err
	}

	if rules.Written, err = setRules(ourRules(policy.ActiveLAN(p.LAN, time.Now()), f.IPv6)); err != nil {
		return err
	}
	if err := rec.Observed(rules); err != nil {
		return err
	}
	a.wantRouting(&routing{allowed: t.AllowedIPs, lan: p.LAN, ipv6: f.IPv6, peerRoutes: !useNM, routes: now, rules: rules.Written})
	_ = a.setInside()

	if p.DNS.Manage {
		if !useNM {
			if err := a.setResolved(ctx, idx, p.DNS.Servers); err != nil {
				return err
			}
		}
		if err := a.waitDNS(ctx, tunnelLink, p.DNS.Servers); err != nil {
			return err
		}
		dns.Written = digest(p.DNS.Servers)
		if err := rec.Observed(dns); err != nil {
			return err
		}
	}
	// The old exit was only kept for the switch.
	if before.endpoint.IsValid() && before.endpoint != t.Endpoint {
		return a.setGuard(ctx, p, f, rec)
	}
	return nil
}

// nmLink lets NetworkManager run one of our links. The link is made here first,
// so it carries our mark from the start and a crash can never leave one behind
// that looks like somebody else's.
//
// NetworkManager may be configured to leave such links alone. That is respected:
// the profile goes away and the adapter runs the link itself, so there is still
// exactly one manager.
func (a *Adapter) nmLink(ctx context.Context, name string, kind netlink.Link, s settings, f Facts) (bool, error) {
	l, err := ownLink(name)
	if err != nil {
		return false, err
	}
	if l != nil && !a.nmOwns(ctx, name) {
		if a.nmRefuses(ctx) {
			return false, nil
		}
		if err := netlink.LinkDel(l); err != nil {
			return false, err
		}
		l = nil
	}
	if l == nil {
		if a.nmRefuses(ctx) {
			return false, nil
		}
		if _, err := addLink(name, kind); err != nil {
			return false, err
		}
	}
	err = a.nmActivate(ctx, name, s)
	if err == nil || ctx.Err() != nil {
		return err == nil, err
	}
	if err := a.nmRemove(ctx, name); err != nil {
		return false, err
	}
	if !f.Resolved || f.ResolvConf != ResolvConfResolved {
		return false, missing([]string{"networkmanager-managed-link"})
	}
	a.nmRefused(ctx)
	return false, nil
}

// nmRefuses remembers a refusal for as long as the same NetworkManager runs, so
// that reconnecting does not try again every time.
func (a *Adapter) nmRefuses(ctx context.Context) bool {
	a.stateMu.Lock()
	refused := a.state.refused
	a.stateMu.Unlock()
	return refused != "" && refused == a.nmProcess(ctx)
}

func (a *Adapter) nmRefused(ctx context.Context) {
	owner := a.nmProcess(ctx)
	a.stateMu.Lock()
	a.state.refused = owner
	a.stateMu.Unlock()
}

// waitDNS returns once the resolver really uses the servers. A network manager
// hands them over in the background.
func (a *Adapter) waitDNS(ctx context.Context, name string, want []netip.Addr) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		l, err := ownLink(name)
		if err != nil || l == nil {
			return errors.Join(err, ctx.Err())
		}
		have, only, err := a.dnsServers(ctx, l)
		if err == nil && only && !slices.ContainsFunc(want, func(s netip.Addr) bool { return !slices.Contains(have, s) }) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil // Verify reports what is missing
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func writtenLink(index int) string { return "link:" + strconv.Itoa(index) }

func (a *Adapter) dropLink(ctx context.Context, name, res string, rec platform.Recorder) error {
	l, err := ownLink(name)
	if err != nil || l == nil {
		return err
	}
	if err := a.removeLink(ctx, name); err != nil {
		return err
	}
	return rec.Released(res)
}

func (a *Adapter) removeLink(ctx context.Context, name string) error {
	if name == tunnelLink {
		a.wantTunnel(false)
		a.wantRouting(nil)
	}
	if err := a.nmRemove(ctx, name); err != nil {
		return err
	}
	// NetworkManager takes the link down in the background.
	for range 100 {
		l, err := netlink.LinkByName(name)
		if err != nil {
			break
		}
		if !isOurs(l) {
			return errForeignLink
		}
		if !a.nmOwns(ctx, name) {
			a.revertResolved(ctx, l.Attrs().Index)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	err := deleteLink(name)
	if errors.Is(err, unix.ENODEV) {
		return nil
	}
	return err
}

// dropTunnel also cleans up after a link that somebody else already removed.
// Its routes and rules would otherwise keep answering "unreachable".
func (a *Adapter) dropTunnel(ctx context.Context, rec platform.Recorder) error {
	l, err := ownLink(tunnelLink)
	if err != nil {
		return err
	}
	if l == nil {
		_, rules, err := rulesNow()
		if err != nil {
			return err
		}
		_, routes, err := routesNow()
		if err != nil {
			return err
		}
		if rules+routes == 0 {
			// The last attempt may have recorded more than it got to.
			return errors.Join(rec.Released(resLink), rec.Released(resRoutes), rec.Released(resRules), rec.Released(resDNS))
		}
	}
	a.wantRouting(nil)
	if err := removeRules(); err != nil {
		return err
	}
	if err := rec.Released(resRules); err != nil {
		return err
	}
	if err := a.removeLink(ctx, tunnelLink); err != nil {
		return err
	}
	for _, id := range []string{resLink, resDNS} {
		if err := rec.Released(id); err != nil {
			return err
		}
	}
	if err := removeRoutes(); err != nil {
		return err
	}
	return rec.Released(resRoutes)
}

// Inspect compares the journal with the system. It changes nothing.
func (a *Adapter) Inspect(ctx context.Context, recorded []platform.Resource) ([]platform.ResourceState, error) {
	out := make([]platform.ResourceState, 0, len(recorded))
	for _, r := range recorded {
		s, err := a.inspect(ctx, r)
		if err != nil {
			return nil, fail(err)
		}
		out = append(out, platform.ResourceState{Resource: r, State: s})
	}
	found, err := a.unrecorded(ctx, recorded)
	return append(out, found...), fail(err)
}

// unrecorded finds what carries our mark although nobody recorded it. After a
// lost or damaged journal that is everything, and it can still be undone.
func (a *Adapter) unrecorded(ctx context.Context, recorded []platform.Resource) ([]platform.ResourceState, error) {
	var out []platform.ResourceState
	for _, id := range restoreOrder {
		if slices.ContainsFunc(recorded, func(r platform.Resource) bool { return r.ID == id }) {
			continue
		}
		r := platform.Resource{ID: id, Kind: resourceKinds[id]}
		s, err := a.inspect(ctx, r)
		if err != nil {
			return out, err
		}
		if s != gone {
			out = append(out, platform.ResourceState{Resource: r, State: s})
		}
	}
	return out, nil
}

const (
	owned   = "owned"
	changed = "changed-by-other"
	gone    = "missing"
)

func (a *Adapter) inspect(ctx context.Context, r platform.Resource) (string, error) {
	compare := func(now string, count int, err error) (string, error) {
		switch {
		case err != nil:
			return "", err
		case count == 0:
			return gone, nil
		case r.Written == "" || r.Written == now:
			return owned, nil
		}
		return changed, nil
	}
	switch r.ID {
	case resGuard:
		live, err := readGuard()
		if err != nil {
			return "", err
		}
		switch {
		case !live.Exists:
			return gone, nil
		case !live.Ours:
			return changed, nil
		}
		// Without a record, the note next to the guard says what it looked like.
		note := readNoted(a.o.RunDir).Digest
		if live.Digest == note || sameGuard(r.Written, live) || r.Written == "" && note == "" {
			return owned, nil
		}
		return changed, nil
	case resBoot:
		if a.armed() {
			return owned, nil
		}
		return gone, nil
	case resSysctl:
		// The earlier value is noted before the setting changes. While the note
		// is there, something is left to tidy up. Undoing only touches a setting
		// that still has our value, so nobody else's change can be lost.
		if fileExists(filepath.Join(a.o.RunDir, sysctlFile)) {
			return owned, nil
		}
		return gone, nil
	case resLink, resDNS, resDNSOwn:
		name := tunnelLink
		if r.ID == resDNSOwn {
			name = dnsLink
		}
		l, err := ownLink(name)
		switch {
		case errors.Is(err, errForeignLink):
			return changed, nil
		case err != nil:
			return "", err
		case l == nil:
			return gone, nil
		case r.ID == resLink && r.Written != "" && r.Written != writtenLink(l.Attrs().Index):
			return changed, nil
		case r.ID == resLink:
			return owned, nil
		}
		servers, _, err := a.dnsServers(ctx, l)
		if err != nil {
			return "", err
		}
		if len(servers) == 0 {
			return gone, nil
		}
		return compare(digest(servers), 1, nil)
	case resRoutes, resRules:
		list := routesNow
		if r.ID == resRules {
			list = rulesNow
		}
		now, count, err := list()
		if err == nil && count > 0 && sameOrFewer(now, r.Written) {
			return owned, nil
		}
		return compare(now, count, err)
	}
	return changed, nil // a kind this version does not know cannot be judged
}

func sameGuard(written string, live liveGuard) bool {
	f := strings.SplitN(written, ":", 3)
	if len(f) != 3 || f[0] != "nft" || f[1] != live.Digest {
		return false
	}
	allowed := map[string]bool{}
	for _, l := range strings.Split(f[2], ",") {
		allowed[l] = true
	}
	for _, l := range live.Leases { // fewer is fine, they end on their own
		if !allowed[l] {
			return false
		}
	}
	return true
}

var resourceKinds = map[string]string{resGuard: "firewall", resBoot: "file", resSysctl: "file", resLink: "interface",
	resRoutes: "route", resRules: "rule", resDNS: "dns", resDNSOwn: "dns"}

// restoreOrder takes the protection away last.
var restoreOrder = []string{resDNSOwn, resDNS, resRules, resLink, resRoutes, resSysctl, resBoot, resGuard}

// Restore undoes the given resources.
func (a *Adapter) Restore(ctx context.Context, rs []platform.Resource, override bool, rec platform.Recorder) ([]platform.ResourceState, error) {
	rec = orNoJournal(rec)
	a.mu.Lock()
	defer a.mu.Unlock()
	byID := map[string]platform.Resource{}
	for _, r := range rs {
		byID[r.ID] = r
	}
	var out []platform.ResourceState
	for _, id := range restoreOrder {
		r, ok := byID[id]
		if !ok {
			continue
		}
		delete(byID, id)
		s, err := a.inspect(ctx, r)
		if err != nil {
			return out, fail(err)
		}
		if s == changed && !override {
			out = append(out, platform.ResourceState{Resource: r, State: s})
			continue
		}
		if s != gone {
			if err := a.undo(ctx, r); err != nil {
				if errors.Is(err, errForeignTable) || errors.Is(err, errForeignLink) {
					// Not ours at all: override never reaches this far.
					out = append(out, platform.ResourceState{Resource: r, State: changed})
					continue
				}
				return out, fail(err)
			}
		}
		if err := rec.Released(id); err != nil {
			return out, fail(err)
		}
		out = append(out, platform.ResourceState{Resource: r, State: gone})
	}
	// A resource this version does not know cannot be undone, and says so.
	for _, r := range rs {
		if _, left := byID[r.ID]; left {
			out = append(out, platform.ResourceState{Resource: r, State: changed})
		}
	}
	return out, nil
}

func (a *Adapter) undo(ctx context.Context, r platform.Resource) error {
	switch r.ID {
	case resGuard:
		a.rememberGuard(nil, guardOptions{}, liveGuard{})
		if err := removeGuard(); err != nil {
			return err
		}
		return local.RemoveFile(filepath.Join(a.o.RunDir, digestFile))
	case resBoot:
		return local.RemoveFile(filepath.Join(a.o.StateDir, armedFile))
	case resSysctl:
		return a.restoreMarkedReplies()
	case resLink, resDNS:
		// The resolver setting belongs to the link and ends with it.
		if l, err := ownLink(tunnelLink); err != nil || l == nil {
			return err
		}
		if r.ID == resDNS && !a.nmOwns(ctx, tunnelLink) {
			if l, err := netlink.LinkByName(tunnelLink); err == nil {
				a.revertResolved(ctx, l.Attrs().Index)
			}
			return nil
		}
		return a.removeLink(ctx, tunnelLink)
	case resDNSOwn:
		return a.removeLink(ctx, dnsLink)
	case resRoutes:
		a.wantRouting(nil)
		return removeRoutes()
	case resRules:
		a.wantRouting(nil)
		return removeRules()
	}
	return nil
}

// RemoveOwned removes everything that carries our mark, with or without a
// journal, and needs neither a network nor name lookups. What another program
// put there stays, and the error RESTORE_CONFLICT names it.
//
// The key behind the network identities stays too. Without it the networks a
// person trusts would no longer be recognised.
func (a *Adapter) RemoveOwned(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rememberGuard(nil, guardOptions{}, liveGuard{})
	a.wantRouting(nil)
	var errs []error
	var foreign []string
	note := func(id string, err error) {
		switch {
		case errors.Is(err, errForeignLink), errors.Is(err, errForeignTable), errors.Is(err, errForeignRoutes):
			foreign = append(foreign, id)
		case err != nil:
			errs = append(errs, err)
		}
	}
	// First of all: if the power fails halfway, the next start must not block a
	// computer that was just being recovered.
	note(resBoot, local.RemoveFile(filepath.Join(a.o.StateDir, armedFile)))
	for _, name := range []string{dnsLink, tunnelLink} {
		id := resLink
		if name == dnsLink {
			id = resDNSOwn
		}
		l, err := ownLink(name)
		switch {
		case err != nil:
			note(id, err)
		case l != nil:
			note(id, a.removeLink(ctx, name))
		default:
			note(id, a.nmRemove(ctx, name)) // a profile without its link
		}
	}
	note(resRules, removeRules())
	note(resRoutes, removeRoutes())
	note(resRoutes, checkTableIsFree(0))
	note(resSysctl, a.restoreMarkedReplies())
	note(resGuard, clearGuard())
	note(resGuard, local.RemoveFile(filepath.Join(a.o.RunDir, digestFile)))
	if len(errs) == 0 && len(foreign) > 0 {
		return &agentapi.Error{Code: "RESTORE_CONFLICT", Params: map[string]any{"resources": foreign}}
	}
	return fail(errors.Join(errs...))
}

// ReadCounters implements agentapi.CounterSource.
func (a *Adapter) ReadCounters(context.Context) (agentapi.Counters, error) {
	c := agentapi.Counters{At: mono()}
	index := 0
	up := false
	if l, err := ownLink(tunnelLink); err == nil && l != nil {
		index = l.Attrs().Index
		up = l.Attrs().Flags&unix.IFF_UP != 0
		if s, err := a.peer(); err == nil {
			c.RxBytes, c.TxBytes = &s.rx, &s.tx
			if !s.handshake.IsZero() {
				age := max(time.Since(s.handshake), 0)
				c.HandshakeAge = &age
			}
		}
	}
	c.InterfaceUp = &up
	g, d, epoch, err := readDrops()
	if err == nil && epoch != "" {
		a.stateMu.Lock()
		own := a.state.probes
		a.stateMu.Unlock()
		total := g + d
		total -= min(own, total)
		c.FirewallDrops = &total
	}
	c.SessionID = digest(bootID(), index, epoch, a.instance)
	return c, nil
}

func mono() time.Duration {
	var ts unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts)
	return time.Duration(ts.Nano())
}

func mac(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return hex.EncodeToString(b)
}
