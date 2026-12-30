package engine

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/advice"
	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/speed"
	"github.com/train-cell/cavevpn/internal/storage"
	"github.com/train-cell/cavevpn/internal/verify"
)

// Kinds of leases.
const (
	leaseException = "exception"
	leaseRule      = "lan-rule"
)

func (e *Engine) newLease(kind, owner string, doc any, d time.Duration) storage.Lease {
	b, _ := json.Marshal(doc) // plain data, cannot fail
	now := e.now()
	return storage.Lease{ID: randomID("ls"), Kind: kind, Owner: owner, Doc: b, CreatedAt: now, ExpiresAt: now.Add(d), Boot: e.o.Boot, Mono: e.mono()}
}

func readKey(l storage.Lease) (keyLease, bool) {
	var k keyLease
	ok := l.Kind == leaseKey && json.Unmarshal(l.Doc, &k) == nil
	return k, ok
}

// mine reports whether a stored thing belongs to the caller. An administrator
// sees everything.
func mine(owner string, who agentapi.Caller) bool { return who.Root || owner == who.UID }

func (e *Engine) ownExit(c *call, id string) (*exit, *agentapi.Error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	x := e.m.exits[id]
	if x == nil || !mine(x.Owner, c.who) {
		return nil, refuse("NOT_FOUND")
	}
	return x, nil
}

func (e *Engine) ownProfile(c *call, id string) (*storage.Profile, *agentapi.Error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := e.m.profiles[id]
	if locked(p) { // everybody uses it with exits of their own
		own := *p
		own.Owner = c.who.UID
		return &own, nil
	}
	if p == nil || !mine(p.Owner, c.who) {
		return nil, refuse("NOT_FOUND")
	}
	return p, nil
}

func (e *Engine) inUse(exitID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.activeExit == exitID || e.m.requestedExit == exitID
}

// usedBy lists the profiles that name an exit.
func (m *model) usedBy(exitID string) []string {
	out := []string{}
	for id, p := range m.profiles {
		if val(p.PreferredExitID) == exitID || slices.Contains(p.AllowedExitIDs, exitID) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// options describes exits for ranking and choosing. While nothing was measured
// the order decides: favorites first, then the oldest.
func (m *model) options(now time.Time) []exits.Option {
	all := slices.SortedFunc(maps.Values(m.exits), func(a, b *exit) int {
		if a.Favorite != b.Favorite {
			if a.Favorite {
				return -1
			}
			return 1
		}
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ExitID, b.ExitID))
	})
	var out []exits.Option
	for _, x := range all {
		id := x.ExitID
		until, err := time.Parse(time.RFC3339, val(x.ValidUntil))
		out = append(out, exits.Option{
			ID: id, Enabled: x.Enabled, Expired: err == nil && !now.Before(until), InUse: m.activeExit == id, Families: x.Families, HasDNS: x.ProvidesDNS,
			ExpectedIP: x.ExitIPStatus != ipNotConfigured, Samples: x.samples, Down: x.health == "down",
		})
	}
	return out
}

// showExit is an exit the way the app gets it. Values that nobody measured stay
// empty.
func (e *Engine) showExit(x *exit, places map[string]exits.Place, usedBy []string) contracts.Exit {
	o := x.Exit.Exit
	o.Health, o.LastCheckedAt = orElse(x.health, unknown), optStamp(x.checkedAt)
	if x.ip != "" && x.ip != ipNotConfigured && x.ip != ipUnreachable && x.ip != ipPending {
		o.ExitIPStatus = x.ip
	}
	if d, ok := exits.Median(x.samples); ok {
		ms := float64(d.Microseconds()) / 1000
		o.RttMs = &ms
	}
	if p, ok := places[o.ExitID]; ok {
		o.RankReason = opt(p.Reason)
		if p.Position > 0 {
			o.Rank = ptr(int64(p.Position))
		}
	}
	o.UsedByProfileIDs = usedBy
	return o
}

// Entries of one answer at most, so that it stays below ipc.MaxResponse.
const (
	pageSize  = 200   // for exits and profiles
	pageRules = 2_000 // for rules, which are short
)

// page cuts a list that is sorted by a stable key. The cursor is the last key
// seen, so entries that come or go in between do not shift the rest.
func page[T any](all []T, key func(T) string, cursor *string, limit *int64, n int) ([]T, *string) {
	from := 0
	if cursor != nil {
		for from < len(all) && key(all[from]) <= *cursor {
			from++
		}
	}
	if limit != nil && *limit < int64(n) {
		n = int(*limit)
	}
	rest := all[from:]
	if len(rest) <= n {
		return rest, nil
	}
	return rest[:n], ptr(key(rest[n-1]))
}

