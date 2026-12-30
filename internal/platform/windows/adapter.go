package windows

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
	reasonNotConfirmed   = "GUARD_NOT_CONFIRMED"
	reasonNoAnswer       = "FAMILY_NOT_ANSWERED"
	reasonFamilyBlocked  = "FAMILY_BLOCKED"
)

const (
	resGuard = "wfp-filters-cavevpn"
	resBoot  = "wfp-boot-filters-cavevpn"
	resLink  = "link-cavevpn"
	resDNS   = "name-resolution-policy-cavevpn"

	owned   = "owned"
	changed = "changed-by-other"
	gone    = "missing"
)

// restoreOrder takes the protection away last.
var restoreOrder = []string{resDNS, resLink, resBoot, resGuard}

var kinds = map[string]string{resGuard: "firewall", resBoot: "firewall", resLink: "interface", resDNS: "dns"}

var (
	errForeignLink    = errors.New("a link with our name belongs to something else")
	errForeignFilters = errors.New("another program uses our sublayer")
	errBlocked        = errors.New("our filters stopped the packets")
)

// uplink is the network card that reaches the Internet.
type uplink struct {
	index   uint32
	mtu     int
	gateway netip.Addr
}

type wireStats struct {
	own       []byte   // public key of this computer, nil when the driver does not tell it
	peers     [][]byte // public keys of the exits, of which there is one
	endpoint  netip.AddrPort
	rx, tx    uint64
	handshake time.Time
}

// wire is the running tunnel.
type wire interface {
	link() uint64
	configure(t *platform.Tunnel) error
	network(t *platform.Tunnel, mtu int, dns []netip.Addr) error
	dropStaged() error
	stats() (wireStats, error)
	close() error
}

// filterState is what the filtering platform holds with our mark.
type filterState struct {
	ids     []string // running filters
	boot    int      // filters for the next start
	foreign int      // filters of others in our sublayer
}

// host is everything the adapter does to the computer.
type host interface {
	admin() bool
	missing() []string // requirements of the tunnel that are not met
	filters() (filterState, error)
	// setFilters replaces the running filters in one transaction. boot replaces
	// the ones for the next start as well.
	// announce hears the IDs of the running filters before they are set.
	setFilters(run, boot []filter, announce func(ids []string)) error
	clearFilters() error
	clearBoot() error
	openTunnel() (wire, error)
	linkExists() bool
	dns() ([]netip.Addr, bool)
	setDNS([]netip.Addr) error
	clearDNS() error
	uplink(v6 bool) (uplink, error)
	nets() []policy.LocalNet
	routesTo(link uint64, to netip.Addr) bool
	bypass(link uint64) []netip.Prefix
	probe(ctx context.Context, card uint32, v6 bool) error // what stops says
	ask(ctx context.Context, server netip.Addr) bool
	network(u uplink) (kind, name, router string, secured *bool)
	portal(u uplink) *bool // whether a sign-in page waits there, nil when nobody knows
	battery() *bool
	watch(ctx context.Context) (<-chan change, error)
}

type change int

const (
	changeNetwork change = iota
	changeSuspend
	changeResume
	changeUser
	changePower
)

// Options are the places the adapter uses. Empty fields get their defaults.
type Options struct {
	// StateDir holds the note about the guard and the key for network IDs.
	StateDir string
	// Resolver is the path of the resolver program that runs as Local Service
	// next to the agent. The default is unbound.exe beside the agent.
	Resolver string
}

// Adapter implements platform.Adapter for Windows.
type Adapter struct {
	dir string
	sys host

	mu     sync.Mutex // one change at a time
	tunnel wire

	stateMu  sync.Mutex
	plan     *platform.Plan
	old      []netip.AddrPort
	expiry   *time.Timer
	noted    string // the digest of the filters this run has set
	checks   map[string]platform.Finding
	instance string
}

// started gives counters a clock that never jumps.
var started = time.Now()

var _ platform.Adapter = (*Adapter)(nil)

func newAdapter(dir string, h host) *Adapter {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return &Adapter{dir: dir, sys: h, instance: hex.EncodeToString(b)}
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
	case errors.Is(err, errForeignLink), errors.Is(err, errForeignFilters):
		return &agentapi.Error{Code: "CONFLICT", Cause: err}
	case errors.Is(err, fs.ErrPermission):
		return &agentapi.Error{Code: "PERMISSION_DENIED", Cause: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &agentapi.Error{Code: "TIMEOUT", Retryable: true, Cause: err}
	}
	return &agentapi.Error{Code: "INTERNAL", Cause: err}
}

