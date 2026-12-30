package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/storage"
)

// edit is one change of the policy. The way back from an edit is an edit too.
type edit struct {
	Profile    *storage.Profile `json:"profile,omitempty"`
	AddRule    *storage.Lease   `json:"addRule,omitempty"`
	RemoveRule string           `json:"removeRule,omitempty"`
	Resolver   *string          `json:"resolver,omitempty"`
	Filters    map[string]bool  `json:"filters,omitempty"`
	Exit       *storage.Exit    `json:"exit,omitempty"` // a new version of it
}

// stored is what a policy revision keeps: the change and the way back.
type stored struct {
	Kind    string `json:"kind"`
	Change  edit   `json:"change"`
	Reverse edit   `json:"reverse"`
	Exit    string `json:"exit,omitempty"`
	Key     string `json:"key,omitempty"` // the lease of the key that a new version of an exit was made for
	By      string `json:"by"`            // the account that made it
	Op      string `json:"op,omitempty"`
}

const (
	policyPending   = "pending"
	policyActive    = "active"
	policyConfirmed = "confirmed"
	policyReverted  = "rolled-back"
)

type preview struct {
	contracts.ChangePreview
	edit
	uid   string
	until time.Duration
	touch bool // the connection that is up now depends on it
	// closes says that it only takes access to the local network back. That is
	// possible at any time and never waits for anything.
	closes bool
}

const (
	previewTime = 10 * time.Minute
	maxPreviews = 16
)

