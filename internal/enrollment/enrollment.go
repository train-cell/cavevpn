// Package enrollment implements gateway peer enrollment (P08-04, T02, E08-01..03):
// - Client generates its own WireGuard keypair; gateway NEVER sees or returns a private key.
// - Unique public key and unique tunnel AllowedIPs per device.
// - Pending enrollment expires after 5 minutes (E08-01) and cannot route to Internet/admin.
// - Two-sided fingerprint confirmation before activation (E08-02).
// - Key rotation without restarting gateway.
// - Revocation removes peer, invalidates sessions, and persists across restart/rollback (E08-03).
package enrollment

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	ErrDuplicateKey      = errors.New("duplicate public key rejected")
	ErrRevokedCannotJoin = errors.New("revoked device or key cannot re-enroll")
	ErrFingerprint       = errors.New("fingerprint mismatch")
	ErrExpired           = errors.New("pending enrollment expired")
	ErrUnknownDevice     = errors.New("unknown device")
)

type Device struct {
	ID          string    `json:"deviceId"`
	Name        string    `json:"name"`
	PublicKey   string    `json:"publicKey"`
	PeerV4      string    `json:"peerAddressV4"`
	PeerV6      string    `json:"peerAddressV6"`
	Group       string    `json:"group"`
	Fingerprint string    `json:"fingerprint"`
	Status      string    `json:"status"` // pending | active | revoked | expired
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// PublicConfigPack is returned to the desktop client — NEVER carries a private key.
type PublicConfigPack struct {
	SchemaVersion      int      `json:"schemaVersion"`
	DeviceID           string   `json:"deviceId"`
	GatewayPublicKey   string   `json:"gatewayPublicKey"`
	GatewayFingerprint string   `json:"gatewayFingerprint"`
	Endpoint           string   `json:"endpoint"`
	TunnelAddresses    []string `json:"tunnelAddresses"`
	DNSServers         []string `json:"dnsServers"`
	ProfileID          string   `json:"profileId"`
	ExpectedEgressV4   string   `json:"expectedEgressV4,omitempty"`
	ExpectedEgressV6   string   `json:"expectedEgressV6,omitempty"`
}

type persisted struct {
	Devices     map[string]*Device `json:"devices"`
	RevokedIDs  map[string]bool    `json:"revokedIds"`
	RevokedKeys map[string]bool    `json:"revokedKeys"`
	NextHostOct int                `json:"nextHostOct"`
}

type Hub struct {
	mu          sync.Mutex
	storePath   string
	ttl         time.Duration
	now         func() time.Time
	devices     map[string]*Device
	revokedIDs  map[string]bool
	revokedKeys map[string]bool
	nextOctet   int
}

func NewHub(ttl time.Duration) *Hub {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Hub{
		ttl:         ttl,
		now:         time.Now,
		devices:     map[string]*Device{},
		revokedIDs:  map[string]bool{},
		revokedKeys: map[string]bool{},
		nextOctet:   2,
	}
}

func OpenHub(storePath string, ttl time.Duration) (*Hub, error) {
	h := NewHub(ttl)
	h.storePath = storePath
	if b, err := os.ReadFile(storePath); err == nil && len(b) > 0 {
		var p persisted
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, err
		}
		if p.Devices != nil {
			h.devices = p.Devices
		}
		if p.RevokedIDs != nil {
			h.revokedIDs = p.RevokedIDs
		}
		if p.RevokedKeys != nil {
			h.revokedKeys = p.RevokedKeys
		}
		if p.NextHostOct >= 2 {
			h.nextOctet = p.NextHostOct
		}
	}
	h.ExpirePending(h.now())
	return h, nil
}