func (a *Adapter) facts() []string {
	if !a.sys.admin() {
		return []string{"administrator-rights"}
	}
	return a.sys.missing()
}

// missingDriver is only needed for a tunnel. Filters without a VPN work without it.
const missingDriver = "signed-wireguard-driver"

func withoutDriver(miss []string) []string {
	return slices.DeleteFunc(slices.Clone(miss), func(s string) bool { return s == missingDriver })
}

// Capabilities names what this computer can do and what exactly is missing.
func (a *Adapter) Capabilities(context.Context) contracts.Capabilities {
	miss := a.facts()
	fw := slices.DeleteFunc(slices.Clone(miss), func(s string) bool { return s != "administrator-rights" })
	up := a.running() != nil
	st, _ := a.sys.filters()
	guarded := len(st.ids) > 0
	_, dns := a.sys.dns()
	counters := a.capability("traffic-counters", miss, up, "")
	return contracts.Capabilities{SchemaVersion: 1, Platform: "windows-" + arch(), Items: []contracts.CapabilitiesItemsItem{
		a.capability("wireguard", miss, up, "tunnel"),
		a.capability("firewall-guard", fw, guarded, "block"),
		a.capability("hold-until-verified", fw, guarded, "block"),
		a.capability("strict-killswitch", fw, st.boot > 0, "block"),
		a.capability("dns", withoutDriver(miss), dns, "dns"),
		a.capability("local-filters", withoutDriver(miss), dns, "dns"),
		a.capability("ipv4-egress", miss, up, "egressV4"),
		a.capability("ipv6-egress", miss, up, "egressV6"),
		a.capability("lan-exceptions", fw, guarded, ""),
		counters,
	}}
}

func arch() string {
	if runtime.GOARCH == "amd64" {
		return "x64"
	}
	return runtime.GOARCH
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

func (a *Adapter) check(p platform.Plan) error {
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return err
	}
	miss := a.facts()
	if p.Tunnel == nil {
		miss = withoutDriver(miss)
	}
	if len(miss) > 0 && (p.Tunnel != nil || p.DNS.Manage || slices.Contains(miss, "administrator-rights")) {
		return missing(miss...)
	}
	return nil
}

// Prepare decides whether the plan can work here. It changes nothing.
func (a *Adapter) Prepare(_ context.Context, p platform.Plan, _ platform.Recorder) error {
	if err := a.check(p); err != nil {
		return err
	}
	if p.Tunnel == nil {
		return nil
	}
	if err := policy.CheckOverlap(p, a.sys.nets()); err != nil {
		return err
	}
	v6 := p.Tunnel.Endpoint.Addr().Is6()
	if _, err := a.sys.uplink(v6); err != nil {
		if v6 {
			return missing("ipv6-route-to-exit")
		}
		return missing("ipv4-route-to-exit")
	}
	return nil
}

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

