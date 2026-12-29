package engine

import (
	"encoding/json"
	"io"
	"slices"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/storage"
)

// managedID cannot be the ID of a profile that somebody saved: those have no
// colon.
const managedID = "managed:1"

const maxManaged = 16 << 10

// managedFile is what an administrator writes. It has no place for exits, home
// gateways or networks, because their IDs are different on every computer.
type managedFile struct {
	DisplayName        string `json:"displayName"`
	RoutingMode        string `json:"routingMode"`
	DNSPolicy          string `json:"dnsPolicy"`
	FailureMode        string `json:"failureMode"`
	LanAccess          bool   `json:"lanAccess"`
	Preset             string `json:"preset"`
	BlockWithoutExitIP bool   `json:"blockWithoutExitIp"`
}

var managedFields = []string{"displayName", "routingMode", "dnsPolicy", "failureMode", "lanAccess", "preset", "blockWithoutExitIp"}

// ManagedError says what is wrong with the file. Field is empty when it is not
// JSON. Rule is a reason code when two settings contradict each other.
type ManagedError struct{ Field, Rule string }

func (e *ManagedError) Error() string {
	return "the managed profile does not fit: " + e.Field + " " + e.Rule
}

// ReadManaged reads the file of an administrator. Whatever it does not know is
// refused, or somebody would rely on a setting that does nothing.
func ReadManaged(r io.Reader) (*contracts.Profile, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxManaged+1))
	if err != nil {
		return nil, err
	}
	f, given := managedFile{Preset: "none"}, map[string]json.RawMessage{}
	if len(b) > maxManaged || json.Unmarshal(b, &given) != nil {
		return nil, &ManagedError{}
	}
	for field, value := range given {
		if !slices.Contains(managedFields, field) { // also not in other letters: two spellings of one field would compete
			return nil, &ManagedError{Field: exits.CleanLabel(field)}
		}
		one, _ := json.Marshal(map[string]json.RawMessage{field: value})
		if string(value) == "null" || json.Unmarshal(one, &f) != nil {
			return nil, &ManagedError{Field: field}
		}
	}
	p := &contracts.Profile{ProfileID: managedID, DisplayName: exits.CleanLabel(f.DisplayName), RoutingMode: f.RoutingMode, DNSPolicy: f.DNSPolicy, FailureMode: f.FailureMode,
		LanAccess: f.LanAccess, Preset: f.Preset, BlockWithoutExitIP: &f.BlockWithoutExitIP, AllowedExitIDs: []string{}, Managed: ptr(true), Revision: 1}
	p.AutoConnect.TrustedNetworkIDs = []string{}
	for _, x := range []struct {
		field, value string
		allowed      []string
	}{
		{"routingMode", p.RoutingMode, []string{ModeDirect, profileFilters}},
		{"dnsPolicy", p.DNSPolicy, []string{"local-filter", "tunnel"}},
		{"failureMode", p.FailureMode, []string{"strict", "manual"}},
		{"preset", p.Preset, []string{"none", "movie", "combined"}},
	} {
		if !slices.Contains(x.allowed, x.value) {
			return nil, &ManagedError{Field: x.field}
		}
	}
	if p.DisplayName == "" {
		return nil, &ManagedError{Field: "displayName"}
	}
	if field, rule := contradiction(p); field != "" {
		return nil, &ManagedError{field, rule}
	}
	return p, nil
}

func locked(p *storage.Profile) bool { return p != nil && p.Managed != nil && *p.Managed }

// below names the first setting of p that protects less than the managed
// profile. skipIP is the wish to go on without a confirmed public address.
func (e *Engine) below(p contracts.Profile, skipIP bool) string {
	if e.o.Managed == nil {
		return ""
	}
	floor, has := target{profile: *e.o.Managed}, target{profile: p, skipIP: skipIP}
	if low := has.weaker(floor); low != "" || !e.lanClosed() || !p.LanAccess {
		return low
	}
	return "lanAccess"
}

// weaker names the first setting in which t protects less than another target.
func (t target) weaker(than target) string {
	switch {
	case than.mode() != ModeFilters && t.mode() == ModeFilters:
		return "routingMode"
	// Whether a home gateway filters names is not known on this computer.
	case than.profile.DNSPolicy == "local-filter" && t.profile.DNSPolicy != "local-filter":
		return "dnsPolicy"
	case than.strict() && !t.strict():
		return "failureMode"
	case than.needsIP() && !than.skipIP && (!t.needsIP() || t.skipIP):
		return "blockWithoutExitIp"
	}
	return ""
}

// belowOnTheWayBack names the setting that an edit would bring below the limit.
// A change from before the limit can have such a way back.
func (e *Engine) belowOnTheWayBack(back edit) string {
	switch {
	case back.Profile != nil:
		return e.below(back.Profile.Profile, false)
	case back.AddRule != nil && e.lanClosed():
		return "lanAccess"
	}
	return ""
}

func tooLow(field string) *agentapi.Error {
	return refuseWith(ReasonManaged, map[string]any{"field": field})
}

// lanClosed reports whether the administrator allows no way to the local
// network. Rules from before that stay stored and open nothing.
func (e *Engine) lanClosed() bool {
	p := e.o.Managed
	return p != nil && p.RoutingMode != profileFilters && !p.LanAccess
}