func order(t time.Time, id string) string { return t.UTC().Format(time.RFC3339Nano) + " " + id }

func (e *Engine) exitsList(c *call) (any, *agentapi.Error) {
	var req contracts.ExitsListRequest
	_ = json.Unmarshal(c.raw, &req)
	e.mu.Lock()
	defer e.mu.Unlock()
	places := exits.Rank(e.m.options(e.now()))
	var all []*exit
	for _, x := range e.m.exits {
		if mine(x.Owner, c.who) {
			all = append(all, x)
		}
	}
	key := func(x *exit) string { return order(x.CreatedAt, x.ExitID) }
	slices.SortFunc(all, func(a, b *exit) int { return cmp.Compare(key(a), key(b)) })
	cut, next := page(all, key, req.Cursor, req.Limit, pageSize)
	out := contracts.ExitsListResponse{Items: []contracts.Exit{}, NextCursor: next}
	for _, x := range cut {
		out.Items = append(out.Items, e.showExit(x, places, e.m.usedBy(x.ExitID)))
	}
	return out, nil
}

func (e *Engine) profilesList(c *call) (any, *agentapi.Error) {
	var req contracts.ProfilesListRequest
	_ = json.Unmarshal(c.raw, &req)
	e.mu.Lock()
	defer e.mu.Unlock()
	var all []*storage.Profile
	for _, p := range e.m.profiles {
		if locked(p) || mine(p.Owner, c.who) {
			all = append(all, p)
		}
	}
	key := func(p *storage.Profile) string { return order(p.CreatedAt, p.ProfileID) }
	slices.SortFunc(all, func(a, b *storage.Profile) int { return cmp.Compare(key(a), key(b)) })
	cut, next := page(all, key, req.Cursor, req.Limit, pageSize)
	out := contracts.ProfilesListResponse{Items: []contracts.Profile{}, NextCursor: next}
	for _, p := range cut {
		out.Items = append(out.Items, p.Profile)
	}
	return out, nil
}

func (e *Engine) favoritesSet(c *call) (*change, *agentapi.Error) {
	var req contracts.FavoritesSetRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	x, err := e.ownExit(c, req.ExitID)
	if err != nil {
		return nil, err
	}
	s := x.Exit
	s.Favorite = req.Favorite
	return &change{bump: true, events: []string{"exits.changed"},
		db: func(tx *storage.Tx) { tx.PutExit(s) }, apply: func(m *model) { m.exits[s.ExitID].Exit = s }}, nil
}

var profileID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// contradiction names two settings that cannot be true together. Such a profile
// is never stored, so nothing has to be weakened later.
func contradiction(p *contracts.Profile) (field, rule string) {
	gateway := p.RoutingMode == ModeHome || p.RoutingMode == ModeHomeExit
	switch {
	case p.RoutingMode == profileFilters && p.FailureMode == "strict":
		return "failureMode", "STRICT_NEEDS_TUNNEL"
	case p.RoutingMode == profileFilters && p.DNSPolicy != "local-filter", p.RoutingMode == ModeDirect && p.DNSPolicy == "gateway", gateway && p.DNSPolicy != "gateway":
		return "dnsPolicy", "DNS_DOES_NOT_FIT_ROUTE"
	case p.RoutingMode == profileFilters && p.Preset != "none":
		return "preset", "PRESET_NEEDS_TUNNEL"
	case p.RoutingMode == ModeHome && p.Preset == "combined":
		return "preset", "COMBINED_NEEDS_EXIT"
	case gateway && val(p.GatewayID) == "":
		return "gatewayId", "GATEWAY_MISSING"
	case !gateway && val(p.GatewayID) != "":
		return "gatewayId", "GATEWAY_DOES_NOT_FIT_ROUTE"
	case p.Preset == "combined" && p.FailureMode != "strict":
		return "failureMode", "COMBINED_IS_STRICT"
	case p.Preset == "combined" && p.LanAccess:
		return "lanAccess", "COMBINED_HAS_NO_LAN"
	case p.Preset == "combined" && p.RoutingMode == ModeDirect && p.DNSPolicy != "local-filter":
		return "dnsPolicy", "COMBINED_NEEDS_FILTERS"
	}
	return "", ""
}

