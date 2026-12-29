package netstate

import (
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/fingerprint"
)

// Exit is the public side of a second tunnel. The private key stays with the
// helper and is never part of this.
type Exit struct {
	ID         string         `json:"id"`
	Slot       int            `json:"slot"` // names its namespace and links
	Label      string         `json:"label"`
	OwnServer  bool           `json:"ownServer"` // set up with cavectl on a server of the same owner
	PublicKey  string         `json:"publicKey"` // the server's
	OwnKey     string         `json:"ownKey"`    // this gateway's public key for the exit
	Endpoint   netip.AddrPort `json:"endpoint"`
	Address4   netip.Addr     `json:"address4,omitzero"`
	Address6   netip.Addr     `json:"address6,omitzero"`
	DNS        []netip.Addr   `json:"dns,omitempty"`
	Expected4  netip.Addr     `json:"expected4,omitzero"`
	Expected6  netip.Addr     `json:"expected6,omitzero"`
	MTU        int            `json:"mtu,omitempty"`
	Keepalive  int            `json:"keepalive,omitempty"`
	ValidUntil *time.Time     `json:"validUntil,omitempty"`
}

// HasV4 and HasV6 say which families the exit carries. The other one is
// refused for devices that use it, never sent another way.
func (e Exit) HasV4() bool { return e.Address4.IsValid() }
func (e Exit) HasV6() bool { return e.Address6.IsValid() }

// Validate checks an exit before it is stored.
func (e Exit) Validate(h Host) error {
	if !ValidID(e.ID) {
		return invalid("exit id")
	}
	if e.Slot < 1 || e.Slot > MaxSlots {
		return invalid("exit slot")
	}
	for _, k := range []string{e.PublicKey, e.OwnKey} {
		if _, err := ParseKey(k); err != nil {
			return invalid("exit key")
		}
	}
	if e.PublicKey == e.OwnKey {
		return invalid("exit key")
	}
	a := e.Endpoint.Addr()
	if !e.Endpoint.IsValid() || e.Endpoint.Port() == 0 || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.Zone() != "" {
		return invalid("exit endpoint")
	}
	if !e.HasV4() && !e.HasV6() {
		return invalid("exit gives no address")
	}
	if e.HasV4() && (!e.Address4.Is4() || h.Tunnel4.Contains(e.Address4)) {
		return invalid("exit address overlaps this gateway's own range")
	}
	if e.HasV6() && (!e.Address6.Is6() || h.Tunnel6.Contains(e.Address6)) {
		return invalid("exit address overlaps this gateway's own range")
	}
	if h.Tunnel4.Contains(a) || h.Tunnel6.Contains(a) {
		return invalid("exit endpoint is inside the tunnel")
	}
	for _, d := range e.DNS {
		if !d.IsValid() || d.IsUnspecified() || d.IsLoopback() {
			return invalid("exit resolver")
		}
	}
	if e.MTU != 0 && (e.MTU < 1280 || e.MTU > 9000) {
		return invalid("exit MTU")
	}
	if e.Keepalive < 0 || e.Keepalive > 3600 {
		return invalid("exit keepalive")
	}
	return nil
}

// Code is the short form of the exit's key for people to compare.
func (e Exit) Code() string { return KeyCode(e.PublicKey) }

// KeyCode formats the code of a base64 key, or an empty text for a bad one.
func KeyCode(key string) string {
	raw, err := ParseKey(key)
	if err != nil {
		return ""
	}
	return fingerprint.Key(raw)
}
