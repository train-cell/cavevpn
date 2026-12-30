package api

import (
	"errors"
	"net/netip"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/combined"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// GroupView is a group with the profile its devices follow.
type GroupView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ProfileID string `json:"profileId"`
	Devices   int    `json:"devices"`
	// Held means that the group has no path until the owner decides, because a
	// change that hid more was undone without a person.
	Held bool `json:"held"`
}

// ProfileView is a profile with what was observed, not what was asked for.
type ProfileView struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Mode     netstate.Mode     `json:"mode"`
	ExitID   *string           `json:"exitId"`
	Filters  []string          `json:"filters"`
	Combined bool              `json:"combined"`
	InUse    bool              `json:"inUse"`
	Gate     string            `json:"gate"` // open | closed | unused | unknown
	Verdict  *combined.Verdict `json:"verdict"`
	Queries  *uint64           `json:"queries"`
	Blocked  *uint64           `json:"blocked"`
}

// DeviceView is one device. It says nothing about what the device did.
type DeviceView struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	GroupID       string     `json:"groupId"`
	Status        string     `json:"status"`
	Code          string     `json:"code"`
	Addresses     []string   `json:"addresses"`
	CreatedAt     time.Time  `json:"createdAt"`
	ExpiresAt     *time.Time `json:"expiresAt"`
	EndedAt       *time.Time `json:"endedAt"`
	Replaces      string     `json:"replaces,omitempty"` // the device that gets this new key
	AccessEndsAt  *time.Time `json:"accessEndsAt"`       // of a guest
	Connected     *bool      `json:"connected"`          // null when the network part did not answer
	LastHandshake *time.Time `json:"lastHandshake"`
	ReceivedBytes *uint64    `json:"receivedBytes"`
	SentBytes     *uint64    `json:"sentBytes"`
	// InForce is false while a decision is stored but the kernel does not show
	// it yet, and null when nobody could look.
	InForce *bool `json:"inForce"`
}

// ExitView is the public side of an exit and what was seen through it.
type ExitView struct {
	ID         string            `json:"id"`
	Label      string            `json:"label"`
	OwnServer  bool              `json:"ownServer"`
	Code       string            `json:"code"`
	Endpoint   string            `json:"endpoint"`
	Families   []string          `json:"families"`
	Expected   []string          `json:"expected"`
	Seen       *nethelper.ExitIP `json:"seen"`
	ValidUntil *time.Time        `json:"validUntil"`
	Profiles   []string          `json:"profiles"`
}

// picture is one look at intent and reality.
type picture struct {
	now     time.Time
	policy  netstate.Policy
	devices []gatewaystore.Device
	groups  []gatewaystore.Group
	names   map[string]string
	status  *nethelper.Status // nil when the helper did not answer
}

func (s *Server) look(c *call) (picture, error) {
	var p picture
	if err := s.Store.Do(c.Context(), func(t *gatewaystore.Tx) (err error) {
		p.now = t.Now()
		if p.policy, err = t.ActivePolicy(); err != nil && !errors.Is(err, gatewaystore.ErrNotFound) {
			return err
		}
		if p.devices, err = t.Devices(); err != nil {
			return err
		}
		if p.groups, err = t.Groups(); err != nil {
			return err
		}
		p.names, err = t.ProfileNames()
		return err
	}); err != nil {
		return p, err
	}
	st, err := s.Helper.Status(c.Context())
	if err != nil {
		if nethelper.Code(err) == "AGENT_UNREACHABLE" {
			return p, nil
		}
		return p, err
	}
	p.status = &st
	return p, nil
}

func (p picture) health(id string) *nethelper.Health {
	if p.status == nil {
		return nil
	}
	i := slices.IndexFunc(p.status.Health, func(h nethelper.Health) bool { return h.ProfileID == id })
	if i < 0 {
		return nil
	}
	return &p.status.Health[i]
}

func (p picture) profileViews() []ProfileView {
	used := p.policy.InUse()
	out := []ProfileView{}
	for _, x := range p.policy.Profiles {
		v := ProfileView{ID: x.ID, Name: p.names[x.ID], Mode: x.Mode, Filters: x.Filters, Combined: x.Combined, Gate: "unused"}
		if v.Name == "" {
			v.Name = x.ID
		}
		if x.ExitID != "" {
			v.ExitID = &x.ExitID
		}
		v.InUse = slices.ContainsFunc(used, func(u netstate.Profile) bool { return u.ID == x.ID })
		if v.InUse {
			v.Gate = "unknown"
			if h := p.health(x.ID); h != nil {
				e := combined.Evaluate(x, *h)
				v.Gate, v.Verdict = h.Gate, &e
			}
			if p.status != nil {
				for _, r := range p.status.Resolvers {
					if r.ProfileID == x.ID {
						v.Queries, v.Blocked = r.Queries, r.Blocked
					}
				}
			}
		}
		out = append(out, v)
	}
	return out
}

func present(d gatewaystore.Device) bool {
	return d.Status == gatewaystore.Active || d.Status == gatewaystore.Pending || d.Status == gatewaystore.Invited
}