// checkProfile names the first field that does not fit.
func (e *Engine) checkProfile(p *contracts.Profile, who agentapi.Caller) *agentapi.Error {
	bad := func(field, rule string) *agentapi.Error {
		return refuseWith("PROFILE_UNSUPPORTED", map[string]any{"field": field, "rule": rule, "missing": []string{rule}})
	}
	p.DisplayName = exits.CleanLabel(p.DisplayName)
	switch {
	case p.Managed != nil && *p.Managed || p.ProfileID == managedID:
		return refuse(ReasonManaged)
	case p.DisplayName == "" || !profileID.MatchString(p.ProfileID):
		return refuseWith("INVALID_REQUEST", map[string]any{"field": "displayName"})
	}
	if field, rule := contradiction(p); field != "" {
		return bad(field, rule)
	}
	if field := e.below(*p, false); field != "" {
		return tooLow(field)
	}
	if p.AllowedExitIDs == nil {
		p.AllowedExitIDs = []string{}
	}
	if p.AutoConnect.TrustedNetworkIDs == nil {
		p.AutoConnect.TrustedNetworkIDs = []string{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := slices.Clone(p.AllowedExitIDs)
	if p.PreferredExitID != nil {
		ids = append(ids, *p.PreferredExitID)
		if len(p.AllowedExitIDs) > 0 && !slices.Contains(p.AllowedExitIDs, *p.PreferredExitID) {
			return bad("preferredExitId", "PREFERRED_NOT_ALLOWED")
		}
	}
	for _, id := range ids {
		if x := e.m.exits[id]; x == nil || !mine(x.Owner, who) {
			return refuseWith("NOT_FOUND", map[string]any{"field": "allowedExitIds"})
		}
	}
	return nil
}

// protects is the part of a profile that decides what is protected. Changing
// it under a running connection needs a preview.
func protects(p contracts.Profile) string {
	p.DisplayName, p.Revision, p.Managed = "", 0, nil
	p.AutoConnect.OnLogin, p.AutoConnect.OnUntrustedWifi, p.AutoConnect.OnlyOnAcPower = false, false, false
	if !p.LanAccess {
		p.AutoConnect.TrustedNetworkIDs = nil
	}
	b, _ := json.Marshal(p)
	return string(b)
}

func (m *model) usesProfile(id string) bool {
	return id != "" && (m.activeProfile == id || m.requestedProfile == id)
}

func (e *Engine) profilesSave(c *call) (*change, *agentapi.Error) {
	var req contracts.ProfilesSaveRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	p := storage.Profile{Profile: req.Profile, Owner: c.who.UID, CreatedAt: e.now()}
	if err := e.checkProfile(&p.Profile, c.who); err != nil {
		return nil, err
	}
	e.mu.Lock()
	old, busy := e.m.profiles[p.ProfileID], e.m.usesProfile(p.ProfileID)
	e.mu.Unlock()
	if old != nil {
		switch {
		case !mine(old.Owner, c.who):
			return nil, refuse("NOT_FOUND")
		case old.Revision != p.Revision:
			return nil, refuseWith("STALE_REVISION", map[string]any{"revision": old.Revision})
		case busy && protects(old.Profile) != protects(p.Profile):
			return nil, &agentapi.Error{Code: "CONFLICT", Params: map[string]any{"reason": "PROFILE_IN_USE"}, NextAction: "policy.preview"}
		}
		p.Owner, p.CreatedAt = old.Owner, old.CreatedAt
	}
	p.Revision++
	return e.putProfile(p), nil
}

func (e *Engine) putProfile(p storage.Profile) *change {
	return &change{result: p.Profile, bump: true, events: []string{"profiles.changed", "exits.changed"}, audit: "profile-saved",
		db: func(tx *storage.Tx) { tx.PutProfile(p) }, apply: func(m *model) { m.profiles[p.ProfileID] = &p }}
}

func (e *Engine) profilesClone(c *call) (*change, *agentapi.Error) {
	var req contracts.ProfilesCloneRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	old, err := e.ownProfile(c, req.ProfileID)
	if err != nil {
		return nil, err
	}
	p := storage.Profile{Profile: old.Profile, Owner: old.Owner, CreatedAt: e.now()}
	p.ProfileID, p.DisplayName, p.Revision, p.Managed = randomID("profile"), exits.CleanLabel(req.DisplayName), 1, nil
	p.AllowedExitIDs = slices.Clone(p.AllowedExitIDs)
	// Two profiles that start by themselves would compete with each other.
	p.AutoConnect.OnLogin, p.AutoConnect.OnUntrustedWifi = false, false
	if p.DisplayName == "" {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "displayName"})
	}
	if field := e.below(p.Profile, false); field != "" {
		return nil, tooLow(field)
	}
	return e.putProfile(p), nil
}

func (e *Engine) profilesRemove(c *call) (*change, *agentapi.Error) {
	var req contracts.ProfilesRemoveRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	p, err := e.ownProfile(c, req.ProfileID)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	busy := e.m.usesProfile(req.ProfileID)
	e.mu.Unlock()
	switch {
	case locked(p):
		return nil, refuse(ReasonManaged)
	case busy:
		return nil, because("CONFLICT", "PROFILE_IN_USE")
	case e.awaited(req.ProfileID):
		return nil, e.waits(c.who)
	}
	return &change{bump: true, erases: true, events: []string{"profiles.changed", "exits.changed"}, audit: "profile-removed",
		db: func(tx *storage.Tx) { tx.DeleteProfile(req.ProfileID) }, apply: func(m *model) { delete(m.profiles, req.ProfileID) }}, nil
}