func Fingerprint(pubKey string) string {
	sum := sha256.Sum256([]byte(pubKey))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

func validatePubKey(pub string) error {
	b, err := base64.StdEncoding.DecodeString(pub)
	if err != nil || len(b) != 32 {
		return fmt.Errorf("invalid 32-byte base64 WireGuard public key")
	}
	return nil
}

func (h *Hub) saveLocked() error {
	if h.storePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.storePath), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(persisted{
		Devices:     h.devices,
		RevokedIDs:  h.revokedIDs,
		RevokedKeys: h.revokedKeys,
		NextHostOct: h.nextOctet,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := h.storePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, h.storePath)
}

func (h *Hub) Enroll(id, name, pub, group string) (*Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := validatePubKey(pub); err != nil {
		return nil, err
	}
	if h.revokedIDs[id] || h.revokedKeys[pub] {
		return nil, ErrRevokedCannotJoin
	}
	for _, existing := range h.devices {
		if existing.Status != "expired" && existing.PublicKey == pub {
			return nil, ErrDuplicateKey
		}
	}
	if h.nextOctet > 250 {
		return nil, fmt.Errorf("peer subnet pool exhausted")
	}
	oct := h.nextOctet
	h.nextOctet++
	now := h.now().UTC()
	if group == "" {
		group = "home"
	}
	d := &Device{
		ID:          id,
		Name:        name,
		PublicKey:   pub,
		PeerV4:      fmt.Sprintf("10.77.100.%d/32", oct),
		PeerV6:      fmt.Sprintf("fd77:100::%d/128", oct),
		Group:       group,
		Fingerprint: Fingerprint(pub),
		Status:      "pending",
		CreatedAt:   now,
		ExpiresAt:   now.Add(h.ttl),
	}
	h.devices[id] = d
	if err := h.saveLocked(); err != nil {
		return nil, err
	}
	cp := *d
	return &cp, nil
}

func (h *Hub) Confirm(id, expectedFP string) (*Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.devices[id]
	if !ok {
		return nil, ErrUnknownDevice
	}
	if d.Status == "revoked" || h.revokedIDs[id] {
		return nil, ErrRevokedCannotJoin
	}
	if h.now().UTC().After(d.ExpiresAt) {
		d.Status = "expired"
		_ = h.saveLocked()
		return nil, ErrExpired
	}
	if d.Fingerprint != expectedFP {
		return nil, ErrFingerprint
	}
	d.Status = "active"
	d.ExpiresAt = time.Time{}
	if err := h.saveLocked(); err != nil {
		return nil, err
	}
	cp := *d
	return &cp, nil
}

func (h *Hub) Revoke(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revokedIDs[id] = true
	if d, ok := h.devices[id]; ok {
		h.revokedKeys[d.PublicKey] = true
		d.Status = "revoked"
	}
	return h.saveLocked()
}

func (h *Hub) RotateKey(id, newPub string) (*Device, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := validatePubKey(newPub); err != nil {
		return nil, err
	}
	if h.revokedKeys[newPub] {
		return nil, ErrRevokedCannotJoin
	}
	for _, existing := range h.devices {
		if existing.ID != id && existing.PublicKey == newPub && existing.Status != "expired" {
			return nil, ErrDuplicateKey
		}
	}
	d, ok := h.devices[id]
	if !ok || d.Status != "active" {
		return nil, fmt.Errorf("device not active")
	}
	d.PublicKey = newPub
	d.Fingerprint = Fingerprint(newPub)
	if err := h.saveLocked(); err != nil {
		return nil, err
	}
	cp := *d
	return &cp, nil
}

func (h *Hub) ExpirePending(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed := false
	for _, d := range h.devices {
		if d.Status == "pending" && !d.ExpiresAt.IsZero() && now.UTC().After(d.ExpiresAt) {
			d.Status = "expired"
			changed = true
		}
	}
	if changed {
		_ = h.saveLocked()
	}
}

func (h *Hub) List() []Device {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Device, 0, len(h.devices))
	for _, d := range h.devices {
		out = append(out, *d)
	}
	return out
}

func (h *Hub) ActiveByTunnelIP(ip string) (*Device, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, d := range h.devices {
		if d.Status != "active" {
			continue
		}
		if d.PeerV4 == ip+"/32" || d.PeerV6 == ip+"/128" {
			cp := *d
			return &cp, true
		}
	}
	return nil, false
}

func (h *Hub) BuildPublicPack(id, gwPub, endpoint, profileID, expV4, expV6 string) (PublicConfigPack, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.devices[id]
	if !ok || d.Status != "active" {
		return PublicConfigPack{}, fmt.Errorf("device not active")
	}
	return PublicConfigPack{
		SchemaVersion:      1,
		DeviceID:           d.ID,
		GatewayPublicKey:   gwPub,
		GatewayFingerprint: Fingerprint(gwPub),
		Endpoint:           endpoint,
		TunnelAddresses:    []string{d.PeerV4, d.PeerV6},
		DNSServers:         []string{"10.77.100.1", "fd77:100::1"},
		ProfileID:          profileID,
		ExpectedEgressV4:   expV4,
		ExpectedEgressV6:   expV6,
	}, nil
}