func (p picture) groupViews() []GroupView {
	out := []GroupView{}
	for _, g := range p.policy.Groups {
		v := GroupView{ID: g.ID, ProfileID: g.ProfileID, Name: g.ID}
		for _, n := range p.groups {
			if n.ID == g.ID {
				v.Name = n.Name
			}
		}
		for _, d := range p.devices {
			if d.GroupID == g.ID && present(d) {
				v.Devices++
			}
		}
		v.Held = p.status != nil && slices.Contains(p.status.Held, g.ID)
		out = append(out, v)
	}
	return out
}

// recentHandshake is how long WireGuard keeps a session without a new one.
const recentHandshake = 3 * time.Minute

func (s *Server) deviceView(p picture, d gatewaystore.Device) DeviceView {
	v := DeviceView{ID: d.ID, Name: d.Name, GroupID: d.GroupID, Status: d.Status, Code: netstate.KeyCode(d.PublicKey), Addresses: []string{}, CreatedAt: d.CreatedAt, ExpiresAt: d.ExpiresAt, EndedAt: d.EndedAt, AccessEndsAt: d.AccessEndsAt, Replaces: d.Replaces}
	if present(d) {
		if v4, v6, ok := s.Host.Device(d.AddressIndex); ok {
			v.Addresses = []string{v4.Addr().String(), v6.Addr().String()}
		}
	}
	if p.status == nil {
		return v
	}
	there, on := false, false
	for i := range p.status.Peers {
		x := &p.status.Peers[i]
		if x.ID != d.ID {
			continue
		}
		there = x.InKernel
		if !x.LastHandshake.IsZero() {
			v.LastHandshake = &x.LastHandshake
			on = there && p.status.At.Sub(x.LastHandshake) < recentHandshake
		}
		v.ReceivedBytes, v.SentBytes = &x.Rx, &x.Tx
	}
	settled := there == (d.Status == gatewaystore.Active || d.Status == gatewaystore.Pending)
	v.Connected, v.InForce = &on, &settled
	return v
}

// StatusView is the first screen. Everything the helper has to see is null
// when it did not answer.
type StatusView struct {
	SchemaVersion int            `json:"schemaVersion"`
	State         string         `json:"state"` // ready | waiting | attention | unknown
	GatewayID     string         `json:"gatewayId"`
	Label         string         `json:"label"`
	Code          string         `json:"code"`
	Version       string         `json:"version"`
	Endpoints     []string       `json:"endpoints"`
	Resolver      string         `json:"resolver"`
	Revision      uint64         `json:"revision"`
	ObservedAt    *time.Time     `json:"observedAt"`
	TunnelUp      *bool          `json:"tunnelUp"`
	RulesIntact   *bool          `json:"rulesIntact"`
	Settled       *bool          `json:"settled"` // every decision about a device is in force
	Unknown       *int           `json:"unknownDevices"`
	Devices       DeviceCounts   `json:"devices"`
	Profiles      []ProfileView  `json:"profiles"`
	Groups        []GroupView    `json:"groups"`
	Change        *changes.State `json:"change"`
}

// DeviceCounts sums the devices up.
type DeviceCounts struct {
	Active    int  `json:"active"`
	Waiting   int  `json:"waiting"`
	Connected *int `json:"connected"`
}

func (s *Server) status(c *call) (any, error) {
	p, err := s.look(c)
	if err != nil {
		return nil, err
	}
	change, err := s.Changes.Current(c.Context())
	if err != nil && nethelper.Code(err) != "AGENT_UNREACHABLE" {
		return nil, err
	}
	who := s.Devices.Who()
	out := StatusView{
		SchemaVersion: 1, State: "unknown", GatewayID: who.GatewayID, Label: who.Label, Code: who.Code(), Version: s.Version, Endpoints: []string{},
		Resolver: s.resolverID(p.policy), Revision: p.policy.Revision, Profiles: p.profileViews(), Groups: p.groupViews(), Change: change,
	}
	for _, a := range s.Host.Endpoints {
		out.Endpoints = append(out.Endpoints, netip.AddrPortFrom(a, s.Host.ListenPort).String())
	}
	settled, connected := true, 0
	for _, d := range p.devices {
		v := s.deviceView(p, d)
		switch d.Status {
		case gatewaystore.Active:
			out.Devices.Active++
		case gatewaystore.Invited, gatewaystore.Pending:
			out.Devices.Waiting++
		}
		if v.Connected != nil && *v.Connected {
			connected++
		}
		settled = settled && v.InForce != nil && *v.InForce
	}
	st := p.status
	if st == nil {
		return out, nil
	}
	out.ObservedAt, out.TunnelUp, out.RulesIntact, out.Unknown, out.Settled, out.Devices.Connected = &st.At, &st.TunnelUp, st.RulesIntact, &st.Unknown, &settled, &connected
	complete := !slices.ContainsFunc(out.Profiles, func(v ProfileView) bool {
		return v.InUse && (v.Gate != "open" || v.Verdict == nil || !v.Verdict.Complete || v.Verdict.Silent())
	})
	switch {
	case change != nil && change.Stage == gatewaystore.Waiting:
		out.State = "waiting"
	case complete && settled && st.TunnelUp && st.Unknown == 0 && len(st.Held) == 0 && st.RulesIntact != nil && *st.RulesIntact && st.Revision == p.policy.Revision:
		out.State = "ready"
	default:
		out.State = "attention"
	}
	return out, nil
}

