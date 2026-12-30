package netstate

import (
	"encoding/binary"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/idna"
)

// MaxSlots limits how many different profiles can run at once. Each one has
// its own resolver, and external ones their own namespace.
const MaxSlots = 30

// Mode is the path a device's traffic takes.
type Mode string

const (
	// ModeHome filters names and leaves through the home connection.
	ModeHome Mode = "HOME_GATEWAY"
	// ModeExit leaves only through a second tunnel. Without it there is no way out.
	ModeExit Mode = "GATEWAY_EXIT"
	// ModeDNSOnly answers name lookups and forwards nothing.
	ModeDNSOnly Mode = "DNS_ONLY"
	// ModeServer is the exit role: devices leave through this server.
	ModeServer Mode = "EXIT_SERVER"
)

// Categories in order of priority. Malware can never be excepted.
var Categories = []string{"malware", "phishing", "trackers", "ads"}

// Profile is one path with its filters.
type Profile struct {
	ID      string   `json:"id"`
	Slot    int      `json:"slot"`
	Mode    Mode     `json:"mode"`
	ExitID  string   `json:"exitId,omitempty"`
	Filters []string `json:"filters"`
	// Combined asks for every protection at once and locks all exceptions.
	Combined bool `json:"combined,omitempty"`
}

// Group is a set of devices that share a profile.
type Group struct {
	ID        string `json:"id"`
	ProfileID string `json:"profileId"`
}

// Rule is one narrow way from a group to a device on the local network.
type Rule struct {
	ID          string     `json:"id"`
	GroupID     string     `json:"groupId"`
	Destination netip.Addr `json:"destination"`
	Service     Port       `json:"service"`
	Reason      string     `json:"reason"`
	ExpiresAt   *time.Time `json:"expiresAt"`
}

// Exception lets one name through a filter for a limited time.
type Exception struct {
	ID        string    `json:"id"`
	Domain    string    `json:"domain"`
	Category  string    `json:"category"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// Policy is one complete version of what the machine should do. It never holds
// a secret and it is never edited in place: a change makes a new version.
type Policy struct {
	SchemaVersion int               `json:"schemaVersion"`
	Revision      uint64            `json:"revision"`
	Profiles      []Profile         `json:"profiles"`
	Groups        []Group           `json:"groups"`
	Members       map[string]string `json:"members,omitempty"` // device to group, when moved after joining
	Rules         []Rule            `json:"rules"`
	Exceptions    []Exception       `json:"exceptions"`
	Blocked       []string          `json:"blocked"` // the owner's own blocked names
	Upstream      *Upstream         `json:"upstream,omitempty"`
	// Verifier is a web address the owner chose to ask which address websites
	// see. Empty means that nobody outside is asked.
	Verifier string `json:"verifier,omitempty"`
}

// PeerState says what a device may do.
type PeerState string

const (
	// PeerPending may complete a handshake and confirm itself, nothing else.
	PeerPending PeerState = "pending"
	PeerActive  PeerState = "active"
)

// Peer is a device the tunnel accepts.
type Peer struct {
	ID        string     `json:"id"`
	PublicKey string     `json:"publicKey"`
	Address4  netip.Addr `json:"address4"`
	Address6  netip.Addr `json:"address6"`
	GroupID   string     `json:"groupId"`
	State     PeerState  `json:"state"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"` // of an invitation or a guest
}

// ProfileByID returns the profile or nil.
func (p *Policy) ProfileByID(id string) *Profile {
	for i := range p.Profiles {
		if p.Profiles[i].ID == id {
			return &p.Profiles[i]
		}
	}
	return nil
}

// GroupByID returns the group or nil.
func (p *Policy) GroupByID(id string) *Group {
	for i := range p.Groups {
		if p.Groups[i].ID == id {
			return &p.Groups[i]
		}
	}
	return nil
}

// GroupOf returns the group a device belongs to under this policy.
func (p *Policy) GroupOf(peer Peer) string {
	if g, ok := p.Members[peer.ID]; ok {
		return g
	}
	return peer.GroupID
}

// ProfileOf returns the profile a device follows, or nil when it has none. No
// profile means no access.
func (p *Policy) ProfileOf(peer Peer) *Profile {
	g := p.GroupByID(p.GroupOf(peer))
	if g == nil {
		return nil
	}
	return p.ProfileByID(g.ProfileID)
}

// InUse lists the profiles at least one group follows, in slot order. Only
// those get a resolver, a namespace and rules.
func (p *Policy) InUse() []Profile {
	var out []Profile
	for _, pr := range p.Profiles {
		if slices.ContainsFunc(p.Groups, func(g Group) bool { return g.ProfileID == pr.ID }) {
			out = append(out, pr)
		}
	}
	slices.SortFunc(out, func(a, b Profile) int { return a.Slot - b.Slot })
	return out
}

// Protection orders paths by how much they hide. Going down needs a decision
// by a person, never a timeout.
func (m Mode) Protection() int {
	switch m {
	case ModeExit:
		return 2
	case ModeHome, ModeServer:
		return 1
	}
	return 0
}