func (e *Engine) preferencesPatch(c *call) (*change, *agentapi.Error) {
	e.mu.Lock()
	old := e.m.prefsOf(c.who.UID)
	e.mu.Unlock()
	n := copyOf(old)
	// Only the fields that were sent change. null clears one.
	if json.Unmarshal(c.raw, &n) != nil {
		return nil, refuse("INVALID_REQUEST")
	}
	if s := n.SpeedServer; s != nil && !(speed.Server{Kind: s.Kind, URL: s.URL}).Valid() {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "speedServer"})
	}
	if n.ExitIPVerifierURL != nil && !verify.ValidURL(*n.ExitIPVerifierURL) {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "exitIpVerifierUrl"})
	}
	if n.LocalModelURL != nil && !advice.ValidURL(*n.LocalModelURL) {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "localModelUrl"})
	}
	if n.LocalModelName != nil && !advice.ValidName(*n.LocalModelName) {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "localModelName", "reason": "MODEL_NAME"})
	}
	if n.ResolverID != nil {
		if _, ok := resolver.LookupProvider(*n.ResolverID); !ok {
			return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "resolverId"})
		}
	}
	return e.setPreferences(c.who, old, n)
}

// copyOf is p with values of its own. JSON is read into the place that a pointer
// names. Without a copy that would be the value in use, and a change would take
// effect before anybody had looked at it, also one that is refused.
func copyOf(p contracts.Preferences) (out contracts.Preferences) {
	b, _ := json.Marshal(p) // plain data, cannot fail
	_ = json.Unmarshal(b, &out)
	return out
}

// ownPreferences belong to one account. Nobody else sees or uses them. Whoever
// chooses the model gets the facts about the exits of the one who asks, and
// writes the text that person reads.
type ownPreferences struct {
	ModelURL  *string `json:"modelUrl,omitempty"`
	ModelName *string `json:"modelName,omitempty"`
	Home      *string `json:"home,omitempty"` // the place this person calls home
	// Speed is whom this person measures with. It says something about them.
	Speed *contracts.SpeedServer `json:"speed,omitempty"`
}

func ownOf(p contracts.Preferences) ownPreferences {
	return ownPreferences{p.LocalModelURL, p.LocalModelName, p.HomeLocationID, p.SpeedServer}
}

// shared is p without what belongs to one account.
func shared(p contracts.Preferences) contracts.Preferences {
	p.LocalModelURL, p.LocalModelName, p.HomeLocationID, p.SpeedServer = nil, nil, nil, nil
	return p
}

// setPreferences stores what everybody shares and what belongs to this account
// apart from each other.
func (e *Engine) setPreferences(who agentapi.Caller, old, n contracts.Preferences) (*change, *agentapi.Error) {
	uid := who.UID
	if val(old.ExitIPVerifierURL) != val(n.ExitIPVerifierURL) {
		if err := e.controlVerifier(who); err != nil {
			return nil, err
		}
	}
	was, is, all := ownOf(old), ownOf(n), shared(n)
	other := val(was.ModelURL) != val(is.ModelURL) || val(was.ModelName) != val(is.ModelName)
	onlyOwn := !reflect.DeepEqual(was, is) && reflect.DeepEqual(all, shared(old))
	e.mu.Lock()
	own := maps.Clone(e.m.own)
	e.mu.Unlock()
	if own == nil {
		own = map[string]ownPreferences{}
	}
	if own[uid] = is; is == (ownPreferences{}) {
		delete(own, uid)
	}
	silent := old.AuditLog && !n.AuditLog // the log is switched off, so nothing of it stays
	ch := &change{result: n, bump: true, audit: "settings-changed", erases: silent,
		db: func(tx *storage.Tx) {
			tx.PutSetting("preferences", all)
			tx.PutSetting("own-preferences", own)
			if silent {
				tx.ForgetRecord()
			}
		},
		apply: func(m *model) { m.prefs, m.own = all, own },
		extra: func(send publisher) {
			everybody := e.everybodysPreferences()
			send("preferences.changed", personal(func(to string) any {
				if onlyOwn && to != uid {
					return nil // nobody else has to know
				}
				return everybody(to)
			}))
		}}
	if silent || onlyOwn { // everybody can read the log
		ch.audit = ""
	}
	ch.after = func() { // a running question was asked for the old choice
		if other {
			e.models.of(uid).setting.withdraw()
		}
		if !reflect.DeepEqual(was.Speed, is.Speed) {
			e.stopSpeed(uid)
		}
		if val(old.ExitIPVerifierURL) != val(n.ExitIPVerifierURL) {
			e.co.consent.withdraw()
			e.later(e.verifierChanged)
		}
	}
	if val(old.ResolverID) != val(n.ResolverID) {
		if err := e.changeProvider(who, ch, old, n); err != nil {
			return nil, err
		}
	}
	return ch, nil
}

