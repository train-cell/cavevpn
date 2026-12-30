package changes

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Request is one change a person can ask for. There is no way to send rules or
// commands: every kind has its own few fields, and the rest must be absent.
type Request struct {
	Kind string `json:"kind"`

	ProfileID string        `json:"profileId,omitempty"`
	GroupID   string        `json:"groupId,omitempty"`
	DeviceID  string        `json:"deviceId,omitempty"`
	Name      string        `json:"name,omitempty"`
	Mode      netstate.Mode `json:"mode,omitempty"`
	ExitID    string        `json:"exitId,omitempty"`
	Filters   *[]string     `json:"filters,omitempty"`
	Combined  *bool         `json:"combined,omitempty"`

	RuleID      string         `json:"ruleId,omitempty"`
	Destination string         `json:"destination,omitempty"`
	Service     *netstate.Port `json:"service,omitempty"`
	Reason      string         `json:"reason,omitempty"`

	ExceptionID string `json:"exceptionId,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Category    string `json:"category,omitempty"`
	Minutes     int    `json:"minutes,omitempty"`
	// Permanent says aloud that a rule has no end. Without it a rule needs minutes.
	Permanent bool `json:"permanent,omitempty"`

	ResolverID string  `json:"resolverId,omitempty"`
	URL        *string `json:"url,omitempty"`
}

// maxMinutes keeps an exception temporary.
const maxMinutes = 7 * 24 * 60

// names are texts that take effect together with a change. An empty text
// removes the entry.
type names struct {
	Profiles map[string]string `json:"profiles,omitempty"`
	Groups   map[string]string `json:"groups,omitempty"`
}

// fields lists what each kind needs and may have. Anything else is refused, so
// a mistake is not applied halfway.
var fields = map[string]struct{ need, may string }{
	"profile.create":   {"name mode filters", "exitId combined"},
	"profile.update":   {"profileId", "name mode exitId filters combined"},
	"profile.delete":   {"profileId", ""},
	"group.create":     {"name profileId", ""},
	"group.delete":     {"groupId", ""},
	"group.profile":    {"groupId profileId", ""},
	"device.group":     {"deviceId groupId", ""},
	"rule.add":         {"groupId destination service reason", "minutes permanent"},
	"rule.remove":      {"ruleId", ""},
	"exception.add":    {"domain category minutes", ""},
	"exception.remove": {"exceptionId", ""},
	"block.add":        {"domain", ""},
	"block.remove":     {"domain", ""},
	"resolver.set":     {"resolverId", ""},
	"verifier.set":     {"url", ""},
}

func (r Request) present() []string {
	var out []string
	for name, on := range map[string]bool{
		"profileId": r.ProfileID != "", "groupId": r.GroupID != "", "deviceId": r.DeviceID != "", "name": r.Name != "", "mode": r.Mode != "",
		"exitId": r.ExitID != "", "filters": r.Filters != nil, "combined": r.Combined != nil, "ruleId": r.RuleID != "", "destination": r.Destination != "",
		"service": r.Service != nil, "reason": r.Reason != "", "exceptionId": r.ExceptionID != "", "domain": r.Domain != "", "category": r.Category != "",
		"minutes": r.Minutes != 0, "permanent": r.Permanent, "resolverId": r.ResolverID != "", "url": r.URL != nil,
	} {
		if on {
			out = append(out, name)
		}
	}
	return out
}

func refuse(code, detail string) error { return nethelper.Refuse(code, detail) }

func (r Request) check() error {
	f, ok := fields[r.Kind]
	if !ok {
		return refuse("INVALID_REQUEST", "kind")
	}
	need, may := strings.Fields(f.need), strings.Fields(f.may)
	have := r.present()
	for _, n := range need {
		if !slices.Contains(have, n) {
			return refuse("INVALID_REQUEST", n)
		}
	}
	for _, h := range have {
		if !slices.Contains(need, h) && !slices.Contains(may, h) {
			return refuse("INVALID_REQUEST", h)
		}
	}
	if r.Name != "" && !invite.ValidName(r.Name) {
		return refuse("INVALID_REQUEST", "name")
	}
	if r.Reason != "" && !invite.ValidName(r.Reason) {
		return refuse("INVALID_REQUEST", "reason")
	}
	if r.Minutes < 0 || r.Minutes > maxMinutes || r.Kind == "rule.add" && (r.Minutes > 0) == r.Permanent {
		return refuse("INVALID_REQUEST", "minutes")
	}
	return nil
}

// state is what a request is applied to.
type state struct {
	host    netstate.Host
	policy  netstate.Policy
	devices []gatewaystore.Device
	now     time.Time

	profileNames, groupNames map[string]string
}

// next builds the policy a request leads to. It only edits a copy.
func (r Request) next(s state) (netstate.Policy, names, error) {
	p := s.policy.Clone()
	p.Revision++
	n := names{Profiles: map[string]string{}, Groups: map[string]string{}}
	if err := r.check(); err != nil {
		return p, n, err
	}
	profile := p.ProfileByID(r.ProfileID)
	group := p.GroupByID(r.GroupID)
	if r.ProfileID != "" && profile == nil {
		return p, n, refuse("NOT_FOUND", "profile")
	}
	if r.GroupID != "" && group == nil {
		return p, n, refuse("NOT_FOUND", "group")
	}
	switch r.Kind {
	case "profile.create":
		slot := 1
		for slices.ContainsFunc(p.Profiles, func(x netstate.Profile) bool { return x.Slot == slot }) {
			slot++
		}
		if slot > netstate.MaxSlots {
			return p, n, refuse("CONFLICT", "too-many-profiles")
		}
		pr := netstate.Profile{ID: gatewaystore.NewID("pr"), Slot: slot, Mode: r.Mode, ExitID: r.ExitID, Filters: ordered(*r.Filters), Combined: r.Combined != nil && *r.Combined}
		p.Profiles = append(p.Profiles, pr)
		n.Profiles[pr.ID] = r.Name
	case "profile.update":
		if r.Name != "" {
			n.Profiles[profile.ID] = r.Name
		}
		if r.Mode != "" {
			profile.Mode = r.Mode
			if r.Mode != netstate.ModeExit {
				profile.ExitID, profile.Combined = "", false
			}
		}
		if r.ExitID != "" {
			profile.ExitID = r.ExitID
		}
		if r.Filters != nil {
			profile.Filters = ordered(*r.Filters)
		}
		if r.Combined != nil {
			profile.Combined = *r.Combined
		}
	case "profile.delete":
		if slices.ContainsFunc(p.Groups, func(g netstate.Group) bool { return g.ProfileID == r.ProfileID }) {
			return p, n, refuse("CONFLICT", "profile-in-use")
		}
		p.Profiles = slices.DeleteFunc(p.Profiles, func(x netstate.Profile) bool { return x.ID == r.ProfileID })
		n.Profiles[r.ProfileID] = ""
	case "group.create":
		g := netstate.Group{ID: gatewaystore.NewID("gr"), ProfileID: r.ProfileID}
		p.Groups = append(p.Groups, g)
		n.Groups[g.ID] = r.Name
	case "group.delete":
		if len(p.Groups) == 1 {
			return p, n, refuse("CONFLICT", "last-group")
		}
		for _, d := range s.devices {
			if live(d) && groupOf(p, d) == r.GroupID {
				return p, n, refuse("CONFLICT", "group-has-devices")
			}
		}
		p.Groups = slices.DeleteFunc(p.Groups, func(g netstate.Group) bool { return g.ID == r.GroupID })
		p.Rules = slices.DeleteFunc(p.Rules, func(x netstate.Rule) bool { return x.GroupID == r.GroupID })
		n.Groups[r.GroupID] = ""
	case "group.profile":
		group.ProfileID = r.ProfileID
	case "device.group":
		if !slices.ContainsFunc(s.devices, func(d gatewaystore.Device) bool { return d.ID == r.DeviceID && live(d) }) {
			return p, n, refuse("NOT_FOUND", "device")
		}
		if p.Members == nil {
			p.Members = map[string]string{}
		}
		p.Members[r.DeviceID] = r.GroupID
	case "rule.add":
		a, err := netip.ParseAddr(r.Destination)
		if err != nil || !netstate.LocalTarget(s.host, a) {
			return p, n, refuse("INVALID_REQUEST", "destination")
		}
		rule := netstate.Rule{ID: gatewaystore.NewID("ru"), GroupID: r.GroupID, Destination: a, Service: *r.Service, Reason: r.Reason}
		if r.Minutes > 0 {
			end := s.now.Add(time.Duration(r.Minutes) * time.Minute)
			rule.ExpiresAt = &end
		}
		p.Rules = append(p.Rules, rule)
	case "rule.remove":
		if err := drop(&p.Rules, func(x netstate.Rule) bool { return x.ID == r.RuleID }, "rule"); err != nil {
			return p, n, err
		}
	case "exception.add":
		d, ok := netstate.CanonicalDomain(r.Domain)
		if !ok {
			return p, n, refuse("INVALID_REQUEST", "domain")
		}
		if r.Category == "malware" {
			return p, n, refuse("INVALID_REQUEST", "malware-has-no-exceptions")
		}
		p.Exceptions = append(p.Exceptions, netstate.Exception{ID: gatewaystore.NewID("ex"), Domain: d, Category: r.Category, ExpiresAt: s.now.Add(time.Duration(r.Minutes) * time.Minute)})
	case "exception.remove":
		if err := drop(&p.Exceptions, func(x netstate.Exception) bool { return x.ID == r.ExceptionID }, "exception"); err != nil {
			return p, n, err
		}
	case "block.add":
		d, ok := netstate.CanonicalDomain(r.Domain)
		if !ok {
			return p, n, refuse("INVALID_REQUEST", "domain")
		}
		if slices.Contains(p.Blocked, d) {
			return p, n, refuse("CONFLICT", "domain")
		}
		p.Blocked = append(p.Blocked, d)
		slices.Sort(p.Blocked)
	case "block.remove":
		d, _ := netstate.CanonicalDomain(r.Domain)
		if err := drop(&p.Blocked, func(x string) bool { return x == d }, "domain"); err != nil {
			return p, n, err
		}
	case "resolver.set":
		if r.ResolverID == s.host.Upstream.ProviderID {
			p.Upstream = nil
			break
		}
		x, ok := gatewayhost.ResolverByID(r.ResolverID)
		if !ok {
			return p, n, refuse("NOT_FOUND", "resolver")
		}
		p.Upstream = &x.Upstream
	case "verifier.set":
		if *r.URL != "" && netstate.ValidVerifier(*r.URL) != nil {
			return p, n, refuse("INVALID_REQUEST", "url")
		}
		p.Verifier = *r.URL
	}
	// What has ended by itself does not need to be carried along.
	p = p.WithoutExpired(s.now)
	for _, x := range p.Rules {
		g := p.GroupByID(x.GroupID)
		if g == nil {
			continue
		}
		// An exit has no way back into the house, so a rule there would promise
		// something that cannot work.
		if pr := p.ProfileByID(g.ProfileID); pr != nil && (pr.Mode != netstate.ModeHome || pr.Combined) {
			return p, n, refuse("CONFLICT", "local-access-needs-home-profile")
		}
	}
	for id := range p.Members {
		if !slices.ContainsFunc(s.devices, func(d gatewaystore.Device) bool { return d.ID == id && live(d) }) {
			delete(p.Members, id)
		}
	}
	return p, n, nil
}

func live(d gatewaystore.Device) bool {
	return d.Status == gatewaystore.Invited || d.Status == gatewaystore.Pending || d.Status == gatewaystore.Active
}

func groupOf(p netstate.Policy, d gatewaystore.Device) string {
	return p.GroupOf(netstate.Peer{ID: d.ID, GroupID: d.GroupID})
}

func ordered(filters []string) []string {
	out := []string{}
	for _, c := range netstate.Categories {
		if slices.Contains(filters, c) {
			out = append(out, c)
		}
	}
	for _, f := range filters {
		if !slices.Contains(netstate.Categories, f) {
			out = append(out, f) // validation names it
		}
	}
	return out
}

func drop[T any](list *[]T, match func(T) bool, what string) error {
	before := len(*list)
	*list = slices.DeleteFunc(*list, match)
	if len(*list) == before {
		return refuse("NOT_FOUND", what)
	}
	return nil
}

// Risks of a line in a preview, as the shared contract names them.
const (
	riskNone       = "none"
	riskLess       = "reduces-protection"
	riskInterrupts = "interrupts-traffic"
)

// Line is one difference. Path and values use identifiers and codes. The
// screen turns them into names in the reader's language.
type Line struct {
	Path   string  `json:"path"`
	Before *string `json:"before"`
	After  *string `json:"after"`
	Risk   string  `json:"risk"`
}

func text(s string) *string { return &s }

func describe(p netstate.Policy, id string) string {
	pr := p.ProfileByID(id)
	if pr == nil {
		return ""
	}
	s := string(pr.Mode)
	if pr.ExitID != "" {
		s += " " + pr.ExitID
	}
	if pr.Combined {
		s += " combined"
	}
	return s
}

func pathRisk(a, b *netstate.Profile) string {
	if a != nil && b != nil && (b.Mode.Protection() < a.Mode.Protection() || a.Combined && !b.Combined) {
		return riskLess
	}
	return riskInterrupts
}

// people lists what compare cannot see: names, which are not part of a policy,
// and devices that go to another group. A device that leaves a group behind an
// exit loses protection exactly like a group that does.
func people(st state, next netstate.Policy, n names) []Line {
	lines := []Line{}
	name := func(kind string, now, then map[string]string) {
		for _, id := range slices.Sorted(maps.Keys(then)) {
			if then[id] == "" || then[id] == now[id] {
				continue
			}
			l := Line{Path: kind + "/" + id + "/name", After: text(then[id]), Risk: riskNone}
			if old, ok := now[id]; ok {
				l.Before = text(old)
			}
			lines = append(lines, l)
		}
	}
	name("profiles", st.profileNames, n.Profiles)
	name("groups", st.groupNames, n.Groups)
	for _, d := range st.devices {
		if !live(d) {
			continue
		}
		a, b := groupOf(st.policy, d), groupOf(next, d)
		if a == b {
			continue
		}
		risk := riskNone
		if x, y := st.policy.GroupByID(a), next.GroupByID(b); x != nil && y != nil && x.ProfileID != y.ProfileID {
			risk = pathRisk(st.policy.ProfileByID(x.ProfileID), next.ProfileByID(y.ProfileID))
		}
		lines = append(lines, Line{"devices/" + d.ID + "/group", text(a), text(b), risk})
	}
	return lines
}

// compare lists what a person should know before agreeing.
func compare(from, to netstate.Policy) []Line {
	lines := []Line{}
	add := func(path string, before, after *string, risk string) {
		lines = append(lines, Line{path, before, after, risk})
	}
	lower := func(a, b string) string { return pathRisk(from.ProfileByID(a), to.ProfileByID(b)) }
	used := func(p netstate.Policy, id string) bool {
		return slices.ContainsFunc(p.Groups, func(g netstate.Group) bool { return g.ProfileID == id })
	}
	for _, b := range to.Profiles {
		a := from.ProfileByID(b.ID)
		if a == nil {
			add("profiles/"+b.ID+"/path", nil, text(describe(to, b.ID)), riskNone)
			add("profiles/"+b.ID+"/filters", nil, text(strings.Join(b.Filters, " ")), riskNone)
			continue
		}
		if !a.SamePath(b) {
			risk := riskNone
			if used(to, b.ID) {
				risk = lower(a.ID, b.ID)
			}
			add("profiles/"+b.ID+"/path", text(describe(from, a.ID)), text(describe(to, b.ID)), risk)
		}
		if !slices.Equal(a.Filters, b.Filters) {
			risk := riskNone
			if slices.ContainsFunc(a.Filters, func(f string) bool { return !slices.Contains(b.Filters, f) }) {
				risk = riskLess
			}
			add("profiles/"+b.ID+"/filters", text(strings.Join(a.Filters, " ")), text(strings.Join(b.Filters, " ")), risk)
		}
	}
	for _, a := range from.Profiles {
		if to.ProfileByID(a.ID) == nil {
			add("profiles/"+a.ID+"/path", text(describe(from, a.ID)), nil, riskNone)
		}
	}
	for _, b := range to.Groups {
		a := from.GroupByID(b.ID)
		switch {
		case a == nil:
			add("groups/"+b.ID+"/profile", nil, text(b.ProfileID), riskNone)
		case a.ProfileID != b.ProfileID:
			add("groups/"+b.ID+"/profile", text(a.ProfileID), text(b.ProfileID), lower(a.ProfileID, b.ProfileID))
		}
	}
	for _, a := range from.Groups {
		if to.GroupByID(a.ID) == nil {
			add("groups/"+a.ID+"/profile", text(a.ProfileID), nil, riskNone)
		}
	}
	for _, b := range to.Rules {
		if !slices.ContainsFunc(from.Rules, func(x netstate.Rule) bool { return x.ID == b.ID }) {
			add("rules/"+b.ID, nil, text(ruleText(b)), riskLess)
		}
	}
	for _, a := range from.Rules {
		if !slices.ContainsFunc(to.Rules, func(x netstate.Rule) bool { return x.ID == a.ID }) {
			add("rules/"+a.ID, text(ruleText(a)), nil, riskInterrupts)
		}
	}
	for _, b := range to.Exceptions {
		if !slices.ContainsFunc(from.Exceptions, func(x netstate.Exception) bool { return x.ID == b.ID }) {
			add("exceptions/"+b.ID, nil, text(exceptionText(b)), riskLess)
		}
	}
	for _, a := range from.Exceptions {
		if !slices.ContainsFunc(to.Exceptions, func(x netstate.Exception) bool { return x.ID == a.ID }) {
			add("exceptions/"+a.ID, text(exceptionText(a)), nil, riskNone)
		}
	}
	for _, d := range to.Blocked {
		if !slices.Contains(from.Blocked, d) {
			add("blocked/"+d, nil, text(d), riskNone)
		}
	}
	for _, d := range from.Blocked {
		if !slices.Contains(to.Blocked, d) {
			add("blocked/"+d, text(d), nil, riskLess)
		}
	}
	return lines
}

// openEnded stands where a rule would have the time of its end.
const openEnded = "open-ended"

func ruleText(r netstate.Rule) string {
	end := openEnded
	if r.ExpiresAt != nil {
		end = r.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf("%s %s %s/%d %s", r.GroupID, r.Destination, r.Service.Protocol, r.Service.Port, end)
}

func exceptionText(x netstate.Exception) string {
	return x.Category + " " + x.Domain + " " + x.ExpiresAt.UTC().Format(time.RFC3339)
}
