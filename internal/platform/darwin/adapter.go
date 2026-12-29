package darwin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/policy"
)

// DefaultStateDir holds the PF reference and the note about the guard.
const DefaultStateDir = "/Library/Application Support/Cave VPN/guard"

const (
	pfctl    = "/sbin/pfctl"
	ifconfig = "/sbin/ifconfig"
	routeCmd = "/sbin/route"
	scutil   = "/usr/sbin/scutil"
	netstat  = "/usr/sbin/netstat"
)

// Reason codes of findings. The app turns them into text.
const (
	reasonMissing        = "MISSING_REQUIREMENT"
	reasonNotApplicable  = "NOT_APPLICABLE"
	reasonLinkDown       = "TUNNEL_DOWN"
	reasonLinkChanged    = "TUNNEL_CHANGED"
	reasonNoHandshake    = "NO_HANDSHAKE"
	reasonBypassRoute    = "BYPASS_ROUTE"
	reasonRouteMissing   = "ROUTE_MISSING"
	reasonDNSNotManaged  = "DNS_NOT_MANAGED"
	reasonDNSUnavailable = "DNS_UNAVAILABLE"
	reasonGuardMissing   = "GUARD_MISSING"
	reasonGuardChanged   = "GUARD_CHANGED"
	reasonGuardIneffect  = "GUARD_INEFFECTIVE"
	reasonNotObserved    = "FLOW_NOT_OBSERVED"
	reasonNoAnswer       = "FAMILY_NOT_ANSWERED"
	reasonFamilyBlocked  = "FAMILY_BLOCKED"
	reasonOldWays        = "OLDER_CONNECTIONS_AROUND"
	reasonNameless       = "NAME_SERVICE_SILENT"

	// macOS starts its network without waiting for a service, so the time between
	// the start of the computer and the start of the agent stays open.
	missingBoot = "guard-before-network"
)

const (
	resGuard = "pf-anchor-000.cavevpn"
	resLink  = "link-" + tunnelLink
	resDNS   = "dns-service-cavevpn"

	owned   = "owned"
	changed = "changed-by-other"
	gone    = "missing"
)

// restoreOrder takes the protection away last.
var restoreOrder = []string{resDNS, resLink, resGuard}

var kinds = map[string]string{resGuard: "firewall", resLink: "interface", resDNS: "dns"}

var (
	errForeignLink  = errors.New("a link with our name belongs to something else")
	errForeignRoute = errors.New("another program routes the same addresses")
)

// uplink is the network card that reaches the exit.
type uplink struct {
	index, mtu int
	name       string
	gateway    netip.Addr
}

// host is everything the adapter does to the computer. The real one is in
// host_darwin.go; tests use one that only remembers.
type host interface {
	// run returns the standard output of a system tool.
	run(ctx context.Context, stdin, tool string, args ...string) (string, error)
	openTunnel(mtu int) (wire, error)
	linkExists(name string) bool
	card(name string) (uplink, error)
	cardUp(index int) bool
	nets() []policy.LocalNet
	account(name string) (uint32, bool)
	admin() bool
	// probe tries to send one packet past the tunnel.
	probe(card int, v6 bool) error
	ask(ctx context.Context, server netip.Addr) bool

	// Sources of events. The channels close when ctx ends.
	routeChanges(ctx context.Context) (<-chan struct{}, error)
	powerChanges(ctx context.Context) <-chan struct{}
	wakeTime() int64     // changes with every resume
	consoleUser() uint32 // who sits in front of the screen
}

// Options are the places the adapter uses. Empty fields get their defaults.
type Options struct{ StateDir string }

// Adapter implements platform.Adapter for macOS.
type Adapter struct {
	dir string
	sys host

	mu     sync.Mutex // one change at a time
	tunnel wire

	patience patience

	stateMu  sync.Mutex
	plan     *platform.Plan
	old      []netip.AddrPort  // exits before this one that the guard still lets the tunnel reach
	drops    map[string]uint64 // counted before the last reload of the rules
	stopped  uint64            // what the guard had stopped in all, when somebody last looked
	looked   time.Time         // when that was, or zero if the number is old
	noted    string            // the digest of the rules this run has loaded
	repairs  repairs           // mu holds it
	expiry   *time.Timer
	card     int
	wanted   bool
	around   bool // connections from before our anchor still go around PF
	nameless bool // the name service has not answered since it was started again
	checks   map[string]platform.Finding
	instance string
}