// everybodysPreferences tells each account the shared preferences together with
// its own. It is used while mu is held.
func (e *Engine) everybodysPreferences() personal {
	return func(uid string) any { return e.m.prefsOf(uid) }
}

// changeProvider moves a running connection to another DNS provider. When that
// does not work, the old one stays and the setting goes back with it.
func (e *Engine) changeProvider(who agentapi.Caller, ch *change, old, n contracts.Preferences) *agentapi.Error {
	t, busy, on := e.active()
	if busy {
		return &agentapi.Error{Code: "BUSY", Retryable: true}
	}
	if !on || !t.local() {
		return nil
	}
	if err := e.control(who); err != nil {
		return err
	}
	if n.ResolverID == nil {
		return because("CONFLICT", "PROVIDER_IN_USE")
	}
	t.resolver = *n.ResolverID
	op := e.newOp("policy-apply")
	ch.op = &op
	ch.job = &job{op: op.OperationID, gen: uint64(op.Generation), run: e.reconnect(op.OperationID, t, &hooks{failed: func() <-chan struct{} { return e.keepPreference(old) }})}
	return nil
}

// keepPreference puts the DNS provider back after the new one did not work.
func (e *Engine) keepPreference(old contracts.Preferences) (stored <-chan struct{}) {
	return e.amend("preferences.changed", func(m *model) (any, func(*storage.Tx)) {
		m.prefs.ResolverID = old.ResolverID
		p := m.prefs
		return e.everybodysPreferences(), func(tx *storage.Tx) { tx.PutSetting("preferences", p) }
	})
}

// amend is a change the agent makes by itself: the way back from something that
// did not work, or the end of something that was limited in time.
func (e *Engine) amend(event string, f func(m *model) (data any, db func(*storage.Tx))) (stored <-chan struct{}) {
	done := make(chan struct{})
	e.bg(func() { // the coordinator must not wait for a request that waits for it
		defer close(done)
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		e.mu.Lock()
		data, db := f(&e.m)
		e.m.revision++
		rev := e.m.revision
		e.refresh()
		if event != "" {
			e.publish(nil, event, data)
		}
		e.mu.Unlock()
		_ = e.store(func(tx *storage.Tx) error {
			db(tx)
			tx.PutSetting("revision", rev)
			return nil
		})
	})
	return done
}

func (e *Engine) resolverSetUpstream(c *call) (*change, *agentapi.Error) {
	var req contracts.ResolverSetUpstreamRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if _, ok := resolver.LookupProvider(req.ResolverID); !ok {
		return nil, refuseWith("NOT_FOUND", map[string]any{"field": "resolverId"})
	}
	e.mu.Lock()
	old := e.m.prefsOf(c.who.UID)
	e.mu.Unlock()
	n := old
	n.ResolverID = &req.ResolverID
	ch, err := e.setPreferences(c.who, old, n)
	if err != nil {
		return nil, err
	}
	ch.result = func(rev int64) any { return newRevision{rev} }
	return ch, nil
}

func (e *Engine) networksList(*call) (any, *agentapi.Error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := contracts.NetworksListResponse{Items: []contracts.NetworksListResponseItemsItem{}}
	for _, n := range slices.Backward(e.m.networks) {
		kind := n.Kind
		if kind != "wifi" && kind != "wired" {
			kind = "other"
		}
		out.Items = append(out.Items, contracts.NetworksListResponseItemsItem{NetworkID: n.ID, Label: opt(n.Label), Kind: kind, Current: n.ID == e.m.network.ID})
	}
	return out, nil
}

// lists are the active lists together with the names a person blocks. change
// tries out one category before it is kept.
func (e *Engine) lists(category string, on *bool, x *dns.Index, personal map[string]storage.PersonalRule) map[string]*dns.Index {
	l := e.lib.ActiveWith(category, on, x)
	wanted := e.lib.Record(dns.Personal).Enabled
	if category == dns.Personal && on != nil {
		wanted = *on
	}
	if wanted && len(personal) > 0 {
		var b dns.Builder
		for _, r := range personal {
			b.Add(r.Domain, r.IncludeSubdomains)
		}
		l[dns.Personal] = b.Build()
	}
	return l
}