// SamePath reports whether two profiles send traffic the same way.
func (pr Profile) SamePath(o Profile) bool {
	return pr.Slot == o.Slot && pr.Mode == o.Mode && pr.ExitID == o.ExitID && pr.Combined == o.Combined
}

// DefaultPolicy is what a new machine starts with. Only filters that have a
// real list are on.
func DefaultPolicy(role Role, ready []string) Policy {
	p := Policy{SchemaVersion: SchemaVersion, Revision: 1, Rules: []Rule{}, Exceptions: []Exception{}, Blocked: []string{}}
	filters := []string{}
	for _, c := range Categories {
		if slices.Contains(ready, c) {
			filters = append(filters, c)
		}
	}
	if role == RoleExit {
		p.Profiles = []Profile{{ID: "server", Slot: 1, Mode: ModeServer, Filters: filters}}
		p.Groups = []Group{{ID: "devices", ProfileID: "server"}}
		return p
	}
	p.Profiles = []Profile{{ID: "home", Slot: 1, Mode: ModeHome, Filters: filters}}
	p.Groups = []Group{{ID: "home", ProfileID: "home"}}
	return p
}

// Clone returns a deep copy, so a draft never changes the running version.
func (p Policy) Clone() Policy {
	c := p
	c.Profiles = slices.Clone(p.Profiles)
	for i := range c.Profiles {
		c.Profiles[i].Filters = slices.Clone(c.Profiles[i].Filters)
	}
	c.Groups = slices.Clone(p.Groups)
	c.Rules = slices.Clone(p.Rules)
	c.Exceptions = slices.Clone(p.Exceptions)
	c.Blocked = slices.Clone(p.Blocked)
	if p.Members != nil {
		c.Members = make(map[string]string, len(p.Members))
		for k, v := range p.Members {
			c.Members[k] = v
		}
	}
	if p.Upstream != nil {
		u := *p.Upstream
		u.Servers = slices.Clone(u.Servers)
		c.Upstream = &u
	}
	return c
}

// WithoutExpired drops rules and exceptions whose time has passed. Uncertain
// means expired: a clock that jumped back must not revive anything, so callers
// pass the latest time they have ever seen.
func (p Policy) WithoutExpired(now time.Time) Policy {
	c := p.Clone()
	c.Rules = slices.DeleteFunc(c.Rules, func(r Rule) bool { return r.ExpiresAt != nil && !now.Before(*r.ExpiresAt) })
	c.Exceptions = slices.DeleteFunc(c.Exceptions, func(e Exception) bool { return !now.Before(e.ExpiresAt) })
	return c
}

// NextExpiry returns when the next rule or exception ends.
func (p *Policy) NextExpiry() (time.Time, bool) {
	var next time.Time
	take := func(t time.Time) {
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}
	for _, r := range p.Rules {
		if r.ExpiresAt != nil {
			take(*r.ExpiresAt)
		}
	}
	for _, e := range p.Exceptions {
		take(e.ExpiresAt)
	}
	return next, !next.IsZero()
}

// CanonicalDomain returns the ASCII form of a name, or false when the text is
// not a host name.
func CanonicalDomain(s string) (string, bool) {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	if s == "" || len(s) > 253 {
		return "", false
	}
	a, err := idna.Lookup.ToASCII(s)
	if err != nil || !dnsName.MatchString(a) {
		return "", false
	}
	return a, true
}

// Validate checks a policy against the host. exits tells which exits exist.
func (p *Policy) Validate(h Host, exits map[string]Exit) error {
	if p.SchemaVersion != SchemaVersion {
		return invalid("policy schema version %d", p.SchemaVersion)
	}
	ids, slots := map[string]bool{}, map[int]bool{}
	for _, pr := range p.Profiles {
		if !ValidID(pr.ID) || ids[pr.ID] {
			return invalid("profile id")
		}
		if pr.Slot < 1 || pr.Slot > MaxSlots || slots[pr.Slot] {
			return invalid("profile slot")
		}
		ids[pr.ID], slots[pr.Slot] = true, true
		if err := pr.validate(h, exits); err != nil {
			return err
		}
	}
	groups := map[string]bool{}
	for _, g := range p.Groups {
		if !ValidID(g.ID) || groups[g.ID] {
			return invalid("group id")
		}
		if !ids[g.ProfileID] {
			return invalid("group follows a profile that does not exist")
		}
		groups[g.ID] = true
	}
	for device, g := range p.Members {
		if !ValidID(device) || !groups[g] {
			return invalid("device belongs to a group that does not exist")
		}
	}
	seen := map[string]bool{}
	for _, r := range p.Rules {
		if !ValidID(r.ID) || seen[r.ID] {
			return invalid("rule id")
		}
		seen[r.ID] = true
		if !groups[r.GroupID] {
			return invalid("rule for a group that does not exist")
		}
		if !LocalTarget(h, r.Destination) {
			return invalid("rule destination must be one address on a private network")
		}
		if err := validPort(r.Service); err != nil {
			return err
		}
		if pr := p.ProfileByID(p.GroupByID(r.GroupID).ProfileID); pr.Combined || pr.Mode != ModeHome {
			return invalid("profile %s allows no access to the local network", pr.ID)
		}
	}
	for _, e := range p.Exceptions {
		if !ValidID(e.ID) || seen[e.ID] {
			return invalid("exception id")
		}
		seen[e.ID] = true
		if d, ok := CanonicalDomain(e.Domain); !ok || d != e.Domain {
			return invalid("exception name")
		}
		if e.Category == "malware" || !slices.Contains(Categories, e.Category) {
			return invalid("exception category")
		}
		if e.ExpiresAt.IsZero() {
			return invalid("exception needs an end")
		}
	}
	for _, d := range p.Blocked {
		if c, ok := CanonicalDomain(d); !ok || c != d {
			return invalid("blocked name")
		}
	}
	if p.Verifier != "" {
		if err := ValidVerifier(p.Verifier); err != nil {
			return err
		}
	}
	if p.Upstream != nil {
		// File paths come from root only. A policy from the daemon may not name one.
		if p.Upstream.CAFile != "" || p.Upstream.TrustAnchorFile != "" {
			return invalid("resolver files are set on the console")
		}
		return p.Upstream.Validate()
	}
	return nil
}