// Guard loads the filters before anything else changes.
func (a *Adapter) Guard(_ context.Context, p platform.Plan, rec platform.Recorder) error {
	if err := a.check(p); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	var old []netip.AddrPort
	w := a.running()
	if w != nil && p.Tunnel != nil {
		if s, err := w.stats(); err == nil && s.endpoint != p.Tunnel.Endpoint && a.lets(s.endpoint) {
			old = append(old, s.endpoint) // the old tunnel works until the new one takes over
		}
	}
	if err := a.setGuard(p, orNoJournal(rec), old...); err != nil {
		return fail(err)
	}
	if w != nil && p.Hold {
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

const noteFile = "guard"

var writeNote = local.WriteFile // a test lets it fail

func (a *Adapter) setGuard(p platform.Plan, rec platform.Recorder, old ...netip.AddrPort) error {
	now := time.Now()
	g := policy.BuildGuard(p, now, old...)
	guard := platform.Resource{ID: resGuard, Kind: kinds[resGuard]}
	boot := platform.Resource{ID: resBoot, Kind: kinds[resBoot], Written: "strict"}
	if g.Empty() {
		// First the tunnel, which has no place in such a plan. Without the guard
		// it would be open to the exit until Activate removes it.
		if err := a.dropLink(); err != nil {
			return err
		}
		if err := rec.Released(resLink); err != nil {
			return err
		}
		a.remember(nil, nil, now)
		if err := a.sys.clearFilters(); err != nil {
			return err
		}
		if err := a.dropNote(); err != nil {
			return err
		}
		return errors.Join(rec.Released(resBoot), rec.Released(resGuard))
	}
	var link uint64
	if w := a.running(); w != nil {
		link = w.link()
	}
	var stay []filter
	planned := []platform.Resource{guard}
	if p.Strict {
		stay = renderFilters(policy.BootGuard(), 0, bootWeight, now)
		planned = append(planned, boot)
	}
	if err := local.IntendAll(rec, planned...); err != nil {
		return err
	}
	run := append(renderFilters(g, link, runWeight, now), renderPackets(g, link, runWeight, now)...)
	before, _ := a.sys.filters()
	if err := a.sys.setFilters(run, stay, func(ids []string) { a.announce(digest(before.ids), digest(ids)) }); err != nil {
		return err
	}
	st, err := a.sys.filters()
	if err != nil {
		return err
	}
	if len(st.ids) == 0 || p.Strict && st.boot == 0 {
		return errors.New("the filtering platform did not keep the filters")
	}
	guard.Written = digest(st.ids)
	a.setNote(guard.Written)
	a.remember(&p, old, now)
	if p.Strict {
		err = rec.Observed(boot)
	} else {
		err = rec.Released(resBoot)
	}
	return errors.Join(err, rec.Observed(guard))
}

func digest(ids []string) string {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	h := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(h[:16])
}

// remember keeps what is needed to repair the guard, and closes exceptions in
// time, because the filtering platform has no clock.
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
	var next time.Time
	for _, l := range c.LAN {
		if l.ExpiresAt != nil && l.ExpiresAt.After(now) && (next.IsZero() || l.ExpiresAt.Before(next)) {
			next = *l.ExpiresAt
		}
	}
	if !next.IsZero() {
		a.expiry = time.AfterFunc(next.Sub(now), func() { a.repairGuard(true) })
	}
}

// repairGuard loads the filters again when some are gone, or always with force.
func (a *Adapter) repairGuard(force bool) (repaired bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stateMu.Lock()
	p, old := a.plan, a.old
	a.stateMu.Unlock()
	if p == nil {
		return false
	}
	st, err := a.sys.filters()
	if err != nil || !force && digest(st.ids) == a.note() && (!p.Strict || st.boot > 0) {
		return false
	}
	return a.setGuard(*p, noJournal{}, old...) == nil
}

// setNote remembers which filters are set. The file is for the next run of the
// service. A full disk can keep it from being written, and that makes the filters
// no less set. No file is better than one that calls them somebody else's.
func (a *Adapter) setNote(digest string) {
	a.stateMu.Lock()
	a.noted = digest
	a.stateMu.Unlock()
	if writeNote(filepath.Join(a.dir, noteFile), []byte(digest)) != nil {
		_ = local.RemoveFile(filepath.Join(a.dir, noteFile))
	}
}

// announce notes the filters that are on their way next to those that are there.
// This process can end before or after they are set, and the next one has to
// recognise both, or it would call its own guard somebody else's.
func (a *Adapter) announce(now, next string) {
	n := a.note()
	if now == a.coming() {
		n = now // the last process ended before it could say so
	}
	if writeNote(filepath.Join(a.dir, noteFile), []byte(n+"\n"+next)) != nil {
		_ = local.RemoveFile(filepath.Join(a.dir, noteFile))
	}
}

func (a *Adapter) note() string {
	a.stateMu.Lock()
	n := a.noted
	a.stateMu.Unlock()
	if n == "" {
		n, _ = a.readNote()
	}
	return n
}

// coming is the digest that was announced and never confirmed.
func (a *Adapter) coming() string {
	_, next := a.readNote()
	return next
}

func (a *Adapter) readNote() (is, next string) {
	b, _ := os.ReadFile(filepath.Join(a.dir, noteFile))
	is, next, _ = strings.Cut(string(b), "\n")
	return strings.TrimSpace(is), strings.TrimSpace(next)
}

func (a *Adapter) dropNote() error {
	a.stateMu.Lock()
	a.noted = ""
	a.stateMu.Unlock()
	return local.RemoveFile(filepath.Join(a.dir, noteFile))
}

func (a *Adapter) running() wire {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	return a.tunnel
}

func (a *Adapter) setRunning(w wire) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	a.tunnel = w
}