func (e *Engine) activeLists() map[string]*dns.Index { return e.lists("", nil, nil, e.personal()) }

func (e *Engine) personal() map[string]storage.PersonalRule {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.m.personal)
}

type exceptionDoc struct {
	Domain     string   `json:"domain"`
	Below      bool     `json:"below"`
	Categories []string `json:"categories"`
}

func exceptionsOf(leases map[string]storage.Lease) []dns.Exception {
	var out []dns.Exception
	for _, l := range leases {
		if d, ok := readException(l); ok {
			out = append(out, dns.Exception{ID: l.ID, Domain: d.Domain, Below: d.Below, Categories: d.Categories, Until: l.ExpiresAt})
		}
	}
	slices.SortFunc(out, func(a, b dns.Exception) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func readException(l storage.Lease) (exceptionDoc, bool) {
	var d exceptionDoc
	ok := l.Kind == leaseException && json.Unmarshal(l.Doc, &d) == nil
	return d, ok
}

// apply hands new rules to the running resolver before they are stored. If the
// database refuses, undo puts the old ones back.
func (e *Engine) applyRules(ch *change, lists map[string]*dns.Index, ex []dns.Exception, back func() (map[string]*dns.Index, []dns.Exception)) *agentapi.Error {
	if !e.o.Resolver.Running() {
		return nil
	}
	if err := e.o.Resolver.SetRules(e.ctx, lists, ex); err != nil {
		return &agentapi.Error{Code: "DNS_UNAVAILABLE", Params: map[string]any{"reason": dnsDetail(err)}, Retryable: true, Cause: err}
	}
	prev := ch.undo
	ch.undo = func() {
		l, x := back()
		_ = e.o.Resolver.SetRules(e.ctx, l, x)
		if prev != nil {
			prev()
		}
	}
	return nil
}

func (e *Engine) before() (map[string]*dns.Index, []dns.Exception) {
	return e.activeLists(), e.exceptions()
}

func (e *Engine) filtersList(*call) (any, *agentapi.Error) {
	e.mu.Lock()
	n, by, id := len(e.m.personal), e.m.answeredBy, e.m.prefs.ResolverID
	e.mu.Unlock()
	out := contracts.FiltersListResponse{ResolverID: id, AnsweredBy: by, Providers: []contracts.FiltersListResponseProvidersItem{}}
	for _, c := range []string{dns.Ads, dns.Trackers, dns.Phishing, dns.Malware, dns.Personal} {
		out.Categories = append(out.Categories, e.lib.Category(c, n, e.now()))
	}
	for _, p := range resolver.Catalog() {
		out.Providers = append(out.Providers, contracts.FiltersListResponseProvidersItem{ResolverID: p.ID, Name: p.DisplayName, PolicyURL: p.PolicyURL,
			// Inside a tunnel the provider sees the address of the exit instead.
			Sees: []string{"REQUESTED_NAMES", "ADDRESS_THE_REQUEST_COMES_FROM"}})
	}
	return out, nil
}

func (e *Engine) filtersSetCategory(c *call) (*change, *agentapi.Error) {
	var req contracts.FiltersSetCategoryRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	if req.Enabled && req.Category != dns.Personal && !e.lib.Usable(req.Category) {
		return nil, &agentapi.Error{Code: "CONFLICT", Params: map[string]any{"reason": "LIST_NEEDED"}, NextAction: "filters.update"}
	}
	on := map[string]bool{req.Category: req.Enabled}
	if err := e.controlFilters(c.who, on); err != nil {
		return nil, err
	}
	ch := e.switchFilters(on)
	if err := e.applyRules(ch, e.lists(req.Category, &req.Enabled, nil, e.personal()), e.exceptions(), e.before); err != nil {
		return nil, err
	}
	n := len(e.personal())
	ch.result = func(int64) any {
		x := e.lib.Category(req.Category, n, e.now())
		x.Enabled = req.Enabled
		return x
	}
	return ch, nil
}

// switchFilters stores which categories are on.
func (e *Engine) switchFilters(on map[string]bool) *change {
	recs := map[string]filters.Record{}
	for c, v := range on {
		r := e.lib.Record(c)
		r.Enabled = v
		recs[c] = r
	}
	return &change{bump: true, events: []string{"filters.changed"}, audit: "filters-changed",
		db: func(tx *storage.Tx) {
			for c, r := range recs {
				tx.PutFilter(c, r)
			}
		},
		apply: func(*model) {
			for c, r := range recs {
				e.lib.SetRecord(c, r)
			}
		}}
}

const maxException = 24 * 60 // minutes

func (e *Engine) exceptionsList(c *call) (any, *agentapi.Error) {
	var req contracts.ExceptionsListRequest
	_ = json.Unmarshal(c.raw, &req)
	e.mu.Lock()
	defer e.mu.Unlock()
	all := []contracts.Exception{}
	for _, l := range e.m.leases {
		if d, ok := readException(l); ok && leaseLeft(l, e.now(), e.mono()) > 0 {
			all = append(all, showException(l, d))
		}
	}
	key := func(x contracts.Exception) string { return x.CreatedAt + " " + x.ID }
	slices.SortFunc(all, func(a, b contracts.Exception) int { return cmp.Compare(key(a), key(b)) })
	items, next := page(all, key, req.Cursor, req.Limit, pageRules)
	return contracts.ExceptionsListResponse{Items: items, NextCursor: next}, nil
}

func showException(l storage.Lease, d exceptionDoc) contracts.Exception {
	return contracts.Exception{ID: l.ID, Domain: d.Domain, IncludeSubdomains: d.Below, Categories: d.Categories, CreatedAt: stamp(l.CreatedAt), ExpiresAt: stamp(l.ExpiresAt)}
}

func (e *Engine) exceptionsAdd(c *call) (*change, *agentapi.Error) {
	var req contracts.ExceptionsAddRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	name, ok := ruleName(req.Domain)
	switch {
	case !ok:
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "domain"})
	case len(req.Categories) == 0:
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "categories"})
	case req.Minutes > maxException:
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "minutes", "maximum": maxException})
	}
	d := exceptionDoc{Domain: name, Below: req.IncludeSubdomains, Categories: slices.Compact(slices.Sorted(slices.Values(req.Categories)))}
	l := e.newLease(leaseException, c.who.UID, d, time.Duration(req.Minutes)*time.Minute)
	ch := &change{result: showException(l, d), bump: true, events: []string{"filters.changed"}, audit: "exception-added",
		db: func(tx *storage.Tx) { tx.PutLease(l) }, apply: func(m *model) { m.leases[l.ID] = l }, after: e.jobs.poke}
	next := append(e.exceptions(), dns.Exception{ID: l.ID, Domain: d.Domain, Below: d.Below, Categories: d.Categories, Until: l.ExpiresAt})
	if err := e.applyRules(ch, e.activeLists(), next, e.before); err != nil {
		return nil, err
	}
	return ch, nil
}