func (pr Profile) validate(h Host, exits map[string]Exit) error {
	for i, f := range pr.Filters {
		if !slices.Contains(Categories, f) || slices.Contains(pr.Filters[:i], f) {
			return invalid("filter category")
		}
	}
	switch pr.Mode {
	case ModeHome, ModeDNSOnly:
		if h.Role != RoleGateway || pr.ExitID != "" || pr.Combined {
			return invalid("profile %s mixes incompatible settings", pr.ID)
		}
		if pr.Mode == ModeDNSOnly && len(pr.Filters) == 0 {
			return invalid("a names-only profile needs a filter")
		}
	case ModeServer:
		if h.Role != RoleExit || pr.ExitID != "" || pr.Combined {
			return invalid("profile %s mixes incompatible settings", pr.ID)
		}
	case ModeExit:
		if h.Role != RoleGateway {
			return invalid("profile %s mixes incompatible settings", pr.ID)
		}
		if _, ok := exits[pr.ExitID]; !ok {
			return invalid("profile %s needs an exit", pr.ID)
		}
		if pr.Combined && len(pr.Filters) != len(Categories) {
			return invalid("combined protection needs every filter")
		}
	default:
		return invalid("profile mode")
	}
	return nil
}

// ValidVerifier accepts a plain https address without user, query or fragment.
// It is asked from inside an exit, so a private address makes no sense.
func ValidVerifier(text string) error {
	u, err := url.Parse(text)
	if err != nil || len(text) > 300 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return invalid("address service")
	}
	if a, err := netip.ParseAddr(u.Hostname()); err == nil && (a.IsPrivate() || !a.IsGlobalUnicast()) {
		return invalid("address service")
	}
	return nil
}

// ValidatePeers checks devices against the host and against each other.
func ValidatePeers(h Host, peers []Peer) error {
	ids, keys := map[string]bool{}, map[string]bool{}
	addrs := map[netip.Addr]bool{}
	for _, p := range peers {
		if !ValidID(p.ID) || ids[p.ID] {
			return invalid("device id")
		}
		if keys[p.PublicKey] {
			return invalid("two devices share a key")
		}
		if !h.deviceAddress(p.Address4, p.Address6) || addrs[p.Address4] || addrs[p.Address6] {
			return invalid("device address")
		}
		if p.State != PeerPending && p.State != PeerActive {
			return invalid("device state")
		}
		if p.State == PeerPending && p.ExpiresAt == nil {
			return invalid("a waiting device needs an end")
		}
		ids[p.ID], keys[p.PublicKey] = true, true
		addrs[p.Address4], addrs[p.Address6] = true, true
	}
	return nil
}

// DeviceIndex finds the place of an IPv4 or IPv6 tunnel address.
func (h Host) DeviceIndex(a netip.Addr) (int, bool) {
	var n uint32
	switch {
	case a.Is4() && h.Tunnel4.Contains(a):
		b, base := a.As4(), h.Tunnel4.Masked().Addr().As4()
		n = binary.BigEndian.Uint32(b[:]) - binary.BigEndian.Uint32(base[:])
	case a.Is6() && h.Tunnel6.Contains(a):
		b := a.As16()
		n = binary.BigEndian.Uint32(b[12:])
	default:
		return 0, false
	}
	i := int(n) - firstDevice
	v4, v6, ok := h.Device(i)
	return i, ok && (v4.Addr() == a || v6.Addr() == a)
}

// deviceAddress accepts only a matching pair from the device part of the range.
func (h Host) deviceAddress(v4, v6 netip.Addr) bool {
	i, ok := h.DeviceIndex(v4)
	j, ok6 := h.DeviceIndex(v6)
	return ok && ok6 && i == j && v4.Is4() && v6.Is6()
}