// Activate brings the tunnel, its routes and the resolver up.
func (a *Adapter) Activate(_ context.Context, p platform.Plan, rec platform.Recorder) error {
	if err := a.check(p); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return fail(a.activate(p, orNoJournal(rec)))
}

func (a *Adapter) activate(p platform.Plan, rec platform.Recorder) error {
	if p.Tunnel == nil {
		if err := a.dropLink(); err != nil {
			return err
		}
		if err := rec.Released(resLink); err != nil {
			return err
		}
		return a.setDNS(p, rec)
	}
	t := p.Tunnel
	up, err := a.sys.uplink(t.Endpoint.Addr().Is6())
	if err != nil {
		return err
	}
	mtu := t.MTU
	if mtu == 0 {
		mtu = max(up.mtu-80, 1280) // room for IPv6 outside, and IPv6 inside needs 1280
	}
	link := platform.Resource{ID: resLink, Kind: kinds[resLink]}
	planned := []platform.Resource{link}
	if p.DNS.Manage {
		planned = append(planned, platform.Resource{ID: resDNS, Kind: kinds[resDNS]})
	}
	if err := local.IntendAll(rec, planned...); err != nil {
		return err
	}
	var before wireStats
	w := a.running()
	fresh := w == nil
	if fresh {
		if w, err = a.sys.openTunnel(); err != nil {
			return err
		}
		a.setRunning(w)
	} else {
		before, _ = w.stats()
	}
	var dns []netip.Addr
	if p.DNS.Manage {
		dns = p.DNS.Servers
	}
	if err := w.network(t, mtu, dns); err != nil {
		return err
	}
	// The filters name the link, and a new one only exists now. The peer comes
	// after them, so that its first answer finds everything in place.
	if fresh {
		if err := a.setGuard(p, rec); err != nil {
			return err
		}
	}
	if err := w.configure(t); err != nil {
		return err
	}
	if before.endpoint.IsValid() && before.endpoint != t.Endpoint {
		if err := a.setGuard(p, rec); err != nil { // the old exit was only kept for the switch
			return err
		}
	}
	link.Written = "cavevpn"
	if err := rec.Observed(link); err != nil {
		return err
	}
	return a.setDNS(p, rec)
}

func (a *Adapter) setDNS(p platform.Plan, rec platform.Recorder) error {
	if !p.DNS.Manage {
		if err := a.sys.clearDNS(); err != nil {
			return err
		}
		return rec.Released(resDNS)
	}
	r := platform.Resource{ID: resDNS, Kind: kinds[resDNS], Written: serversText(p.DNS.Servers)}
	if p.Tunnel == nil { // otherwise it is on record together with the link
		if err := rec.Intend(r); err != nil {
			return err
		}
	}
	if err := a.sys.setDNS(p.DNS.Servers); err != nil {
		return err
	}
	return rec.Observed(r)
}

func serversText(s []netip.Addr) string {
	t := make([]string, len(s))
	for i, x := range s {
		t[i] = x.String()
	}
	return strings.Join(t, ",")
}

// stopTunnel closes the link. Its addresses, routes and resolver go with it.
func (a *Adapter) stopTunnel() error {
	w := a.running()
	if w == nil {
		return nil
	}
	a.setRunning(nil)
	return w.close()
}

// linkGoes is how long Windows may take to remove the link of a process that
// has ended.
var linkGoes = 10 * time.Second

// dropLink also removes a link that a crashed process left behind. One of a
// process that has just ended goes by itself. It gets the time for that, because
// not every program that cleans up can load the driver: the setup in a folder of
// downloads must not.
func (a *Adapter) dropLink() error {
	if a.running() != nil {
		return a.stopTunnel()
	}
	for end := time.Now().Add(linkGoes); a.sys.linkExists(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			return a.takeLink()
		}
	}
	return nil
}