// ruleName accepts a name, or the address of a page a person pasted. A whole
// ending like "com" is refused.
func ruleName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s, _, _ = strings.Cut(rest, "/")
		s, _, _ = strings.Cut(s, ":")
	}
	name, err := dns.Normalize(s)
	if err != nil || !strings.Contains(name, ".") || dns.SharedSuffix(name) {
		return "", false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return "", false
	}
	return name, true
}

func (e *Engine) exceptionsRemove(c *call) (*change, *agentapi.Error) {
	var req contracts.ExceptionsRemoveRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	e.mu.Lock()
	l, ok := e.m.leases[req.ID]
	e.mu.Unlock()
	if !ok || l.Kind != leaseException {
		return nil, refuse("NOT_FOUND")
	}
	ch := &change{bump: true, events: []string{"filters.changed"}, audit: "exception-removed", erases: true,
		db: func(tx *storage.Tx) { tx.DeleteLease(l.ID) }, apply: func(m *model) { delete(m.leases, l.ID) }}
	next := slices.DeleteFunc(e.exceptions(), func(x dns.Exception) bool { return x.ID == l.ID })
	if err := e.applyRules(ch, e.activeLists(), next, e.before); err != nil {
		return nil, err
	}
	return ch, nil
}

func (e *Engine) personalRulesList(c *call) (any, *agentapi.Error) {
	var req contracts.PersonalRulesListRequest
	_ = json.Unmarshal(c.raw, &req)
	all := []contracts.PersonalRulesListResponseItemsItem{}
	for _, r := range e.personal() {
		all = append(all, contracts.PersonalRulesListResponseItemsItem{ID: r.ID, Domain: r.Domain, IncludeSubdomains: r.IncludeSubdomains, CreatedAt: stamp(r.CreatedAt)})
	}
	key := func(r contracts.PersonalRulesListResponseItemsItem) string { return r.Domain }
	slices.SortFunc(all, func(a, b contracts.PersonalRulesListResponseItemsItem) int { return cmp.Compare(key(a), key(b)) })
	items, next := page(all, key, req.Cursor, req.Limit, pageRules)
	return contracts.PersonalRulesListResponse{Items: items, NextCursor: next}, nil
}

const maxPersonal = 10_000

