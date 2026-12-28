package nethelper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

func addresses(p netstate.Peer) []netip.Addr { return []netip.Addr{p.Address4, p.Address6} }

// Hello describes the machine.
func (e *Engine) Hello() (Hello, error) {
	key, err := e.sys.TunnelKey()
	if err != nil {
		return Hello{}, wrap("INTERNAL", "key", err)
	}
	h := e.o.Host
	// The daemon learns the resolver but not where the console keeps files.
	h.Upstream.CAFile, h.Upstream.TrustAnchorFile = "", ""
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := Hello{Host: h, PublicKey: key, Policy: e.st.Policy.Clone(), Exits: e.exitsLocked()}
	for k := range e.revoked {
		out.Revoked = append(out.Revoked, k)
	}
	return out, nil
}

func (e *Engine) exitsLocked() []netstate.Exit {
	out := make([]netstate.Exit, 0, len(e.st.Exits))
	for _, x := range e.st.Exits {
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b netstate.Exit) int { return a.Slot - b.Slot })
	return out
}

// Status reads the machine. It takes no change lock, so it answers while a
// change is running.
func (e *Engine) Status(ctx context.Context) (Status, error) {
	v := e.view()
	st := Status{At: e.clock.Now().UTC(), RunID: e.runID, Drops: map[string]uint64{}, Health: []Health{}, Peers: []PeerStatus{}, Resolvers: []ResolverStats{}, Filters: []Filter{}}
	if err := e.sys.Observe(ctx, v, &st); err != nil {
		return Status{}, wrap("INTERNAL", "observe", err)
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	st.Revision = e.running.Revision
	intact := e.healthy && !e.foreign
	st.RulesIntact = &intact
	for _, p := range v.Policy.InUse() {
		h, ok := e.health[p.ID]
		if !ok {
			unknown := Finding{Status: "unknown"}
			h = Health{ProfileID: p.ID, Resolver: unknown, Filters: unknown, Upstream: unknown, Tunnel: unknown, Route: unknown, IPv4: unknown, IPv6: unknown}
		}
		h.Gate = gate(e.closed[p.Slot])
		st.Health = append(st.Health, h)
	}
	for _, c := range netstate.Categories {
		f, ok := e.st.Filters[c]
		if !ok {
			f = Filter{Category: c, State: "needs-download"}
		}
		st.Filters = append(st.Filters, f)
	}
	st.Exits, st.Held, st.LastSettled = e.exitsLocked(), slices.Clone(e.st.Held), e.st.LastSettled
	if p := e.pending; p != nil && !p.AppliedAt.IsZero() {
		st.Pending = &PendingStatus{ChangeID: p.ChangeID, Revision: p.Next.Revision, AppliedAt: p.AppliedAt, Remaining: max(0, p.deadline-e.clock.Mono())}
	}
	return st, nil
}

// Rules returns the exact rules for somebody who wants to read them.
func (e *Engine) Rules() RulesResult {
	v := e.view()
	out := RulesResult{Main: v.Main(), Namespaces: map[string]string{}}
	for _, p := range v.Policy.InUse() {
		if x, ok := v.Exits[p.ExitID]; ok && p.Mode == netstate.ModeExit {
			out.Namespaces[netstate.Namespace(x.Slot)] = v.Namespace(x)
		}
	}
	return out
}

// PrepareExit creates this machine's own key for a new exit. The other side
// needs the public part before it can answer with an address.
func (e *Engine) PrepareExit(id string) (KeyResult, error) {
	e.change.Lock()
	defer e.change.Unlock()
	if !netstate.ValidID(id) {
		return KeyResult{}, fail("INVALID_REQUEST", "exit")
	}
	e.mu.RLock()
	_, exists := e.st.Exits[id]
	e.mu.RUnlock()
	if exists {
		return KeyResult{}, fail("CONFLICT", "exit")
	}
	pub, err := e.sys.NewExitKey(id)
	if err != nil {
		return KeyResult{}, wrap("INTERNAL", "key", err)
	}
	return KeyResult{PublicKey: pub, Code: netstate.KeyCode(pub)}, nil
}

// SaveExit stores an exit. It does not carry traffic until a profile uses it.
func (e *Engine) SaveExit(a ExitSaveArgs) (netstate.Exit, error) {
	e.change.Lock()
	defer e.change.Unlock()
	x := a.Exit
	e.mu.RLock()
	st := e.st
	used := map[int]bool{}
	for id, o := range st.Exits {
		if id != x.ID {
			used[o.Slot] = true
		}
	}
	old, replacing := st.Exits[x.ID]
	inUse := slices.ContainsFunc(e.running.InUse(), func(p netstate.Profile) bool { return p.ExitID == x.ID })
	waiting := e.pending != nil
	e.mu.RUnlock()
	if waiting || inUse {
		return x, fail("BUSY", "exit-in-use")
	}
	if replacing {
		x.Slot = old.Slot
	} else {
		for x.Slot = 1; used[x.Slot]; x.Slot++ {
		}
	}
	if x.Slot > netstate.MaxSlots {
		return x, fail("CONFLICT", "too-many-exits")
	}
	if len(a.PrivateKey) > 0 {
		pub, err := e.sys.StoreExitKey(x.ID, a.PrivateKey, a.PresharedKey)
		if err != nil {
			return x, wrap("INVALID_REQUEST", "exit-key", err)
		}
		x.OwnKey = pub
	}
	if err := x.Validate(e.o.Host); err != nil {
		if len(a.PrivateKey) > 0 && !replacing {
			_ = e.sys.DropExitKey(x.ID)
		}
		return x, err
	}
	for _, o := range st.Exits {
		if o.ID != x.ID && o.PublicKey == x.PublicKey && o.OwnKey == x.OwnKey {
			return x, fail("CONFLICT", "exit")
		}
	}
	exits := make(map[string]netstate.Exit, len(st.Exits)+1)
	for k, o := range st.Exits {
		exits[k] = o
	}
	exits[x.ID] = x
	st.Exits = exits
	if err := e.files.write(fileState, st); err != nil {
		return x, storage(err)
	}
	e.mu.Lock()
	e.st = st
	e.mu.Unlock()
	e.publish(Event{Kind: "policy"})
	return x, nil
}

// RemoveExit deletes an exit that no profile names.
func (e *Engine) RemoveExit(id string) error {
	e.change.Lock()
	defer e.change.Unlock()
	e.mu.RLock()
	st := e.st
	named := slices.ContainsFunc(e.running.Profiles, func(p netstate.Profile) bool { return p.ExitID == id })
	_, exists := st.Exits[id]
	e.mu.RUnlock()
	if !exists {
		// A key prepared for an exit that never came.
		if netstate.ValidID(id) {
			_ = e.sys.DropExitKey(id)
		}
		return fail("NOT_FOUND", "exit")
	}
	if named {
		return fail("CONFLICT", "exit-in-use")
	}
	exits := map[string]netstate.Exit{}
	for k, o := range st.Exits {
		if k != id {
			exits[k] = o
		}
	}
	st.Exits = exits
	if err := e.files.write(fileState, st); err != nil {
		return storage(err)
	}
	e.mu.Lock()
	e.st = st
	e.mu.Unlock()
	if err := e.sys.DropExitKey(id); err != nil {
		return wrap("INTERNAL", "key", err)
	}
	e.publish(Event{Kind: "policy"})
	return nil
}

// ExitAddress asks the owner's chosen service what it sees.
func (e *Engine) ExitAddress(ctx context.Context, a ExitIPArgs) (ExitIP, error) {
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(a.URL) > 300 {
		return ExitIP{}, fail("INVALID_REQUEST", "address-service")
	}
	v := e.view()
	x, ok := v.Exits[a.ExitID]
	if !ok {
		return ExitIP{}, fail("NOT_FOUND", "exit")
	}
	if !slices.ContainsFunc(v.Policy.InUse(), func(p netstate.Profile) bool { return p.ExitID == a.ExitID }) {
		return ExitIP{}, fail("NOT_FOUND", "exit-not-in-use")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ip, err := e.sys.ExitAddress(ctx, v, x, u.String())
	if err != nil {
		return ExitIP{}, wrap("VERIFIER_UNREACHABLE", "", err)
	}
	return ip, nil
}

// PutFilter installs a filter list and puts it in force.
func (e *Engine) PutFilter(ctx context.Context, a FilterArgs) (Filter, error) {
	e.change.Lock()
	defer e.change.Unlock()
	if err := e.storeFilter(ctx, a, e.now()); err != nil {
		return Filter{}, err
	}
	e.mu.RLock()
	st := e.st
	f := e.st.Filters[a.Category]
	e.mu.RUnlock()
	if err := e.files.write(fileState, st); err != nil {
		return Filter{}, storage(err)
	}
	if err := e.sys.Resolvers(context.WithoutCancel(ctx), e.view()); err != nil {
		return Filter{}, wrap("DNS_UNAVAILABLE", "resolver-start", err)
	}
	e.poke()
	e.publish(Event{Kind: "policy"})
	return f, nil
}

// storeFilter keeps only real names. A list that shrinks to almost nothing is
// more likely a broken download than good news, so the old one stays.
func (e *Engine) storeFilter(ctx context.Context, a FilterArgs, now time.Time) error {
	if !slices.Contains(netstate.Categories, a.Category) {
		return fail("INVALID_REQUEST", "category")
	}
	seen := make(map[string]struct{}, len(a.Domains))
	names := make([]string, 0, len(a.Domains))
	for _, d := range a.Domains {
		c, ok := netstate.CanonicalDomain(d)
		if !ok || netstate.ReservedName(c) {
			continue
		}
		if _, dup := seen[c]; !dup {
			seen[c] = struct{}{}
			names = append(names, c)
		}
	}
	slices.Sort(names)
	e.mu.RLock()
	old := e.st.Filters[a.Category]
	e.mu.RUnlock()
	if old.State == "ready" && len(names) < old.Rules/10 {
		return fail("UPDATE_REJECTED", "list-shrank")
	}
	f := Filter{Category: a.Category, State: "needs-download", Source: clip(a.Source), License: clip(a.License), Version: clip(a.Version), UpdatedAt: now}
	if len(names) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
		f.State, f.Rules, f.Hash = "ready", len(names), hex.EncodeToString(sum[:])
	}
	if err := e.sys.WriteFilter(ctx, a.Category, names); err != nil {
		return wrap("INTERNAL", "filter", err)
	}
	e.mu.Lock()
	filters := map[string]Filter{}
	for k, v := range e.st.Filters {
		filters[k] = v
	}
	filters[a.Category] = f
	e.st.Filters = filters
	e.mu.Unlock()
	return nil
}

func clip(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 {
			return -1
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// RemoveAll takes everything of the project off the machine.
func (e *Engine) RemoveAll(ctx context.Context) error {
	e.change.Lock()
	defer e.change.Unlock()
	e.cancel("watchdog")
	e.cancel("expiry")
	e.cancel("peers")
	if e.stop != nil {
		e.stop()
	}
	if err := e.sys.Remove(context.WithoutCancel(ctx)); err != nil {
		return wrap("INTERNAL", "remove", err)
	}
	return nil
}