// started gives counters a clock that never jumps.
var started = time.Now()

var _ platform.Adapter = (*Adapter)(nil)

func newAdapter(o Options, h host) *Adapter {
	if o.StateDir == "" {
		o.StateDir = DefaultStateDir
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return &Adapter{dir: o.StateDir, sys: h, patience: usualPatience, drops: map[string]uint64{}, instance: hex.EncodeToString(b)}
}

func missing(what ...string) error {
	return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": what}}
}

func fail(err error) error {
	var ae *agentapi.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, errForeignLink), errors.Is(err, errForeignRoute):
		return &agentapi.Error{Code: "CONFLICT", Cause: err}
	case errors.Is(err, fs.ErrPermission):
		return &agentapi.Error{Code: "PERMISSION_DENIED", Cause: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &agentapi.Error{Code: "TIMEOUT", Retryable: true, Cause: err}
	}
	return &agentapi.Error{Code: "INTERNAL", Cause: err}
}

// facts are the requirements that this Mac does not meet.
func (a *Adapter) facts(ctx context.Context) (tunnel, account []string) {
	if !a.sys.admin() {
		return []string{"administrator-rights"}, nil
	}
	rules, err := a.sys.run(ctx, "", pfctl, "-s", "rules")
	if err != nil {
		tunnel = append(tunnel, "packet-filter")
	} else if mainEvaluates(rules) != nil {
		tunnel = append(tunnel, "pf-anchor-com.apple")
	}
	if _, ok := a.sys.account(DNSAccount); !ok {
		account = []string{DNSAccount + "-account"}
	}
	return tunnel, account
}

// Capabilities names what this Mac can do and what exactly is missing.
func (a *Adapter) Capabilities(ctx context.Context) contracts.Capabilities {
	tunnel, account := a.facts(ctx)
	up := a.running() != nil
	guarded := a.listing(ctx) != ""
	hold := append(slices.Clone(tunnel), account...)
	if len(tunnel) == 0 {
		hold = append(hold, a.openLoopback(ctx)...)
	}
	return contracts.Capabilities{SchemaVersion: 1, Platform: "macos-" + arch(), Items: []contracts.CapabilitiesItemsItem{
		a.capability("wireguard", tunnel, up, "tunnel"),
		noting(a.capability("firewall-guard", tunnel, guarded, "block"), a.stillAround(ctx), reasonOldWays),
		a.capability("hold-until-verified", hold, guarded, "block"),
		a.capability("strict-killswitch", append(slices.Clone(tunnel), missingBoot), false, ""),
		noting(a.capability("dns", tunnel, up, "dns"), a.stillNameless(ctx), reasonNameless),
		a.capability("local-filters", append(slices.Clone(tunnel), account...), a.dnsPresent(ctx), "dns"),
		a.capability("ipv4-egress", tunnel, up, "egressV4"),
		a.capability("ipv6-egress", tunnel, up, "egressV6"),
		a.capability("lan-exceptions", tunnel, guarded, ""),
		a.capability("traffic-counters", tunnel, up, ""),
	}}
}

func arch() string {
	if runtime.GOARCH == "amd64" {
		return "x64"
	}
	return runtime.GOARCH
}

// noting adds what is wrong with a thing that is there, also while nothing is connected
// and nobody checks it.
func noting(it contracts.CapabilitiesItemsItem, wrong bool, reason string) contracts.CapabilitiesItemsItem {
	if wrong && it.ReasonCode == nil {
		it.ReasonCode, it.Verified = &reason, false
	}
	return it
}