func (e *Engine) personalRulesAdd(c *call) (*change, *agentapi.Error) {
	var req contracts.PersonalRulesAddRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	name, ok := ruleName(req.Domain)
	if !ok {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "domain"})
	}
	have := e.personal()
	r := storage.PersonalRule{ID: randomID("rule"), Domain: name, CreatedAt: e.now()}
	for _, old := range have {
		if old.Domain != name {
			continue
		}
		if old.IncludeSubdomains == req.IncludeSubdomains {
			return nil, because("CONFLICT", "ALREADY_THERE")
		}
		r = old // there is one rule for each name, so this one changes
	}
	if _, there := have[r.ID]; !there && len(have) >= maxPersonal {
		return nil, because("CONFLICT", "TOO_MANY")
	}
	r.IncludeSubdomains = req.IncludeSubdomains
	have[r.ID] = r
	return e.changePersonal(have, &change{
		result: contracts.PersonalRulesAddResponse{ID: r.ID, Domain: r.Domain, IncludeSubdomains: r.IncludeSubdomains, CreatedAt: stamp(r.CreatedAt)},
		audit:  "personal-rule-added", db: func(tx *storage.Tx) { tx.PutPersonalRule(r) }, apply: func(m *model) { m.personal[r.ID] = r }})
}

func (e *Engine) personalRulesRemove(c *call) (*change, *agentapi.Error) {
	var req contracts.PersonalRulesRemoveRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	have := e.personal()
	if _, ok := have[req.ID]; !ok {
		return nil, refuse("NOT_FOUND")
	}
	delete(have, req.ID)
	return e.changePersonal(have, &change{audit: "personal-rule-removed", db: func(tx *storage.Tx) { tx.DeletePersonalRule(req.ID) }, apply: func(m *model) { delete(m.personal, req.ID) }, after: e.erased})
}

func (e *Engine) changePersonal(next map[string]storage.PersonalRule, ch *change) (*change, *agentapi.Error) {
	ch.bump, ch.events = true, []string{"filters.changed"}
	if err := e.applyRules(ch, e.lists("", nil, nil, next), e.exceptions(), e.before); err != nil {
		return nil, err
	}
	return ch, nil
}

// dnsExplain says why a name opens or does not. It looks at the rules of this
// computer and asks nobody, and the name is not kept anywhere.
func (e *Engine) dnsExplain(c *call) (any, *agentapi.Error) {
	var req contracts.DNSExplainRequest
	if aerr := c.read(&req); aerr != nil {
		return nil, aerr
	}
	name, err := dns.Normalize(req.Name)
	if err != nil {
		return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "name"})
	}
	e.mu.Lock()
	by, filtering, rev, res := e.m.answeredBy, e.m.filtering, e.m.revision, e.m.prefs.ResolverID
	e.mu.Unlock()
	out := contracts.DnsExplanation{Name: name, Decision: "unknown", PolicyRevision: rev, ReasonCodes: []string{}}
	switch by {
	case "gateway":
		// The gateway decides with its own lists, which are not here.
		out.ReasonCodes = append(out.ReasonCodes, "ANSWERED_BY_GATEWAY")
		return out, nil
	case "tunnel":
		out.ReasonCodes = append(out.ReasonCodes, "ANSWERED_BY_EXIT")
		return out, nil
	}
	if filtering {
		out.Resolver = res
	} else {
		out.ReasonCodes = append(out.ReasonCodes, "FILTERS_OFF") // what would happen
	}
	p := dns.NewPolicy(e.activeLists(), e.exceptions())
	v := p.Decide(dns.AppendKey(nil, name), e.now())
	out.Decision = "allowed"
	if v.Blocked {
		out.Decision = "blocked"
	}
	if v.Category == "" {
		out.ReasonCodes = append(out.ReasonCodes, "NO_RULE")
		return out, nil
	}
	if v.Category != dns.CheckCategory {
		out.Category = &v.Category
	}
	if rule, below, ok := v.Rule(); ok {
		if below {
			rule = "*." + rule
			out.ReasonCodes = append(out.ReasonCodes, "RULE_COVERS_SUBDOMAINS")
		}
		out.MatchedRule = &rule
	}
	if v.Category == dns.Personal {
		out.ReasonCodes = append(out.ReasonCodes, "PERSONAL_RULE")
	} else if src, version := e.lib.Source(v.Category); src != "" {
		out.ListSource, out.ListVersion = &src, opt(version)
	}
	if v.Exception != nil {
		out.ExceptionID = &v.Exception.ID
		out.ReasonCodes = append(out.ReasonCodes, "EXCEPTION")
	}
	if v.Powerless != nil {
		// An exception exists and does not help here. Say so, or it looks broken.
		out.ExceptionID = &v.Powerless.ID
		out.ReasonCodes = append(out.ReasonCodes, "EXCEPTION_DOES_NOT_COVER_CATEGORY")
	}
	return out, nil
}