func (s *Server) resolverID(p netstate.Policy) string {
	if p.Upstream != nil {
		return p.Upstream.ProviderID
	}
	return s.Host.Upstream.ProviderID
}

func (s *Server) capabilities(*call) (any, error) {
	type mode struct {
		Mode     netstate.Mode `json:"mode"`
		Shows    bool          `json:"showsHomeAddress"`
		Needs    []string      `json:"needs"`
		Filters  []string      `json:"filters"`
		Families []string      `json:"families"`
	}
	both := []string{"v4", "v6"}
	// What a profile cannot do is said here, so a screen never offers it.
	return map[string]any{
		"schemaVersion": 1, "version": s.Version,
		"modes": []mode{
			{netstate.ModeHome, true, []string{}, netstate.Categories, both},
			{netstate.ModeExit, false, []string{"exit"}, netstate.Categories, both},
			{netstate.ModeDNSOnly, false, []string{}, netstate.Categories, []string{}},
		},
		"combined":            map[string]any{"needs": append([]string{"exit"}, netstate.Categories...), "exceptions": false},
		"maxProfiles":         netstate.MaxSlots,
		"maxDevices":          s.Host.DeviceSlots(),
		"exceptionCategories": netstate.Categories[1:], // malware has none
		"confirmSeconds":      int(changes.ConfirmWithin / time.Second),
		"passkeys":            false,
	}, nil
}

func (s *Server) devices(c *call) (any, error) {
	p, err := s.look(c)
	if err != nil {
		return nil, err
	}
	out := struct {
		Devices    []DeviceView `json:"devices"`
		ObservedAt *time.Time   `json:"observedAt"`
	}{Devices: []DeviceView{}}
	for _, d := range p.devices {
		out.Devices = append(out.Devices, s.deviceView(p, d))
	}
	if p.status != nil {
		out.ObservedAt = &p.status.At
	}
	return out, nil
}

// known is look for answers that would be wrong without a policy. An empty list
// says that there is nothing, and that is not true before the first policy.
func (s *Server) known(c *call) (picture, error) {
	p, err := s.look(c)
	if err == nil && p.policy.Revision == 0 {
		err = errNoPolicy
	}
	return p, err
}

func (s *Server) groups(c *call) (any, error) {
	p, err := s.known(c)
	return map[string]any{"revision": p.policy.Revision, "groups": p.groupViews()}, err
}

func (s *Server) profiles(c *call) (any, error) {
	p, err := s.known(c)
	return map[string]any{"revision": p.policy.Revision, "profiles": p.profileViews()}, err
}

func (s *Server) exits(c *call) (any, error) {
	p, err := s.look(c)
	if err != nil {
		return nil, err
	}
	if p.status == nil {
		return nil, refuse("AGENT_UNREACHABLE", "helper")
	}
	out := []ExitView{}
	for _, e := range p.status.Exits {
		v := ExitView{ID: e.ID, Label: e.Label, OwnServer: e.OwnServer, Code: e.Code(), Endpoint: e.Endpoint.String(), Families: []string{}, Expected: []string{}, ValidUntil: e.ValidUntil, Profiles: []string{}}
		if e.HasV4() {
			v.Families = append(v.Families, "v4")
		}
		if e.HasV6() {
			v.Families = append(v.Families, "v6")
		}
		for _, a := range []netip.Addr{e.Expected4, e.Expected6} {
			if a.IsValid() {
				v.Expected = append(v.Expected, a.String())
			}
		}
		if seen, ok := p.status.Seen[e.ID]; ok {
			v.Seen = &seen
		}
		for _, x := range p.policy.Profiles {
			if x.ExitID == e.ID {
				v.Profiles = append(v.Profiles, x.ID)
			}
		}
		out = append(out, v)
	}
	return map[string]any{"exits": out, "verifier": p.policy.Verifier}, nil
}

// policy returns the editable parts with the revision an edit has to name.
func (s *Server) policy(c *call) (any, error) {
	p, err := s.known(c)
	if err != nil {
		return nil, err
	}
	now := p.policy.WithoutExpired(p.now)
	var drops map[string]uint64
	if p.status != nil {
		drops = p.status.Drops
	}
	return map[string]any{
		"revision": p.policy.Revision, "rules": now.Rules, "exceptions": now.Exceptions, "blocked": now.Blocked,
		"resolver": s.resolverID(p.policy), "verifier": p.policy.Verifier, "dedicated": s.Host.Dedicated, "management": s.Host.Management, "drops": drops,
	}, nil
}

func (s *Server) filters(c *call) (any, error) {
	st, err := s.Helper.Status(c.Context())
	if err != nil {
		return nil, err
	}
	return map[string]any{"filters": st.Filters, "observedAt": st.At}, nil
}
