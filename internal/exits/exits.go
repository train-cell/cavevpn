// Package exits manages desktop/gateway exit metadata, name disambiguation,
// optimistic concurrency revision checks, policy compatibility, and independent
// tunnel vs DNS coverage reporting (P04-04, P04-05, P04-06; E04-03, E04-04, E04-06, E06-06).
package exits

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrStaleRevision = errors.New("STALE_REVISION")
	ErrNotFound      = errors.New("NOT_FOUND")
	ErrNoEligible    = errors.New("POLICY_NO_ELIGIBLE_EXIT")
)

type Exit struct {
	ID             string
	FriendlyName   string
	CountryCode    string
	SupportsIPv6   bool
	SupportsStrict bool
	Verified       bool
	Role           string // "personal-exit" | "home-gateway" | "provider-wg"
}

type PolicyRequirement struct {
	CountryCode   string // optional ISO-2 filter; when non-empty MUST NEVER fall back to another country
	RequireIPv6   bool
	RequireStrict bool
}

type CompatibilityReport struct {
	EligibleIDs []string
	Missing     []string
}

type CoverageReport struct {
	TunnelStatus        string // "verified" | "degraded" | "off"
	DNSCategoryCoverage string // "complete" | "partial-app-private-resolver" | "off"
	AppPrivateResolver  bool
	Notice              string
}

type Catalog struct {
	revision   uint64
	items      []Exit
	selectedID string
}

func NewCatalog() *Catalog { return &Catalog{} }

func (c *Catalog) Revision() uint64   { return c.revision }
func (c *Catalog) SelectedID() string { return c.selectedID }

func (c *Catalog) List() []Exit {
	out := make([]Exit, len(c.items))
	copy(out, c.items)
	return out
}

// Add registers a new exit with a unique ID and disambiguates duplicate friendly names (E04-03).
func (c *Catalog) Add(e Exit) (Exit, error) {
	if strings.TrimSpace(e.ID) == "" {
		return Exit{}, errors.New("exit ID required")
	}
	for _, existing := range c.items {
		if existing.ID == e.ID {
			return Exit{}, fmt.Errorf("duplicate exit ID %q", e.ID)
		}
	}
	base := strings.TrimSpace(e.FriendlyName)
	if base == "" {
		base = e.ID
	}
	name := base
	n := 2
	for c.hasName(name) {
		name = fmt.Sprintf("%s (%d)", base, n)
		n++
	}
	e.FriendlyName = name
	c.items = append(c.items, e)
	c.revision++
	return e, nil
}

func (c *Catalog) hasName(name string) bool {
	for _, it := range c.items {
		if strings.EqualFold(it.FriendlyName, name) {
			return true
		}
	}
	return false
}

// SelectByID selects strictly by unique ID, never by display name or slice index (E04-03).
func (c *Catalog) SelectByID(id string) error {
	for _, it := range c.items {
		if it.ID == id {
			c.selectedID = id
			return nil
		}
	}
	return ErrNotFound
}

// Delete removes an exit only when expectedRevision matches current revision (E04-04).
// If the deleted exit was selected, selectedID becomes "" — NEVER shifts to the next item by index!
func (c *Catalog) Delete(id string, expectedRevision uint64) error {
	if expectedRevision != c.revision {
		return ErrStaleRevision
	}
	idx := -1
	for i, it := range c.items {
		if it.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrNotFound
	}
	c.items = append(c.items[:idx], c.items[idx+1:]...)
	if c.selectedID == id {
		c.selectedID = ""
	}
	c.revision++
	return nil
}

// EvaluatePolicy finds eligible exits without silently changing country or downgrading protection (E04-06).
func (c *Catalog) EvaluatePolicy(req PolicyRequirement) (CompatibilityReport, error) {
	var rep CompatibilityReport
	anyCountry := false
	anyIPv6 := false
	anyStrict := false
	for _, it := range c.items {
		cOK := req.CountryCode == "" || strings.EqualFold(it.CountryCode, req.CountryCode)
		v6OK := !req.RequireIPv6 || it.SupportsIPv6
		sOK := !req.RequireStrict || it.SupportsStrict
		if cOK {
			anyCountry = true
		}
		if v6OK {
			anyIPv6 = true
		}
		if sOK {
			anyStrict = true
		}
		if cOK && v6OK && sOK {
			rep.EligibleIDs = append(rep.EligibleIDs, it.ID)
		}
	}
	if len(rep.EligibleIDs) == 0 {
		if req.CountryCode != "" && !anyCountry {
			rep.Missing = append(rep.Missing, "no exit configured in requested country "+strings.ToUpper(req.CountryCode))
		}
		if req.RequireIPv6 && !anyIPv6 {
			rep.Missing = append(rep.Missing, "no exit supports required IPv6 policy")
		}
		if req.RequireStrict && !anyStrict {
			rep.Missing = append(rep.Missing, "no exit supports strict kill-switch policy")
		}
		if len(rep.Missing) == 0 {
			rep.Missing = append(rep.Missing, "no single exit satisfies all combined policy constraints")
		}
		return rep, ErrNoEligible
	}
	return rep, nil
}

// AssessCoverage separates tunnel protection status from DNS category filtering coverage (E06-06).
func AssessCoverage(tunnelVerified bool, dnsFilterActive bool, appPrivateResolverDetected bool) CoverageReport {
	rep := CoverageReport{
		TunnelStatus:        "off",
		DNSCategoryCoverage: "off",
		AppPrivateResolver:  appPrivateResolverDetected,
	}
	if tunnelVerified {
		rep.TunnelStatus = "verified"
	}
	if dnsFilterActive {
		if appPrivateResolverDetected {
			rep.DNSCategoryCoverage = "partial-app-private-resolver"
			rep.Notice = "Tunnel remains encrypted, but an application using its own private DNS/DoH bypasses local DNS category filters."
		} else {
			rep.DNSCategoryCoverage = "complete"
		}
	}
	return rep
}