// lanRule lets this computer reach one part of the local network around the
// tunnel.
type lanRule struct {
	// Network is where the person allowed it. A private address means another
	// device everywhere else, so the rule counts on no other network. Rules from
	// before this was kept name none and count nowhere: guessing would open
	// something nobody was asked about.
	Network     string       `json:"network,omitempty"`
	Destination netip.Prefix `json:"destination"`
	Service     string       `json:"service"`
	Protocol    string       `json:"protocol,omitempty"`
	Port        uint16       `json:"port,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Permanent   bool         `json:"permanent,omitempty"`
}

const always = 100 * 365 * 24 * time.Hour

var servicePorts = map[string][]platform.LANAllow{
	"any-lan": {{}},
	"printer": {{Protocol: "tcp", Port: 631}, {Protocol: "tcp", Port: 9100}, {Protocol: "tcp", Port: 515}},
	"cast":    {{Protocol: "tcp", Port: 8008}, {Protocol: "tcp", Port: 8009}, {Protocol: "tcp", Port: 8443}},
	"ssh":     {{Protocol: "tcp", Port: 22}},
}

func readRule(l storage.Lease) (lanRule, bool) {
	var r lanRule
	ok := l.Kind == leaseRule && json.Unmarshal(l.Doc, &r) == nil && r.Destination.IsValid()
	return r, ok
}

// inactive says why the rule opens nothing on a network.
func (r lanRule) inactive(network string) string {
	switch r.Network {
	case "":
		return "RULE_NAMES_NO_NETWORK"
	case network:
		return ""
	}
	return "RULE_OTHER_NETWORK"
}

func (r lanRule) allow(until time.Time) []platform.LANAllow {
	ports := servicePorts[r.Service]
	if r.Service == "custom-port" {
		ports = []platform.LANAllow{{Protocol: r.Protocol, Port: r.Port}}
	}
	var out []platform.LANAllow
	for _, p := range ports {
		p.Prefix = r.Destination
		if !r.Permanent {
			p.ExpiresAt = &until
		}
		out = append(out, p)
	}
	return out
}

func (r lanRule) text() string {
	s := r.Destination.String() + " " + r.Service
	if r.Service == "custom-port" {
		s += " " + r.Protocol + "/" + strconv.Itoa(int(r.Port))
	}
	return s
}

// readDestination accepts an address or a range of the local network and
// nothing else. A network that hands out public addresses as if they were local
// would otherwise open a way around the tunnel.
func readDestination(s string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(strings.TrimSpace(s))
	if err != nil {
		a, aerr := netip.ParseAddr(strings.TrimSpace(s))
		if aerr != nil || a.Zone() != "" {
			return p, false
		}
		p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
	}
	p = p.Masked()
	return p, slices.ContainsFunc(privateNets, func(n netip.Prefix) bool { return n.Contains(p.Addr()) && n.Bits() <= p.Bits() })
}

type liner func(path, before, after, risk string)

func (e *Engine) policyPreview(c *call) (any, *agentapi.Error) {
	var req contracts.PolicyPreviewRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	pv := &preview{uid: c.who.UID}
	pv.ChangeID, pv.Kind, pv.Lines, pv.Warnings = randomID("change"), req.Kind, []contracts.ChangePreviewLinesItem{}, []string{}
	t, busy, on := e.active()
	line := func(path, before, after, risk string) {
		if before != after {
			pv.Lines = append(pv.Lines, contracts.ChangePreviewLinesItem{Path: path, Before: opt(before), After: opt(after), Risk: risk})
		}
	}
	var err *agentapi.Error
	switch req.Kind {
	case "profile", "exit":
		err = e.previewProfile(c, pv, req.Profile, line)
	case "firewall-rule":
		err = e.previewRule(c, pv, req, line, on && t.mode() != ModeFilters)
	case "resolver":
		err = e.previewResolver(pv, val(req.ResolverID), line, on && t.local())
	case "filters":
		err = e.previewFilters(pv, req.Filters, line)
	}
	if err != nil {
		return nil, err
	}
	if busy && !pv.closes {
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	}
	b, _ := json.Marshal(pv.edit)
	sum := sha256.Sum256(append(b, pv.ChangeID...))
	pv.DraftHash, pv.BaseRevision, pv.ExpiresAt = hex.EncodeToString(sum[:]), e.revision(), stamp(e.now().Add(previewTime))
	pv.AffectedDevices = ptr(int64(1))
	if pv.Profile != nil {
		pv.Here = e.here(pv.Profile)
	}
	pv.NeedsConfirmation = pv.touch
	if pv.touch && req.Kind != "firewall-rule" {
		pv.Warnings = append(pv.Warnings, "RECONNECTS")
	}
	pv.until = e.mono() + previewTime
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.m.previews, func(_ string, p *preview) bool { return e.mono() >= p.until })
	for len(e.m.previews) >= maxPreviews {
		oldest := slices.MinFunc(slices.Collect(maps.Values(e.m.previews)), func(a, b *preview) int { return int(a.until - b.until) })
		delete(e.m.previews, oldest.ChangeID)
	}
	e.m.previews[pv.ChangeID] = pv
	return pv.ChangePreview, nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (e *Engine) previewResolver(pv *preview, id string, line liner, used bool) *agentapi.Error {
	p, ok := resolver.LookupProvider(id)
	if !ok {
		return refuseWith("NOT_FOUND", map[string]any{"field": "resolverId"})
	}
	e.mu.Lock()
	old, _ := resolver.LookupProvider(val(e.m.prefs.ResolverID))
	e.mu.Unlock()
	pv.Resolver, pv.touch = &p.ID, used
	risk := "none"
	if used {
		risk = "interrupts-traffic"
	}
	line("resolver", old.DisplayName, p.DisplayName, risk)
	return nil
}

// previewFilters needs no confirmation later: filters can be switched back at
// any time, and they cannot cut the computer off.
func (e *Engine) previewFilters(pv *preview, items []contracts.PolicyPreviewRequestFiltersItem, line liner) *agentapi.Error {
	if len(items) == 0 {
		return refuseWith("INVALID_REQUEST", map[string]any{"field": "filters"})
	}
	pv.Filters = map[string]bool{}
	for _, f := range items {
		if f.Enabled && f.Category != dns.Personal && !e.lib.Usable(f.Category) {
			return &agentapi.Error{Code: "CONFLICT", Params: map[string]any{"reason": "LIST_NEEDED", "category": f.Category}, NextAction: "filters.update"}
		}
		pv.Filters[f.Category] = f.Enabled
		risk := "none"
		if !f.Enabled {
			risk = "reduces-protection"
		}
		line("filters."+f.Category, onOff(e.lib.Record(f.Category).Enabled), onOff(f.Enabled), risk)
	}
	return nil
}

func (e *Engine) previewProfile(c *call, pv *preview, p *contracts.Profile, line liner) *agentapi.Error {
	if p == nil {
		return refuseWith("INVALID_REQUEST", map[string]any{"field": "profile"})
	}
	n := storage.Profile{Profile: *p, Owner: c.who.UID, CreatedAt: e.now()}
	if err := e.checkProfile(&n.Profile, c.who); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var old contracts.Profile
	if o := e.m.profiles[n.ProfileID]; o != nil {
		if !mine(o.Owner, c.who) { // the one of the administrator was refused above
			return refuse("NOT_FOUND")
		}
		if o.Revision != n.Revision {
			return refuseWith("STALE_REVISION", map[string]any{"revision": o.Revision})
		}
		old, n.Owner, n.CreatedAt = o.Profile, o.Owner, o.CreatedAt
	}
	names := func(ids ...string) string {
		var out []string
		for _, id := range ids {
			if x := e.m.exits[id]; x != nil {
				out = append(out, x.Label)
			}
		}
		return strings.Join(out, ", ")
	}
	n.Revision++
	pv.Profile = &n
	pv.closes = old.ProfileID != "" && onlyCloses(old, n.Profile)
	pv.touch = e.m.activeProfile == n.ProfileID && e.m.f.phase == phaseActive && protects(old) != protects(n.Profile) && !pv.closes
	base := "none"
	if pv.touch {
		base = "interrupts-traffic"
	}
	weaker := func(b bool) string {
		if b {
			return "reduces-protection"
		}
		return base
	}
	needs := func(p contracts.Profile) bool { return p.BlockWithoutExitIP != nil && *p.BlockWithoutExitIP }
	was, will := old.AutoConnect, n.AutoConnect
	line("displayName", old.DisplayName, n.DisplayName, "none")
	line("routingMode", old.RoutingMode, n.RoutingMode, weaker(old.RoutingMode != "" && n.RoutingMode == profileFilters))
	line("dnsPolicy", old.DNSPolicy, n.DNSPolicy, base)
	line("failureMode", old.FailureMode, n.FailureMode, weaker(old.FailureMode == "strict"))
	line("preferredExitId", names(val(old.PreferredExitID)), names(val(n.PreferredExitID)), base)
	line("allowedExitIds", names(old.AllowedExitIDs...), names(n.AllowedExitIDs...), "none")
	line("lanAccess", onOff(old.LanAccess), onOff(n.LanAccess), weaker(n.LanAccess))
	line("preset", old.Preset, n.Preset, weaker(old.Preset == "combined"))
	line("blockWithoutExitIp", onOff(needs(old)), onOff(needs(n.Profile)), weaker(needs(old)))
	line("autoConnect.onLogin", onOff(was.OnLogin), onOff(will.OnLogin), "none")
	line("autoConnect.onUntrustedWifi", onOff(was.OnUntrustedWifi), onOff(will.OnUntrustedWifi), weaker(was.OnUntrustedWifi))
	// Networks are only counted, because many have no name. One can take the place
	// of another then, and the number stays the same.
	if trusts, distrusts := gained(was.TrustedNetworkIDs, will.TrustedNetworkIDs), gained(will.TrustedNetworkIDs, was.TrustedNetworkIDs); trusts || distrusts {
		before, after := strconv.Itoa(len(was.TrustedNetworkIDs)), strconv.Itoa(len(will.TrustedNetworkIDs))
		pv.Lines = append(pv.Lines, contracts.ChangePreviewLinesItem{Path: "autoConnect.trustedNetworkIds", Before: &before, After: &after, Risk: weaker(trusts)})
	}
	line("autoConnect.onlyOnAcPower", onOff(was.OnlyOnAcPower), onOff(will.OnlyOnAcPower), weaker(will.OnlyOnAcPower))
	for _, w := range []struct {
		on   bool
		code string
	}{
		{n.LanAccess && len(will.TrustedNetworkIDs) == 0, "LAN_NEEDS_TRUSTED_NETWORK"},
		{n.DNSPolicy == "local-filter" && e.m.prefs.ResolverID == nil, "DNS_PROVIDER_NOT_CHOSEN"},
		{target{profile: n.Profile}.needsIP(), "STOPS_WITHOUT_CONFIRMED_ADDRESS"},
		{n.FailureMode == "strict", "STAYS_BLOCKED_AFTER_RESTART"},
		{e.m.f.phase == phasePaused && e.m.requestedProfile == n.ProfileID, "AFTER_THE_PAUSE"},
	} {
		if w.on {
			pv.Warnings = append(pv.Warnings, w.code)
		}
	}
	return nil
}

// gained reports whether the new list has something that the old one has not.
func gained(old, n []string) bool {
	return slices.ContainsFunc(n, func(id string) bool { return !slices.Contains(old, id) })
}

// onlyCloses reports whether a profile changes in nothing that matters except
// that the local network is less open.
func onlyCloses(old, n contracts.Profile) bool {
	trusted := old.AutoConnect.TrustedNetworkIDs
	if n.LanAccess && (!old.LanAccess || gained(trusted, n.AutoConnect.TrustedNetworkIDs)) {
		return false
	}
	n.LanAccess, n.AutoConnect.TrustedNetworkIDs = old.LanAccess, trusted
	return protects(old) == protects(n)
}

func (e *Engine) previewRule(c *call, pv *preview, req contracts.PolicyPreviewRequest, line liner, tunnel bool) *agentapi.Error {
	if id := val(req.RemoveRuleID); id != "" {
		e.mu.Lock()
		l := e.m.leases[id]
		e.mu.Unlock()
		r, ok := readRule(l)
		if !ok {
			return refuse("NOT_FOUND")
		}
		pv.RemoveRule, pv.closes = id, true
		line("rules", r.text(), "", "none")
		return nil // taking an exception away cuts nobody off
	}
	in := req.Rule
	if in == nil {
		return refuseWith("INVALID_REQUEST", map[string]any{"field": "rule"})
	}
	dst, ok := readDestination(in.Destination)
	r := lanRule{Network: e.network().ID, Destination: dst, Service: in.Service, Reason: exits.CleanLabel(in.Reason), Permanent: in.Minutes == nil}
	switch {
	case in.Source != "this-device":
		return refuseWith("PROFILE_UNSUPPORTED", map[string]any{"field": "rule.source", "missing": []string{"gateway"}})
	case in.Action != "allow":
		// Everything around the tunnel is stopped already, so there is nothing a
		// rule could still block.
		return refuseWith("PROFILE_UNSUPPORTED", map[string]any{"field": "rule.action", "missing": []string{"block-rule"}})
	case !ok:
		return refuseWith("INVALID_REQUEST", map[string]any{"field": "rule.destination", "rule": "NOT_LOCAL"})
	case e.lanClosed():
		return tooLow("lanAccess")
	case r.Network == "":
		return because("CONFLICT", "NETWORK_NOT_KNOWN")
	case in.Minutes != nil && (*in.Minutes < 1 || *in.Minutes > maxException):
		return refuseWith("INVALID_REQUEST", map[string]any{"field": "rule.minutes", "maximum": maxException})
	case in.Service == "custom-port":
		if in.Port == nil || *in.Port < 1 || *in.Port > 65535 || in.Protocol == nil {
			return refuseWith("INVALID_REQUEST", map[string]any{"field": "rule.port"})
		}
		r.Port, r.Protocol = uint16(*in.Port), *in.Protocol
	}
	pv.Warnings = append(pv.Warnings, "ONLY_ON_THIS_NETWORK")
	d := always
	if in.Minutes != nil {
		d = time.Duration(*in.Minutes) * time.Minute
	} else {
		pv.Warnings = append(pv.Warnings, "RULE_HAS_NO_END")
	}
	l := e.newLease(leaseRule, c.who.UID, r, d)
	pv.AddRule, pv.touch = &l, tunnel
	line("rules", "", r.text(), "reduces-protection")
	return nil
}

// enact turns an edit into a change of the stored settings, together with the
// edit that takes it back.
func (e *Engine) enact(ed edit) (ch *change, back edit, err *agentapi.Error) {
	ch = &change{bump: true}
	var db []func(*storage.Tx)
	var apply []func(*model)
	e.mu.Lock()
	prefs := e.m.prefs
	if p := ed.Profile; p != nil {
		if old := e.m.profiles[p.ProfileID]; old != nil {
			o := *old
			o.Revision = p.Revision + 1 // the way back is a new version as well
			back.Profile = &o
		}
		db = append(db, func(tx *storage.Tx) { tx.PutProfile(*p) })
		apply = append(apply, func(m *model) { m.profiles[p.ProfileID] = p })
		ch.events = append(ch.events, "profiles.changed", "exits.changed")
	}
	if x := ed.Exit; x != nil {
		if old := e.m.exits[x.ExitID]; old != nil {
			o := old.Exit
			back.Exit = &o
		}
		db = append(db, func(tx *storage.Tx) { tx.PutExit(*x) })
		apply = append(apply, func(m *model) { m.put(*x) })
		ch.events = append(ch.events, "exits.changed")
	}
	if l := ed.AddRule; l != nil {
		back.RemoveRule = l.ID
		db = append(db, func(tx *storage.Tx) { tx.PutLease(*l) })
		apply = append(apply, func(m *model) { m.leases[l.ID] = *l })
		ch.events = append(ch.events, "filters.changed")
	}
	if id := ed.RemoveRule; id != "" {
		if old, ok := e.m.leases[id]; ok {
			back.AddRule = &old
		}
		db = append(db, func(tx *storage.Tx) { tx.DeleteLease(id) })
		apply = append(apply, func(m *model) { delete(m.leases, id) })
		ch.events = append(ch.events, "filters.changed")
	}
	e.mu.Unlock()
	if ed.Resolver != nil {
		back.Resolver = ptr(val(prefs.ResolverID))
		n := prefs
		n.ResolverID = opt(*ed.Resolver)
		db = append(db, func(tx *storage.Tx) { tx.PutSetting("preferences", n) })
		apply = append(apply, func(m *model) { m.prefs.ResolverID = n.ResolverID })
		ch.extra = func(send publisher) { send("preferences.changed", e.everybodysPreferences()) }
	}
	if len(ed.Filters) > 0 {
		back.Filters = map[string]bool{}
		lists := e.activeLists()
		for c, on := range ed.Filters {
			back.Filters[c] = e.lib.Record(c).Enabled
			if one := e.lists(c, &on, nil, e.personal()); one[c] != nil {
				lists[c] = one[c]
			} else {
				delete(lists, c)
			}
		}
		sw := e.switchFilters(ed.Filters)
		db, apply, ch.events = append(db, sw.db), append(apply, sw.apply), append(ch.events, sw.events...)
		if err := e.applyRules(ch, lists, e.exceptions(), e.before); err != nil {
			return nil, back, err
		}
	}
	ch.db = func(tx *storage.Tx) {
		for _, f := range db {
			f(tx)
		}
	}
	ch.apply = func(m *model) {
		for _, f := range apply {
			f(m)
		}
	}
	return ch, back, nil
}

func (e *Engine) policyApply(c *call) (*change, *agentapi.Error) {
	var req contracts.PolicyApplyRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	e.mu.Lock()
	pv, waiting, parent := e.m.previews[req.ChangeID], e.m.confirm != nil, e.m.policy.ID
	e.mu.Unlock()
	switch {
	case pv == nil || e.mono() >= pv.until || pv.uid != c.who.UID && !c.who.Root:
		return nil, because("NOT_FOUND", "PREVIEW_EXPIRED")
	case pv.DraftHash != req.DraftHash:
		return nil, because("CONFLICT", "PREVIEW_DIFFERS")
	case pv.BaseRevision != e.revision():
		return nil, refuseWith("STALE_REVISION", map[string]any{"revision": e.revision()})
	case waiting && !pv.closes:
		return nil, e.waits(c.who)
	}
	t, busy, on := e.active()
	if busy && !pv.closes {
		return nil, &agentapi.Error{Code: "BUSY", Retryable: true}
	}
	touch, next := pv.touch && on, t
	paused := false
	if pv.Profile != nil {
		var exit string
		if paused, exit = e.waitsFor(pv.Profile.ProfileID); paused {
			t.exit = exit
		}
	}
	paused = paused && !pv.closes
	if touch || paused {
		if err := e.control(c.who); err != nil {
			return nil, err
		}
	}
	if err := e.controlFilters(c.who, pv.Filters); err != nil {
		return nil, err
	}
	if (touch || paused) && pv.Profile != nil {
		var err *agentapi.Error
		if next, err = e.aim(pv.Profile, "", false); err != nil {
			return nil, err
		}
		next.by = e.owner() // another profile makes it nobody else's connection
	}
	if touch && pv.Resolver != nil {
		next.resolver = *pv.Resolver
	}
	ch, back, err := e.enact(pv.edit)
	if err != nil {
		return nil, err
	}
	op := e.newOp("policy-apply")
	ch.op, ch.audit, ch.erases = &op, "policy-applied", pv.RemoveRule != ""
	state := policyActive
	if touch {
		state = policyPending
	}
	doc, _ := json.Marshal(stored{Kind: pv.Kind, Change: pv.edit, Reverse: back, Exit: t.exit, By: c.who.UID, Op: op.OperationID})
	rev := storage.PolicyRevision{ID: pv.ChangeID, Parent: parent, State: state, Doc: doc, CreatedAt: e.now()}
	if waiting {
		// The change that waits stays the last one, so that it can still be taken
		// back. That must not open again what is closed now.
		rev = e.closedInReverse(pv.Profile)
	}
	db, apply := ch.db, ch.apply
	ch.db = func(tx *storage.Tx) { db(tx); tx.PutPolicy(rev) }
	ch.apply = func(m *model) {
		apply(m)
		m.policy, m.op = rev, op.OperationID
		delete(m.previews, pv.ChangeID)
	}
	switch {
	case pv.closes:
		ch.after = func() {
			e.atOnce(func() {
				if pv.Profile != nil {
					e.follow(pv.Profile.Profile)
				}
				if f := e.lanChanged(); f != nil {
					e.finish(op.OperationID, "error", f.exact())
					return
				}
				e.finish(op.OperationID, "ok", "")
			})
		}
	case paused:
		ch.after = func() {
			e.later(func() {
				switch c := &e.co; {
				case c.want == nil || c.want.profile.ProfileID != next.profile.ProfileID:
				case c.pauseEnd == 0:
					e.connect(op.OperationID, next)() // the pause ended just now
					return
				default:
					if f := e.waitWith(next); f != nil {
						e.finishAfter(e.revertPolicy(rev, back, nil), op.OperationID, "error", f.exact())
						return
					}
				}
				e.finish(op.OperationID, "ok", "")
			})
		}
	case !touch:
		ch.after = func() { e.finish(op.OperationID, "ok", "") }
	case pv.AddRule != nil:
		ch.after = func() {
			e.later(func() {
				_ = e.lanChanged()
				if e.co.cur == nil {
					e.finishAfter(e.revertPolicy(rev, back, nil), op.OperationID, "error", ReasonBlock)
					return
				}
				_ = e.lead() // before the person tries it
				e.watch(rev.ID)
				e.finish(op.OperationID, "ok", "")
			})
		}
	default:
		e.tries(ch, op, rev.ID, e.reconnect(op.OperationID, next, &hooks{
			ok:     func() <-chan struct{} { e.watch(rev.ID); return nil },
			failed: func() <-chan struct{} { return e.revertPolicy(rev, back, nil) },
		}))
	}
	return ch, nil
}

// tries makes run the work that shows whether a change works. When something
// newer takes its place before its turn comes, nobody has tried the change, so
// it is taken back.
func (e *Engine) tries(ch *change, op contracts.Operation, id string, run func()) {
	began := false // only the coordinator asks
	ch.job = &job{op: op.OperationID, gen: uint64(op.Generation), run: func() { began = true; run() }}
	ch.after = func() {
		e.later(func() {
			if !began {
				e.unconfirmed(id)
			}
		})
	}
}

// closedInReverse is the change that waits for its confirmation, with a way
// back that keeps the local network as closed as p has it.
func (e *Engine) closedInReverse(p *storage.Profile) storage.PolicyRevision {
	rev, d, ok := e.lastPolicy()
	if back := d.Reverse.Profile; ok && p != nil && back != nil && back.ProfileID == p.ProfileID {
		back.LanAccess, back.AutoConnect.TrustedNetworkIDs, back.Revision = p.LanAccess, p.AutoConnect.TrustedNetworkIDs, p.Revision+1
		rev.Doc, _ = json.Marshal(d)
	}
	return rev
}

// follow gives the copies of a profile that are in use what has been stored.
func (e *Engine) follow(p contracts.Profile) {
	c := &e.co
	in := []*target{c.want}
	for _, l := range []*link{c.cur, c.back, c.last} {
		if l != nil {
			in = append(in, &l.target)
		}
	}
	for _, t := range in {
		if t != nil && t.profile.ProfileID == p.ProfileID {
			t.profile = p
		}
	}
	e.update(func(m *model) {
		if m.link.profile.ProfileID == p.ProfileID {
			m.link.profile = p
		}
	})
}

// waitsFor reports whether a pause ends with this profile, and with which exit.
func (e *Engine) waitsFor(profile string) (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.f.phase == phasePaused && e.m.requestedProfile == profile, e.m.requestedExit
}

// watch starts the minute in which a person has to say that it works. It runs
// in the agent, so closing the window does not stop it.
func (e *Engine) watch(id string) {
	_, d, _ := e.lastPolicy()
	c := &confirmation{id: id, by: d.By, deadline: e.mono() + confirmTime, wall: e.now().Add(confirmTime)}
	e.update(func(m *model) {
		m.confirm = c
		e.publish(nil, "policy.pending", only{func(who agentapi.Caller) bool { return who.UID == c.by },
			contracts.PolicyPendingEvent{ChangeID: id, ExpiresAt: stamp(c.wall), RemainingSeconds: int64(confirmTime / time.Second)}})
	})
}

// settled tells those who could answer a change how it ended.
func settled(by, id, outcome string) only {
	return only{func(who agentapi.Caller) bool { return mine(by, who) }, contracts.PolicySettledEvent{ChangeID: id, Outcome: outcome}}
}

// madeBy is the account that made a stored change.
func madeBy(rev storage.PolicyRevision) string {
	var d stored
	_ = json.Unmarshal(rev.Doc, &d)
	return d.By
}

// operationOf is what applied a stored change.
func operationOf(rev storage.PolicyRevision) string {
	var d stored
	_ = json.Unmarshal(rev.Doc, &d)
	return d.Op
}

// waits refuses a second change while one still waits for its answer. Somebody
// who cannot give that answer learns until when, and nothing about the change.
func (e *Engine) waits(who agentapi.Caller) *agentapi.Error {
	_, d, _ := e.lastPolicy()
	err := because("CONFLICT", "WAITS_FOR_CONFIRMATION")
	if !mine(d.By, who) {
		err.Params["reason"] = "OTHER_CHANGE_WAITS"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.m.confirm != nil {
		err.Params["expiresAt"] = stamp(e.m.confirm.wall)
	}
	return err
}

// takenBack is the line of the log for a change that the agent takes back because
// nobody confirmed it. op is what does that, if anything does.
func takenBack(op, result string) *storage.Event {
	return &storage.Event{Kind: "policy-rolled-back", Role: roleService, Op: op, Result: result}
}

// revertPolicy takes the stored part of a change back. A way back that leads
// below the limit of the administrator is not taken: the change stays. line is
// for the log, when it has none about this yet.
func (e *Engine) revertPolicy(rev storage.PolicyRevision, back edit, line *storage.Event) (stored <-chan struct{}) {
	if e.belowOnTheWayBack(back) != "" {
		return e.keepPolicy(rev)
	}
	done := make(chan struct{})
	gone, ok := e.returnExit(rev.ID, back.Exit)
	if !ok {
		close(done)
		return done
	}
	e.bg(func() {
		defer close(done)
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		more, _ := e.returnExit(rev.ID, back.Exit) // a change of it was on its way
		gone = append(gone, more...)
		ch, _, err := e.enact(back)
		if err != nil {
			return
		}
		n := e.revision() + 1
		logs, by := e.logs(), operationOf(rev)
		if e.store(func(tx *storage.Tx) error {
			ch.db(tx)
			tx.SetPolicyState(rev.ID, policyReverted)
			tx.PutSetting("revision", n)
			tx.Ended(by, resultTakenBack, "")
			if line != nil && logs {
				line.At, line.Revision = e.now(), n
				tx.Audit(*line)
			}
			return nil
		}) == nil {
			for _, ref := range gone {
				e.dropSecret(ref)
			}
		}
		e.update(func(m *model) {
			m.revision, m.confirm = n, nil
			ch.apply(m)
			if m.policy.ID == rev.ID {
				m.policy.State = policyReverted
			}
			for _, name := range ch.events {
				e.publish(nil, name, nil)
			}
			if ch.extra != nil {
				ch.extra(func(name string, data any) { e.publish(nil, name, data) })
			}
			e.publish(nil, "policy.settled", settled(madeBy(rev), rev.ID, policyReverted))
		})
		e.tidyPolicy()
		e.erased()
	})
	return done
}

// keepPolicy makes a change final and forgets the way back.
func (e *Engine) keepPolicy(rev storage.PolicyRevision) (stored <-chan struct{}) {
	done := make(chan struct{})
	e.bg(func() {
		defer close(done)
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		n := e.revision() + 1
		_ = e.store(func(tx *storage.Tx) error {
			tx.SetPolicyState(rev.ID, policyConfirmed)
			tx.PutSetting("revision", n)
			return nil
		})
		e.update(func(m *model) {
			m.revision = n
			if m.confirm != nil && m.confirm.id == rev.ID {
				m.confirm = nil
			}
			if m.policy.ID == rev.ID {
				m.policy.State = policyConfirmed
			}
			if rev.State == policyPending {
				e.publish(nil, "policy.settled", settled(madeBy(rev), rev.ID, policyConfirmed))
			}
		})
		e.tidyPolicy()
		e.erased()
	})
	return done
}

// unconfirmed runs when nobody said in time that the change works.
func (e *Engine) unconfirmed(id string) {
	op := e.startOp("policy-rollback")
	e.rollback(op.OperationID, id, takenBack(op.OperationID, resultPending))()
}

func (e *Engine) lastPolicy() (rev storage.PolicyRevision, d stored, ok bool) {
	e.mu.Lock()
	rev = e.m.policy
	e.mu.Unlock()
	ok = len(rev.Doc) > 0 && json.Unmarshal(rev.Doc, &d) == nil && d.Kind != ""
	return rev, d, ok
}

// tidyPolicy removes the content of old changes, and that of the last one when
// it can never be taken back or names something that is deleted. Under a limit
// of the administrator a way back below it counts as one that is closed. A name must not
// live on there after a person deleted what it belongs to. The caller holds
// writeMu.
func (e *Engine) tidyPolicy() {
	rev, d, ok := e.lastPolicy()
	keep := rev.ID
	low := ""
	if ok {
		low = e.belowOnTheWayBack(d.Reverse)
	}
	// The secrets of the old version of an exit are gone once a person has said that
	// the new one works.
	if ok && rev.State != policyPending && (rev.State == policyReverted || low != "" || d.Change.Exit != nil || e.outdated(d)) {
		keep = ""
	}
	if e.store(func(tx *storage.Tx) error { tx.KeepPolicy(keep); return nil }) != nil || keep != "" {
		return
	}
	e.mu.Lock()
	if e.m.policy.ID == rev.ID {
		e.m.policy.Doc, e.m.closed = nil, low
	}
	e.mu.Unlock()
}

// outdated reports whether a change, or its way back, names a profile, an exit
// or a rule that is not there any more.
func (e *Engine) outdated(d stored) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if d.Exit != "" && e.m.exits[d.Exit] == nil {
		return true
	}
	for _, ed := range []edit{d.Change, d.Reverse} {
		if p := ed.Profile; p != nil {
			if e.m.profiles[p.ProfileID] == nil || p.PreferredExitID != nil && e.m.exits[*p.PreferredExitID] == nil ||
				slices.ContainsFunc(p.AllowedExitIDs, func(id string) bool { return e.m.exits[id] == nil }) {
				return true
			}
		}
		if l := ed.AddRule; l != nil {
			if _, there := e.m.leases[l.ID]; !there {
				return true
			}
		}
	}
	return false
}

// awaited reports whether a change that waits for its confirmation names a
// profile or an exit. Without them it could not be taken back.
func (e *Engine) awaited(id string) bool {
	rev, d, ok := e.lastPolicy()
	if !ok || rev.State != policyPending {
		return false
	}
	for _, ed := range []edit{d.Change, d.Reverse} {
		if p := ed.Profile; p != nil && (p.ProfileID == id || val(p.PreferredExitID) == id || slices.Contains(p.AllowedExitIDs, id)) {
			return true
		}
	}
	return d.Exit == id
}

func (e *Engine) rollback(op, id string, line *storage.Event) func() {
	return func() {
		e.update(func(m *model) { m.confirm = nil })
		rev, d, ok := e.lastPolicy()
		if !ok || rev.ID != id || d.Change.Exit != nil && rev.State != policyPending {
			e.finish(op, "error", "NOT_FOUND")
			return
		}
		stored := e.revertPolicy(rev, d.Reverse, line)
		if e.belowOnTheWayBack(d.Reverse) != "" {
			// What is connected is the stronger one, and it works. Cutting it off
			// would leave the person with a profile that cannot be connected.
			e.finishAfter(stored, op, "error", ReasonManaged)
			return
		}
		c := &e.co
		var t target
		if c.want != nil {
			t = *c.want
		}
		switch {
		case d.Change.AddRule != nil || d.Change.RemoveRule != "":
			// The guard follows the setting; both change here.
			e.mu.Lock()
			if d.Change.AddRule != nil {
				delete(e.m.leases, d.Change.AddRule.ID)
			} else if r := d.Reverse.AddRule; r != nil {
				e.m.leases[r.ID] = *r
			}
			e.mu.Unlock()
			if f := e.lanChanged(); f != nil {
				e.finishAfter(stored, op, "error", f.exact())
				return
			}
			e.finishAfter(stored, op, "ok", "")
			return
		case c.want == nil:
			e.finishAfter(stored, op, "ok", "")
			return
		case d.Reverse.Exit != nil && t.exit == d.Exit:
			delete(c.known, d.Exit) // the target only names the exit, and that is the old one again
		case d.Reverse.Resolver != nil && t.local():
			t.resolver = *d.Reverse.Resolver
		case d.Reverse.Profile != nil && d.Reverse.Profile.ProfileID == t.profile.ProfileID:
			t.profile, t.exit = d.Reverse.Profile.Profile, d.Exit
		default:
			e.finishAfter(stored, op, "ok", "")
			return
		}
		if c.pauseEnd != 0 {
			if f := e.waitWith(t); f != nil {
				e.finishAfter(stored, op, "error", f.exact())
				return
			}
			e.finishAfter(stored, op, "ok", "")
			return
		}
		if (c.cur != nil || c.was) && (d.Reverse.Exit != nil || lessThan(*c.want, t)) {
			// Nobody confirmed what is up, or was until its exit died, so it is
			// nothing to return to. It ends closed, also when the way back is not
			// there just now.
			e.replaceOp(op)
			c.cur = nil
			e.byItself(op, t)
		}
		end := func() <-chan struct{} { return stored }
		e.reconnect(op, t, &hooks{ok: end, failed: end})()
	}
}

// lessThan reports whether a protects less than b in something that an
// administrator could set a limit for, lets out more of the local network, shows
// the address of the house where b hides it, or tells names to another provider.
func lessThan(a, b target) bool {
	if b.mode() == ModeFilters {
		return false // those stop nothing, so there is nothing to stay closed for
	}
	opens := func(t target) []string {
		if !t.profile.LanAccess {
			return nil
		}
		return t.profile.AutoConnect.TrustedNetworkIDs
	}
	known := opens(b)
	return a.weaker(b) != "" || a.mode() == ModeHome && b.mode() != ModeHome || b.local() && a.resolver != b.resolver ||
		slices.ContainsFunc(opens(a), func(id string) bool { return !slices.Contains(known, id) })
}

func (e *Engine) policyConfirm(c *call) (*change, *agentapi.Error) {
	var req contracts.PolicyConfirmRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	e.mu.Lock()
	w := e.m.confirm
	e.mu.Unlock()
	if w == nil || w.id != req.ChangeID || !mine(w.by, c.who) {
		return nil, because("NOT_FOUND", "NOTHING_TO_CONFIRM")
	}
	_, d, _ := e.lastPolicy()
	old, key := d.Reverse.Exit, d.Key
	e.mu.Lock()
	k, _ := readKey(e.m.leases[key])
	e.mu.Unlock()
	return &change{bump: true, erases: true, audit: "policy-confirmed",
		db: func(tx *storage.Tx) {
			tx.SetPolicyState(req.ChangeID, policyConfirmed)
			if key != "" {
				tx.DeleteLease(key)
			}
		},
		apply: func(m *model) {
			m.confirm, m.policy.State = nil, policyConfirmed
			delete(m.leases, key)
		},
		after: func() {
			e.dropSecret(k.Ref) // the exit has its own copy now
			if old == nil {
				return
			}
			e.mu.Lock()
			x := e.m.exits[old.ExitID]
			back := x != nil && x.SecretRef == old.SecretRef // the minute was over at the same moment
			e.mu.Unlock()
			if !back {
				e.dropSecret(old.SecretRef)
				e.dropSecret(old.AddressRef)
			}
		},
		extra: func(send publisher) {
			send("policy.settled", settled(w.by, req.ChangeID, policyConfirmed))
		}}, nil
}

func (e *Engine) policyRollback(c *call) (*change, *agentapi.Error) {
	var req contracts.PolicyRollbackRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	rev, d, ok := e.lastPolicy()
	e.mu.Lock()
	low := e.m.closed
	e.mu.Unlock()
	if ok {
		low = e.belowOnTheWayBack(d.Reverse)
	}
	switch {
	case ok && !mine(d.By, c.who):
		return nil, refuse("NOT_FOUND")
	case rev.ID == req.ChangeID && low != "":
		return nil, tooLow(low)
	case !ok || rev.ID != req.ChangeID || rev.State == policyReverted:
		return nil, refuse("NOT_FOUND")
	}
	if err := e.control(c.who); err != nil {
		return nil, err // what is up now belongs to somebody else
	}
	op := e.newOp("policy-rollback")
	return &change{bump: true, op: &op, audit: "policy-rolled-back", apply: func(m *model) { m.op = op.OperationID },
		job: &job{op: op.OperationID, gen: uint64(op.Generation), run: e.rollback(op.OperationID, rev.ID, nil)}}, nil
}

// unfinishedPolicy takes back a change nobody confirmed before the agent ended.
// It runs before anything connects again. When the limit of the administrator
// closes the way back, now or for later, the change is final.
func (e *Engine) unfinishedPolicy() {
	rev, d, ok := e.lastPolicy()
	switch {
	case !ok:
		return
	case e.belowOnTheWayBack(d.Reverse) != "":
		e.keepPolicy(rev)
		return
	case rev.State != policyPending:
		return
	}
	if p := d.Reverse.Profile; p != nil {
		e.mu.Lock()
		e.m.profiles[p.ProfileID] = p // the start below already needs the old one
		e.mu.Unlock()
	}
	e.revertPolicy(rev, d.Reverse, takenBack("", "ok"))
}

// rules lists what the guard does, the fixed part first.
func (e *Engine) rules() []contracts.ServiceStatusResponseRulesItem {
	out := []contracts.ServiceStatusResponseRulesItem{
		{RuleID: "builtin-tunnel-only", Destination: "internet", Service: "any", Action: "block", Reason: "TUNNEL_ONLY"},
		{RuleID: "builtin-dns", Destination: "internet", Service: "dns", Action: "block", Reason: "DNS_ONLY_PROTECTED"},
		{RuleID: "builtin-network-basics", Destination: "local-network", Service: "dhcp", Action: "allow", Reason: "NETWORK_BASICS"},
	}
	for i := range out {
		out[i].Source, out[i].Builtin = "this-device", true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var own []contracts.ServiceStatusResponseRulesItem
	for _, l := range e.m.leases {
		if r, ok := readRule(l); ok {
			it := contracts.ServiceStatusResponseRulesItem{RuleID: l.ID, Source: "this-device", Destination: r.Destination.String(), Service: r.Service, Action: "allow", Reason: r.Reason,
				NetworkID: opt(r.Network), InactiveReason: opt(r.inactive(e.m.network.ID))}
			if e.lanClosed() {
				it.InactiveReason = ptr(ReasonManaged)
			}
			if r.Service == "custom-port" {
				it.Service = fmt.Sprintf("%s/%d", r.Protocol, r.Port)
			}
			if !r.Permanent {
				it.ExpiresAt = ptr(stamp(l.ExpiresAt))
			}
			own = append(own, it)
		}
	}
	slices.SortFunc(own, func(a, b contracts.ServiceStatusResponseRulesItem) int { return strings.Compare(a.RuleID, b.RuleID) })
	return append(out, own...)
}