func (a *Adapter) capability(name string, miss []string, configured bool, check string) contracts.CapabilitiesItemsItem {
	it := contracts.CapabilitiesItemsItem{Name: name, Supported: len(miss) == 0, Configured: configured, Requirements: miss}
	if len(miss) > 0 {
		r := reasonMissing
		it.ReasonCode = &r
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if fd, ok := a.checks[check]; ok && configured {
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

func (a *Adapter) check(ctx context.Context, p platform.Plan) error {
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return err
	}
	tunnel, account := a.facts(ctx)
	local := p.DNS.Manage && slices.ContainsFunc(p.DNS.Servers, netip.Addr.IsLoopback)
	switch {
	case len(tunnel) > 0:
		return missing(tunnel...)
	case p.Strict:
		return missing(missingBoot)
	case (p.Hold || local) && len(account) > 0:
		return missing(account...)
	}
	if p.Hold && local {
		if miss := a.openLoopback(ctx); len(miss) > 0 {
			return missing(miss...)
		}
	}
	return nil
}

// openLoopback says what is missing when PF does not look at loopback, because
// the person's own rules skip it. Then nothing could keep applications away from
// the resolver of this Mac.
func (a *Adapter) openLoopback(ctx context.Context) []string {
	if out, err := a.sys.run(ctx, "", pfctl, "-v", "-s", "Interfaces"); err != nil || skipsLoopback.MatchString(out) {
		return []string{"pf-on-loopback"}
	}
	return nil
}

// Prepare decides whether the plan can work here. It changes nothing.
func (a *Adapter) Prepare(ctx context.Context, p platform.Plan, _ platform.Recorder) error {
	if err := a.check(ctx, p); err != nil {
		return err
	}
	if p.Tunnel == nil {
		return nil
	}
	if a.running() == nil && a.sys.linkExists(tunnelLink) {
		return fail(errForeignLink)
	}
	if err := policy.CheckOverlap(p, a.sys.nets()); err != nil {
		return err
	}
	if _, err := a.uplinkFor(ctx, p.Tunnel.Endpoint.Addr()); err != nil {
		fam := "ipv4-route-to-exit"
		if p.Tunnel.Endpoint.Addr().Is6() {
			fam = "ipv6-route-to-exit"
		}
		return missing(fam)
	}
	return nil
}

// uplinkFor finds the card that reaches an address without the tunnel.
func (a *Adapter) uplinkFor(ctx context.Context, to netip.Addr) (uplink, error) {
	fam := "-inet"
	if to.Is6() {
		fam = "-inet6"
	}
	// The default route stays in the table under the two halves of the tunnel.
	for _, dst := range []string{to.String(), "default"} {
		if dst != "default" && to.IsUnspecified() {
			continue
		}
		out, err := a.sys.run(ctx, "", routeCmd, "-n", "get", fam, dst)
		if err != nil {
			continue
		}
		if r := parseRoute(out); r.link != "" && r.link != tunnelLink {
			u, err := a.sys.card(r.link)
			u.gateway = r.gateway
			return u, err
		}
	}
	return uplink{}, errors.New("no way to the exit")
}

func (a *Adapter) linkFor(ctx context.Context, to netip.Addr) string {
	fam := "-inet"
	if to.Is6() {
		fam = "-inet6"
	}
	out, err := a.sys.run(ctx, "", routeCmd, "-n", "get", fam, to.String())
	if err != nil {
		return ""
	}
	return parseRoute(out).link
}

func orNoJournal(r platform.Recorder) platform.Recorder {
	if r == nil {
		return noJournal{}
	}
	return r
}

type noJournal struct{}

func (noJournal) Intend(platform.Resource) error   { return nil }
func (noJournal) Observed(platform.Resource) error { return nil }
func (noJournal) Released(string) error            { return nil }

// Guard loads the rules before anything else changes.
func (a *Adapter) Guard(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	if err := a.check(ctx, p); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var old []netip.AddrPort
	if w := a.running(); w != nil && p.Tunnel != nil {
		if s, err := w.stats(); err == nil && s.endpoint != p.Tunnel.Endpoint && a.lets(s.endpoint) {
			old = append(old, s.endpoint) // the old tunnel works until the new one takes over
		}
	}
	if err := a.setGuard(ctx, p, orNoJournal(rec), old...); err != nil {
		return fail(err)
	}
	if w := a.running(); w != nil && p.Hold {
		return fail(w.dropStaged())
	}
	return nil
}

// lets reports whether the guard that this process has set lets the tunnel go to
// an exit. The link alone does not tell whose exit is on it: another program can
// have put its own there, and the guard must not open for that one. After a start
// nothing is known yet, and then the answer is no.
func (a *Adapter) lets(exit netip.AddrPort) bool {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.plan != nil && a.plan.Tunnel != nil && a.plan.Tunnel.Endpoint == exit || slices.Contains(a.old, exit)
}

func (a *Adapter) accounts() map[policy.Account]uint32 {
	m := map[policy.Account]uint32{policy.AccountAgent: 0}
	if uid, ok := a.sys.account(DNSAccount); ok {
		m[policy.AccountDNS] = uid
	}
	return m
}

func (a *Adapter) setGuard(ctx context.Context, p platform.Plan, rec platform.Recorder, old ...netip.AddrPort) error {
	now := time.Now()
	g := policy.BuildGuard(p, now, old...)
	res := platform.Resource{ID: resGuard, Kind: kinds[resGuard]}
	if g.Empty() {
		// First the tunnel, which has no place in such a plan. Without the guard
		// it would be open to the exit until Activate stops it.
		if err := a.stopTunnel(); err != nil {
			return err
		}
		if err := rec.Released(resLink); err != nil {
			return err
		}
		if err := a.clearGuard(ctx); err != nil {
			return err
		}
		return rec.Released(resGuard)
	}
	rules, err := renderPF(g, a.accounts(), now)
	if err != nil {
		return err
	}
	if err := rec.Intend(res); err != nil {
		return err
	}
	if err := a.enable(ctx); err != nil {
		return err
	}
	a.keepCounts(ctx)
	was := a.note()
	a.setNote(loading)
	// PF replaces the content of one anchor in a single step. Without "-a" this
	// command would replace the rules of the person.
	if _, err := a.sys.run(ctx, rules, pfctl, "-a", anchor, "-f", "-"); err != nil {
		if rulesDigest(a.listing(ctx)) == was {
			a.setNote(was) // PF took nothing, and what it has still holds
		}
		return err
	}
	// A state from before the guard would let its connection pass without a look
	// at any rule.
	if out, err := a.sys.run(ctx, "", pfctl, "-s", "states"); err != nil || strings.TrimSpace(out) != "" {
		if _, err := a.sys.run(ctx, "", pfctl, "-F", "states"); err != nil {
			return err
		}
	}
	listing := a.listing(ctx)
	if listing == "" {
		return errAnchor
	}
	res.Written = rulesDigest(listing)
	a.setNote(res.Written)
	a.remember(&p, old, now)
	return rec.Observed(res)
}

// reserve puts our anchor into PF before anything has to be closed.
//
// A program that uses Apple's network library can have a network stack of its own.
// What that sends goes straight to the card, and PF never sees it. macOS gives no
// program such a way any more as soon as PF has an anchor that is not Apple's, and
// an empty one is enough. So our anchor has to be there early. It stops nothing and
// does not switch PF on.
func (a *Adapter) reserve(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Not with listing, which says nothing about an error: the guard of the last run
	// may be in there, and it must stay.
	out, err := a.sys.run(ctx, "", pfctl, "-a", anchor, "-s", "rules")
	if err != nil || strings.TrimSpace(out) != "" {
		a.seeOldWays(ctx)
		return err
	}
	// PF keeps the name until the next start of the computer, so this is the first
	// time only when it is not there.
	names, err := a.sys.run(ctx, "", pfctl, "-v", "-s", "Anchors")
	first := err == nil && !slices.Contains(strings.Fields(names), anchor)
	_, err = a.sys.run(ctx, "", pfctl, "-a", anchor, "-f", "-")
	if err == nil && first {
		a.endOldWays(ctx)
	} else {
		a.seeOldWays(ctx)
	}
	return err
}

const (
	digestFile = "guard"
	tokenFile  = "pf-reference"

	// loading is the note while PF gets new rules. What they look like is known
	// only when PF lists them. This process can end before that, and then the next
	// one would call its own guard somebody else's. It is no digest, so whoever
	// compares sets the guard again.
	loading = "loading"
)

// setNote remembers which rules are loaded. The file is for the next run of the
// agent. A full disk can keep it from being written, and that makes the rules no
// less loaded. No file is better than one that calls them somebody else's.
func (a *Adapter) setNote(digest string) {
	a.stateMu.Lock()
	a.noted = digest
	a.stateMu.Unlock()
	if a.write(digestFile, digest) != nil {
		_ = a.erase(digestFile)
	}
}

func (a *Adapter) note() string {
	a.stateMu.Lock()
	n := a.noted
	a.stateMu.Unlock()
	if n == "" {
		n = a.read(digestFile)
	}
	return n
}

// enable turns PF on and keeps the reference, so that removal does not turn it
// off for somebody else.
func (a *Adapter) enable(ctx context.Context) error {
	if a.held(ctx) {
		if out, err := a.sys.run(ctx, "", pfctl, "-s", "info"); err == nil && strings.Contains(out, "Status: Enabled") {
			return nil
		}
	}
	if err := local.PrivateDir(a.dir); err != nil {
		return err
	}
	// pfctl itself writes the reference into the file, among its messages. If the
	// service had to do that, a kill in between would lose it, and PF would stay on
	// until the next start of the computer.
	_, err := a.sys.run(ctx, "", "/bin/sh", "-c", `umask 077; exec `+pfctl+` -E > "$0" 2>&1`, filepath.Join(a.dir, tokenFile))
	if err == nil && a.token() == "" {
		err = errors.New("PF gave no reference")
	}
	return err
}

func (a *Adapter) token() string { return parseToken(a.read(tokenFile)) }

// held reports whether the reference in the file is still one. A restart of the
// computer ends it, and so does somebody who turns PF off. Then PF depends on
// others, and refuses to take the reference back. When PF does not say, the file
// is believed.
func (a *Adapter) held(ctx context.Context) bool {
	token := a.token()
	if token == "" {
		return false
	}
	out, err := a.sys.run(ctx, "", pfctl, "-s", "References")
	return err != nil || slices.Contains(strings.Fields(out), token)
}

func (a *Adapter) listing(ctx context.Context) string {
	out, err := a.sys.run(ctx, "", pfctl, "-a", anchor, "-s", "rules")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// foreignRules are lines in our anchor that carry somebody else's label or none.
func foreignRules(listing string) []string {
	var out []string
	for l := range strings.SplitSeq(listing, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.Contains(l, `label "`+labelPrefix) && !strings.HasPrefix(l, joinPrefix) {
			out = append(out, l)
		}
	}
	return out
}

var errForeignRules = errors.New("another program put rules into our anchor")

// clearGuard empties our anchor. Rules of another program stay in it and are
// reported.
func (a *Adapter) clearGuard(ctx context.Context) error {
	a.remember(nil, nil, time.Now())
	a.stateMu.Lock()
	a.noted = ""
	a.stateMu.Unlock()
	foreign := foreignRules(a.listing(ctx))
	var err error
	if len(foreign) > 0 {
		_, err = a.sys.run(ctx, strings.Join(foreign, "\n")+"\n", pfctl, "-a", anchor, "-f", "-")
	} else {
		_, err = a.sys.run(ctx, "", pfctl, "-a", anchor, "-F", "rules")
	}
	if err != nil {
		return err
	}
	if a.held(ctx) {
		if _, err := a.sys.run(ctx, "", pfctl, "-X", a.token()); err != nil {
			return err
		}
	}
	if err := errors.Join(a.erase(tokenFile), a.erase(digestFile)); err != nil {
		return err
	}
	if len(foreign) > 0 {
		return errForeignRules
	}
	return nil
}

// remember keeps what is needed to repair the guard and closes exceptions in
// time. PF has no clock of its own.
func (a *Adapter) remember(p *platform.Plan, old []netip.AddrPort, now time.Time) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.expiry != nil {
		a.expiry.Stop()
		a.expiry = nil
	}
	a.plan, a.old = nil, old
	if p == nil {
		return
	}
	c := *p
	if c.Tunnel != nil { // the guard needs no keys, so none are kept here
		t := *c.Tunnel
		t.PrivateKey, t.PresharedKey = nil, nil
		c.Tunnel = &t
	}
	a.plan = &c
	if next := nextExpiry(c, now); !next.IsZero() {
		a.expiry = time.AfterFunc(next.Sub(now), func() { a.repairGuard(context.Background(), true) })
	}
}

// repairGuard loads the rules again when they are not what was written, or
// always with force.
func (a *Adapter) repairGuard(ctx context.Context, force bool) (repaired bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stateMu.Lock()
	p := a.plan
	a.stateMu.Unlock()
	if p == nil {
		return false
	}
	if l := a.listing(ctx); !force && l != "" && rulesDigest(l) == a.note() && !a.disabled(ctx) {
		return false
	}
	// While everything is closed nobody has a connection to lose, and without the
	// guard traffic would leave. A strict profile is not offered on macOS.
	if !force && !p.Hold && !a.repairs.may(time.Now()) {
		return false
	}
	return a.setGuard(ctx, *p, noJournal{}) == nil
}

const (
	repairTries = 3                // times that the guard is set again at once
	repairGap   = 30 * time.Second // after them, doubled every time
	repairRest  = 10 * time.Minute
)

// repairs limits how often the guard is set again when another program keeps
// changing it. Every time ends the connections of all programs. After three
// times it is no mishap any more, and the time in between doubles, up to about an
// hour. A guard that stayed for ten minutes longer than that starts anew. The
// engine does the same, see mayRenew there.
type repairs struct {
	done int
	last time.Time
}

func (r *repairs) may(now time.Time) bool {
	gap := time.Duration(0)
	if more := r.done - repairTries; more >= 0 {
		gap = repairGap << min(more, 7)
	}
	since := now.Sub(r.last)
	if r.done > 0 && since < gap {
		return false
	}
	if since > gap+repairRest {
		r.done = 0
	}
	r.done, r.last = r.done+1, now
	return true
}

// disabled reports whether somebody turned PF off. The rules stay loaded then,
// and nothing asks them.
func (a *Adapter) disabled(ctx context.Context) bool {
	out, err := a.sys.run(ctx, "", pfctl, "-s", "info")
	return err == nil && strings.Contains(out, "Status: Disabled")
}

func (a *Adapter) keepCounts(ctx context.Context) {
	now := a.liveCounts(ctx)
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	for k, v := range now {
		a.drops[k] += v
	}
	a.looked = time.Time{}
}

// countEvery is how old the number of stopped packets may be. The engine reads the
// counters every 3 seconds for the bytes of the tunnel, which cost nothing. This
// number needs a program each time, and starting one wakes the computer about 50 times.
const countEvery = 15 * time.Second

// stoppedPackets says how many packets the guard has stopped, or nil if PF does not say.
func (a *Adapter) stoppedPackets(ctx context.Context) *uint64 {
	before := func() uint64 { return a.drops[policy.CounterGuard] + a.drops[policy.CounterDNS] }
	a.stateMu.Lock()
	n, kept, known := a.stopped, before(), !a.looked.IsZero() && time.Since(a.looked) < countEvery
	a.stateMu.Unlock()
	if known {
		return &n
	}
	live := a.liveCounts(ctx)
	if live == nil {
		return nil
	}
	n = kept + live[policy.CounterGuard] + live[policy.CounterDNS]
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if before() == kept { // otherwise the rules were loaded again in between
		a.stopped, a.looked = n, time.Now()
	}
	return &n
}

func (a *Adapter) liveCounts(ctx context.Context) map[string]uint64 {
	out, err := a.sys.run(ctx, "", pfctl, "-a", anchor, "-s", "labels")
	if err != nil {
		return nil
	}
	return parseLabels(out)
}

func (a *Adapter) running() wire {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.tunnel
}

func (a *Adapter) setRunning(w wire, card int) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.tunnel, a.card, a.wanted = w, card, w != nil
}

// Activate brings the tunnel, its routes and the resolver up.
func (a *Adapter) Activate(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	if err := a.check(ctx, p); err != nil {
		return err
	}
	rec = orNoJournal(rec)
	a.mu.Lock()
	defer a.mu.Unlock()
	return fail(a.activate(ctx, p, rec))
}

func (a *Adapter) activate(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	if p.Tunnel == nil {
		if err := a.stopTunnel(); err != nil {
			return err
		}
		if err := rec.Released(resLink); err != nil {
			return err
		}
		return a.setDNS(ctx, p, rec)
	}
	t := p.Tunnel
	up, err := a.uplinkFor(ctx, t.Endpoint.Addr())
	if err != nil {
		return err
	}
	var before wireStats
	link := platform.Resource{ID: resLink, Kind: kinds[resLink]}
	planned := []platform.Resource{link}
	if p.DNS.Manage {
		planned = append(planned, platform.Resource{ID: resDNS, Kind: kinds[resDNS]})
	}
	if err := local.IntendAll(rec, planned...); err != nil {
		return err
	}
	mtu := t.MTU
	if mtu == 0 {
		mtu = max(up.mtu-80, 1280) // room for IPv6 outside, and IPv6 inside needs 1280
	}
	w := a.running()
	if w == nil {
		if a.sys.linkExists(tunnelLink) {
			return errForeignLink
		}
		if w, err = a.sys.openTunnel(mtu); err != nil {
			return err
		}
		a.setRunning(w, up.index)
	} else {
		before, _ = w.stats()
	}
	for _, args := range addressArgs(t.Addresses, mtu) {
		if _, err := a.sys.run(ctx, "", ifconfig, args...); err != nil {
			return err
		}
	}
	routes := tunnelRoutes(p)
	if out, err := a.sys.run(ctx, "", netstat, "-rn"); err != nil {
		return err
	} else if halfTaken(out, routes) {
		return errForeignRoute
	}
	for _, r := range routes {
		// The exit code says little: "add" also fails when the route is already
		// ours. What counts is where the packets would go.
		_, _ = a.sys.run(ctx, "", routeCmd, routeArgs("add", r)...)
	}
	if out, _ := a.sys.run(ctx, "", netstat, "-rn"); !a.leadIntoTunnel(ctx, routes, out) {
		return errForeignRoute // another VPN uses one of them
	}
	// Last, so that the first answer of the exit finds everything in place.
	if err := w.configure(t, up.index); err != nil {
		return err
	}
	a.setRunning(w, up.index)
	link.Written = tunnelLink
	if err := rec.Observed(link); err != nil {
		return err
	}
	if err := a.setDNS(ctx, p, rec); err != nil {
		return err
	}
	if before.endpoint.IsValid() && before.endpoint != t.Endpoint {
		return a.setGuard(ctx, p, rec) // the old exit was only kept for the switch
	}
	return nil
}

func (a *Adapter) setDNS(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	if !p.DNS.Manage {
		if err := a.clearDNS(ctx); err != nil {
			return err
		}
		return rec.Released(resDNS)
	}
	res := platform.Resource{ID: resDNS, Kind: kinds[resDNS], Written: serversText(p.DNS.Servers)}
	if p.Tunnel == nil { // otherwise it is on record together with the link
		if err := rec.Intend(res); err != nil {
			return err
		}
	}
	var addrs []netip.Prefix
	if p.Tunnel != nil {
		addrs = p.Tunnel.Addresses
	}
	if _, err := a.sys.run(ctx, dnsScript(p.DNS.Servers, addrs), scutil); err != nil {
		return err
	}
	return rec.Observed(res)
}

func serversText(s []netip.Addr) string {
	t := make([]string, len(s))
	for i, x := range s {
		t[i] = x.String()
	}
	return strings.Join(t, ",")
}

func (a *Adapter) dnsEntry(ctx context.Context) ([]netip.Addr, bool) {
	out, err := a.sys.run(ctx, dnsShowScript, scutil)
	if err != nil {
		return nil, false
	}
	return parseEntry(out)
}

func (a *Adapter) dnsPresent(ctx context.Context) bool { _, ok := a.dnsEntry(ctx); return ok }

func (a *Adapter) clearDNS(ctx context.Context) error {
	if !a.dnsPresent(ctx) {
		return nil
	}
	_, err := a.sys.run(ctx, dnsRemoveScript(), scutil)
	return err
}

// linkEnds is how long macOS gets to take a closed link away.
const linkEnds = 3 * time.Second

// stopTunnel closes the link. Its addresses and routes go with it. macOS does
// that a moment later, and until then the link would look like somebody else's
// to the next connection.
func (a *Adapter) stopTunnel() error {
	w := a.running()
	if w == nil {
		return nil
	}
	a.setRunning(nil, 0)
	err := w.close()
	for end := time.Now().Add(linkEnds); a.sys.linkExists(tunnelLink) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	return err
}

// Inspect compares the journal with the system and adds what carries our mark
// without a record. It changes nothing.
func (a *Adapter) Inspect(ctx context.Context, recorded []platform.Resource) ([]platform.ResourceState, error) {
	var out []platform.ResourceState
	for _, r := range recorded {
		out = append(out, platform.ResourceState{Resource: r, State: a.inspect(ctx, r)})
	}
	for _, id := range restoreOrder {
		if slices.ContainsFunc(recorded, func(r platform.Resource) bool { return r.ID == id }) {
			continue
		}
		r := platform.Resource{ID: id, Kind: kinds[id]}
		if s := a.inspect(ctx, r); s != gone {
			out = append(out, platform.ResourceState{Resource: r, State: s})
		}
	}
	return out, nil
}

func (a *Adapter) inspect(ctx context.Context, r platform.Resource) string {
	switch r.ID {
	case resGuard:
		l := a.listing(ctx)
		if l == "" {
			return gone
		}
		now, note := rulesDigest(l), a.note()
		if len(foreignRules(l)) > 0 || note != loading && now != note && now != r.Written && (note != "" || r.Written != "") {
			return changed
		}
		return owned
	case resLink:
		switch {
		case a.running() != nil:
			return owned
		case a.sys.linkExists(tunnelLink):
			return changed // it lives in another process
		}
		return gone
	case resDNS:
		s, ok := a.dnsEntry(ctx)
		switch {
		case !ok:
			return gone
		case r.Written != "" && serversText(s) != r.Written:
			return changed
		}
		return owned
	}
	return changed
}

// Restore undoes the given resources.
func (a *Adapter) Restore(ctx context.Context, rs []platform.Resource, override bool, rec platform.Recorder) ([]platform.ResourceState, error) {
	rec = orNoJournal(rec)
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []platform.ResourceState
	for _, id := range restoreOrder {
		i := slices.IndexFunc(rs, func(r platform.Resource) bool { return r.ID == id })
		if i < 0 {
			continue
		}
		s := a.inspect(ctx, rs[i])
		if s == changed && (!override || id == resLink && a.running() == nil) {
			out = append(out, platform.ResourceState{Resource: rs[i], State: s})
			continue
		}
		// A restart of the computer takes the rules away, and leaves the files.
		if s != gone || id == resGuard && a.token() != "" {
			if err := a.undo(ctx, id); errors.Is(err, errForeignRules) {
				out = append(out, platform.ResourceState{Resource: rs[i], State: changed})
				continue
			} else if err != nil {
				return out, fail(err)
			}
		}
		if err := rec.Released(id); err != nil {
			return out, fail(err)
		}
		out = append(out, platform.ResourceState{Resource: rs[i], State: gone})
	}
	for _, r := range rs {
		if !slices.Contains(restoreOrder, r.ID) {
			out = append(out, platform.ResourceState{Resource: r, State: changed})
		}
	}
	return out, nil
}

func (a *Adapter) undo(ctx context.Context, id string) error {
	switch id {
	case resDNS:
		return a.clearDNS(ctx)
	case resLink:
		return a.stopTunnel()
	}
	return a.clearGuard(ctx)
}

// RemoveOwned removes everything that carries our mark, with or without a
// journal. What another program put there stays, and RESTORE_CONFLICT names it.
func (a *Adapter) RemoveOwned(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var errs []error
	var foreign []string
	for _, id := range restoreOrder {
		if id == resLink && a.running() == nil {
			if a.sys.linkExists(tunnelLink) {
				foreign = append(foreign, id)
			}
			continue
		}
		if err := a.undo(ctx, id); errors.Is(err, errForeignRules) {
			foreign = append(foreign, id)
		} else if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 && len(foreign) > 0 {
		return &agentapi.Error{Code: "RESTORE_CONFLICT", Params: map[string]any{"resources": foreign}}
	}
	return fail(errors.Join(errs...))
}

// ReadCounters implements agentapi.CounterSource.
func (a *Adapter) ReadCounters(ctx context.Context) (agentapi.Counters, error) {
	c := agentapi.Counters{At: time.Since(started)}
	w := a.running()
	up := w != nil
	c.InterfaceUp = &up
	if up {
		if s, err := w.stats(); err == nil {
			c.RxBytes, c.TxBytes = &s.rx, &s.tx
			if !s.handshake.IsZero() {
				age := max(time.Since(s.handshake), 0)
				c.HandshakeAge = &age
			}
		}
	}
	c.FirewallDrops = a.stoppedPackets(ctx)
	index := 0
	if up {
		index = w.index()
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", a.instance, index))
	c.SessionID = hex.EncodeToString(sum[:8])
	return c, nil
}

func (a *Adapter) read(name string) string {
	b, err := os.ReadFile(filepath.Join(a.dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (a *Adapter) write(name, text string) error {
	return local.WriteFile(filepath.Join(a.dir, name), []byte(text+"\n"))
}

func (a *Adapter) erase(name string) error { return local.RemoveFile(filepath.Join(a.dir, name)) }