func (a *Adapter) takeLink() error {
	w, err := a.sys.openTunnel()
	if err != nil {
		return err
	}
	return w.close()
}

// Inspect compares the journal with the system and adds what carries our mark
// without a record. It changes nothing.
func (a *Adapter) Inspect(_ context.Context, recorded []platform.Resource) ([]platform.ResourceState, error) {
	var out []platform.ResourceState
	for _, r := range recorded {
		out = append(out, platform.ResourceState{Resource: r, State: a.inspect(r)})
	}
	for _, id := range restoreOrder {
		if slices.ContainsFunc(recorded, func(r platform.Resource) bool { return r.ID == id }) {
			continue
		}
		r := platform.Resource{ID: id, Kind: kinds[id]}
		if s := a.inspect(r); s != gone {
			out = append(out, platform.ResourceState{Resource: r, State: s})
		}
	}
	return out, nil
}

func (a *Adapter) inspect(r platform.Resource) string {
	switch r.ID {
	case resGuard:
		st, err := a.sys.filters()
		if err != nil {
			return changed
		}
		note, now := a.note(), digest(st.ids)
		switch {
		case st.foreign > 0:
			return changed
		case len(st.ids) == 0:
			return gone // also after a restart, when only the boot filters are left
		case now != note && now != a.coming() && now != r.Written && (note != "" || r.Written != ""):
			return changed
		}
		return owned
	case resBoot:
		if st, err := a.sys.filters(); err != nil {
			return changed
		} else if st.boot == 0 {
			return gone
		}
		return owned
	case resLink:
		if a.running() == nil && !a.sys.linkExists() {
			return gone
		}
		return owned // its identity is our mark, also after a crash
	case resDNS:
		s, ok := a.sys.dns()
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
func (a *Adapter) Restore(_ context.Context, rs []platform.Resource, override bool, rec platform.Recorder) ([]platform.ResourceState, error) {
	rec = orNoJournal(rec)
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []platform.ResourceState
	for _, id := range restoreOrder {
		i := slices.IndexFunc(rs, func(r platform.Resource) bool { return r.ID == id })
		if i < 0 {
			continue
		}
		s := a.inspect(rs[i])
		if s == changed && !override {
			out = append(out, platform.ResourceState{Resource: rs[i], State: s})
			continue
		}
		if s != gone {
			if err := a.undo(id); errors.Is(err, errForeignFilters) || errors.Is(err, errForeignLink) {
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

func (a *Adapter) undo(id string) error {
	switch id {
	case resDNS:
		return a.sys.clearDNS()
	case resLink:
		return a.dropLink()
	case resBoot:
		return a.sys.clearBoot()
	}
	a.remember(nil, nil, time.Now())
	if err := a.sys.clearFilters(); err != nil {
		return err
	}
	return a.dropNote()
}

// RemoveOwned removes everything that carries our mark, with or without a
// journal. The filters for the next start go first, so that an interrupted
// recovery cannot close the network again. What another program put there
// stays, and RESTORE_CONFLICT names it.
func (a *Adapter) RemoveOwned(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	errs := []error{a.sys.clearBoot()}
	var foreign []string
	for _, id := range restoreOrder {
		if err := a.undo(id); errors.Is(err, errForeignFilters) || errors.Is(err, errForeignLink) {
			foreign = append(foreign, id)
		} else {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fail(err)
	}
	if len(foreign) > 0 {
		return &agentapi.Error{Code: "RESTORE_CONFLICT", Params: map[string]any{"resources": foreign}}
	}
	return nil
}

// ReadCounters implements agentapi.CounterSource. The filtering platform does
// not count what a filter stopped, so FirewallDrops stays nil.
func (a *Adapter) ReadCounters(context.Context) (agentapi.Counters, error) {
	c := agentapi.Counters{At: time.Since(started)}
	w := a.running()
	up := w != nil
	c.InterfaceUp = &up
	var link uint64
	if up {
		link = w.link()
		if s, err := w.stats(); err == nil {
			c.RxBytes, c.TxBytes = &s.rx, &s.tx
			if !s.handshake.IsZero() {
				age := max(time.Since(s.handshake), 0)
				c.HandshakeAge = &age
			}
		}
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", a.instance, link))
	c.SessionID = hex.EncodeToString(sum[:8])
	return c, nil
}
