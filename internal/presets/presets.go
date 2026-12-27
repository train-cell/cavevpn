// Package presets implements Movie preset stability (P11-02, E11-04, E12-01)
// and scoped Device Groups / TV DNS-only / Casting rules (P11-03, E11-05).
package presets

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

var (
	ErrGlobalLANForbidden = errors.New("CASTING_GLOBAL_LAN_FORBIDDEN")
	ErrUnenrolledDevice   = errors.New("DEVICE_NOT_ENROLLED")
)

type MovieSession struct {
	Active             bool
	LockedExitID       string
	LockedCountry      string
	LockedDNSProvider  string
	StrictProtection   bool
	NonEssentialProbes bool
}

// StartMovie locks the current exit, disables background probe churn, and keeps
// security policy unchanged (P11-02 / E12-01).
func StartMovie(exitID, country, dnsProvider string, strict bool) MovieSession {
	return MovieSession{
		Active:             true,
		LockedExitID:       exitID,
		LockedCountry:      country,
		LockedDNSProvider:  dnsProvider,
		StrictProtection:   strict,
		NonEssentialProbes: false,
	}
}

// OnLatencyFluctuation never switches exit or lowers security during playback (P11-02 / E12-01).
func (m *MovieSession) OnLatencyFluctuation(newRTTMs int) (action string) {
	if newRTTMs > 250 {
		return "report_buffering_cause_only_no_switch"
	}
	return "hold_locked_exit"
}

// OnVideoServiceVPNRejection enforces E11-04: when a streaming service rejects
// the VPN exit IP, NEVER auto-switch exit, country, DNS, or policy.
func (m *MovieSession) OnVideoServiceVPNRejection(serviceHint string) (unchanged bool, userNotice string) {
	return true, fmt.Sprintf("Η υπηρεσία βίντεο (%s) απέρριψε τη σύνδεση μέσω της επιλεγμένης εξόδου (%s). Δεν έγινε αυτόματη αλλαγή χώρας, DNS ή πολιτικής.", serviceHint, m.LockedExitID)
}

type Device struct {
	ID             string
	Group          string // "home" | "tv" | "kids" | "work" | ""
	Mode           string // "full-tunnel" | "dns-only" | "unenrolled"
	AllowedCastIPs []string
}

type GroupPolicy struct {
	Devices map[string]Device
}

func NewGroupPolicy() *GroupPolicy {
	return &GroupPolicy{Devices: map[string]Device{}}
}

func (g *GroupPolicy) Upsert(d Device) {
	g.Devices[d.ID] = d
}

// AllowScopedCasting permits a specific RFC1918 /32 target IP for casting on ONE
// device without ever opening a global LAN exemption (E11-05).
func (g *GroupPolicy) AllowScopedCasting(deviceID, targetIP string) error {
	d, ok := g.Devices[deviceID]
	if !ok || d.Mode == "unenrolled" {
		return ErrUnenrolledDevice
	}
	if strings.Contains(targetIP, "/") {
		return fmt.Errorf("%w: must specify single host IP, never subnet or global LAN", ErrGlobalLANForbidden)
	}
	addr, err := netip.ParseAddr(targetIP)
	if err != nil || !addr.IsPrivate() {
		return fmt.Errorf("%w: target %q is not a single private LAN host", ErrGlobalLANForbidden, targetIP)
	}
	d.AllowedCastIPs = append(d.AllowedCastIPs, addr.String()+"/32")
	g.Devices[deviceID] = d
	return nil
}

// CoverageForDevice reports honest protection scope (full tunnel vs DNS-only vs untouched).
func (g *GroupPolicy) CoverageForDevice(deviceID string) string {
	d, ok := g.Devices[deviceID]
	if !ok || d.Mode == "unenrolled" {
		return "untouched-unenrolled"
	}
	if d.Mode == "dns-only" {
		return "dns-filtering-only-no-ip-tunnel"
	}
	if len(d.AllowedCastIPs) > 0 {
		return "full-tunnel-with-scoped-cast-host"
	}
	return "full-tunnel"
}
