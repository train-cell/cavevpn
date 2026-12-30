package invite

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"net/netip"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// The desktop app confirms an invitation before any tunnel of the system
// exists. It opens the tunnel in its own memory and sends one small message.
// That needs no second network stack inside a privileged program.
//
// Later it asks the same question through the tunnel of the system. When that
// tunnel is gone, somebody on the local network could answer instead, so every
// answer is signed with the key of the admin channel, which is part of the code
// both people compared.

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
	Device        netip.Addr    `json:"device"` // who asked, as the tunnel proved it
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
	// Filters are the categories the gateway blocks for this device. None is an
	// answer, and nil means that there is no answer.
	Filters []string `json:"filters"`
}

// sealed is what travels: the exact bytes of an answer, and who says so.
type sealed struct {
	SchemaVersion int    `json:"schemaVersion"`
	Answer        []byte `json:"answer"`
	Key           []byte `json:"key"`
	Signature     []byte `json:"signature"`
}

func digest(answer []byte) []byte {
	h := sha256.New()
	h.Write([]byte("cavevpn-inside-1\x00")) // this key signs other things too
	h.Write(answer)
	return h.Sum(nil)
}

// Seal signs an answer with the key of the admin channel.
func Seal(k crypto.Signer, a Answer) ([]byte, error) {
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	s := sealed{SchemaVersion: 1, Answer: raw}
	if s.Key, err = x509.MarshalPKIXPublicKey(k.Public()); err != nil {
		return nil, err
	}
	if s.Signature, err = k.Sign(rand.Reader, digest(raw), crypto.SHA256); err != nil {
		return nil, err
	}
	b, err := json.Marshal(s)
	if err == nil && len(b) > MaxInside {
		err = ErrInvalid
	}
	return b, err
}

// Open accepts an answer only from the holder of the expected key, only to this
// question, and only about this device.
func Open(b []byte, channelKey string, q Ask, own []netip.Addr) (Answer, error) {
	var s sealed
	var a Answer
	if ParseInside(b, &s) != nil || s.SchemaVersion != 1 || ChannelKey(s.Key) != channelKey {
		return a, ErrInvalid
	}
	k, err := x509.ParsePKIXPublicKey(s.Key)
	if err != nil {
		return a, ErrInvalid
	}
	public, ok := k.(*ecdsa.PublicKey)
	if !ok || !ecdsa.VerifyASN1(public, digest(s.Answer), s.Signature) {
		return a, ErrInvalid
	}
	if ParseInside(s.Answer, &a) != nil || a.SchemaVersion != 1 || a.ID != q.ID {
		return Answer{}, ErrInvalid
	}
	for _, x := range own {
		if x == a.Device {
			return a, nil
		}
	}
	return Answer{}, ErrInvalid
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
