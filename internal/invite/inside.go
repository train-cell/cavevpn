package invite

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// The desktop app confirms an invitation before any tunnel of the system
// exists. It opens the tunnel in its own memory and sends one small message.
// That needs no second network stack inside a privileged program.

// MaxInside is the size of one message. It fits into every tunnel whole.
const MaxInside = 1024

// Ask is what a joined device sends to the gateway's inner address.
type Ask struct {
	SchemaVersion int    `json:"schemaVersion"`
	ID            string `json:"id"` // comes back in the answer
	// Code is the gateway's code as the person compared it. With it the device
	// confirms. Without it the device only asks how it stands.
	Code string `json:"code,omitempty"`
}

// Answer is what the gateway knows about the asking device.
type Answer struct {
	SchemaVersion int           `json:"schemaVersion"`
	ID            string        `json:"id"`
	ReasonCode    string        `json:"reasonCode,omitempty"`
	Detail        string        `json:"detail,omitempty"`
	Status        string        `json:"status,omitempty"`
	Mode          netstate.Mode `json:"mode,omitempty"`
	Group         string        `json:"group,omitempty"`
	Gate          string        `json:"gate,omitempty"`
	ExpiresAt     *time.Time    `json:"expiresAt,omitempty"`
	// Expected are the addresses websites should see, when the owner of the
	// exit declared them.
	Expected []netip.Addr `json:"expected,omitempty"`
}

// ParseInside reads one message strictly.
func ParseInside(b []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if len(b) > MaxInside || d.Decode(into) != nil || d.More() {
		return ErrInvalid
	}
	return nil
}
