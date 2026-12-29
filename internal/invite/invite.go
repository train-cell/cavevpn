// Package invite is the public package a gateway gives to a new device. It
// holds addresses and public keys only. Somebody who reads it can neither join
// nor read traffic: joining also needs the device's own key, which the owner
// confirms on the gateway.
package invite

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/train-cell/cavevpn/internal/fingerprint"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	prefix  = "cavevpn-invite:"
	maxText = 4096
	// ChannelPort is where the admin channel for the desktop listens, on the
	// loopback address of the gateway only.
	ChannelPort = 7443
)

// ErrInvalid means that the text is no invitation this version understands.
var ErrInvalid = errors.New("not a valid invitation")

// Invite is what the device learns about the gateway and about itself.
type Invite struct {
	SchemaVersion int              `json:"schemaVersion"`
	EnrollmentID  string           `json:"enrollmentId"`
	GatewayID     string           `json:"gatewayId"`
	Label         string           `json:"label"`
	GatewayKey    string           `json:"gatewayKey"` // WireGuard, public
	ChannelKey    string           `json:"channelKey"` // SHA-256 of the admin channel's public key
	Endpoints     []netip.AddrPort `json:"endpoints"`
	Addresses     []netip.Addr     `json:"addresses"`
	DNS           []netip.Addr     `json:"dns"`
	Confirm       netip.AddrPort   `json:"confirm"` // reachable inside the tunnel only
	MTU           int              `json:"mtu"`
	Group         string           `json:"group"`
	ExpiresAt     time.Time        `json:"expiresAt"`
}

// GatewayCode is the text both sides compare. It covers the identity, the
// tunnel key and the key of the admin channel, so none can be exchanged
// without changing it.
func GatewayCode(gatewayID, gatewayKey, channelKey string) string {
	var b bytes.Buffer
	for _, part := range []string{"cavevpn-gateway-1", gatewayID, gatewayKey, channelKey} {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(part))) // lengths keep the parts apart
		b.WriteString(part)
	}
	return fingerprint.Key(b.Bytes())
}

// ChannelKey names the public key of a certificate.
func ChannelKey(spki []byte) string {
	sum := sha256.Sum256(spki)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// Code returns the gateway's code computed from the content.
func (i Invite) Code() string { return GatewayCode(i.GatewayID, i.GatewayKey, i.ChannelKey) }

// Encode writes one line of text that survives a chat window or a file.
func (i Invite) Encode() (string, error) {
	i.SchemaVersion = 1
	if err := i.validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(i)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return prefix + base64.RawURLEncoding.EncodeToString(append(sum[:4:4], b...)), nil
}

// Parse reads an invitation. Line breaks a mail program added do not matter.
func Parse(text string) (Invite, error) {
	var i Invite
	if len(text) > maxText*2 {
		return i, ErrInvalid
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
	body, ok := strings.CutPrefix(text, prefix)
	if !ok || len(text) > maxText {
		return i, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || len(raw) < 5 {
		return i, ErrInvalid
	}
	// Four bytes catch a missing piece of text. They are no signature.
	if sum := sha256.Sum256(raw[4:]); !bytes.Equal(sum[:4], raw[:4]) {
		return i, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw[4:]))
	d.DisallowUnknownFields()
	if d.Decode(&i) != nil || d.More() {
		return Invite{}, ErrInvalid
	}
	if err := i.validate(); err != nil {
		return Invite{}, err
	}
	return i, nil
}

func (i Invite) validate() error {
	if i.SchemaVersion != 1 || !netstate.ValidID(i.EnrollmentID) || !netstate.ValidID(i.GatewayID) || i.ExpiresAt.IsZero() {
		return ErrInvalid
	}
	if _, err := netstate.ParseKey(i.GatewayKey); err != nil {
		return ErrInvalid
	}
	if k, err := base64.StdEncoding.Strict().DecodeString(i.ChannelKey); err != nil || len(k) != sha256.Size {
		return ErrInvalid
	}
	for _, s := range []string{i.Label, i.Group} {
		if !ValidName(s) {
			return ErrInvalid
		}
	}
	if len(i.Endpoints) == 0 || len(i.Endpoints) > 8 || len(i.Addresses) != 2 || len(i.DNS) == 0 || len(i.DNS) > 4 {
		return ErrInvalid
	}
	for _, e := range i.Endpoints {
		if a := e.Addr(); !e.IsValid() || e.Port() == 0 || !a.IsGlobalUnicast() || a.Zone() != "" || a.Is4In6() {
			return ErrInvalid
		}
	}
	// Everything inside the tunnel is private. A public address here would send
	// the device's own confirmation somewhere else.
	inside := append(append([]netip.Addr{i.Confirm.Addr()}, i.Addresses...), i.DNS...)
	for _, a := range inside {
		if !a.IsPrivate() || a.Zone() != "" || a.Is4In6() {
			return ErrInvalid
		}
	}
	if !i.Addresses[0].Is4() || !i.Addresses[1].Is6() || i.Confirm.Port() == 0 || i.MTU < 1280 || i.MTU > 9000 {
		return ErrInvalid
	}
	return nil
}

// ValidName accepts a short text a person typed, without control characters
// that could disturb a screen or a terminal.
func ValidName(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
