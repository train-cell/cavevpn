// Package updates implements signed, monotonic, non-disruptive package updates
// (P10-07, BE-10, E10-07, E13-02):
//   - Separate Ed25519 signing key (pending => production updater disabled,
//     ephemeral test keys used ONLY in tests/lab).
//   - Verifies Ed25519 signature, SHA-256 digest, semver monotonicity (rejects
//     downgrades), schema compatibility, and refuses install while VPN is active
//     until the user chooses a safe time.
//   - Supports atomic rollback to the previous verified version on failure.
package updates

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var (
	ErrUpdateRejected = errors.New("UPDATE_REJECTED")
	ErrDeferActiveVPN = errors.New("UPDATE_DEFERRED: active VPN connection; choose explicit install time")
)

type Package struct {
	Channel       string
	Version       string
	SchemaVersion int
	Body          []byte
	SHA256        string
	Signature     []byte
}

type Manager struct {
	pub       ed25519.PublicKey
	current   string
	previous  string
	maxSchema int
	vpnActive bool
	enabled   bool // false in release package while the signing key is pending
}

func New(pub ed25519.PublicKey, current string, maxSchema int, enabled bool) *Manager {
	return &Manager{
		pub:       pub,
		current:   current,
		previous:  current,
		maxSchema: maxSchema,
		enabled:   enabled,
	}
}

func (m *Manager) SetVPNActive(active bool) { m.vpnActive = active }
func (m *Manager) Current() string          { return m.current }

func compareSemver(a, b string) (int, error) {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	if len(pa) != 3 || len(pb) != 3 {
		return 0, fmt.Errorf("invalid semver %q vs %q", a, b)
	}
	for i := 0; i < 3; i++ {
		na, err1 := strconv.Atoi(pa[i])
		nb, err2 := strconv.Atoi(pb[i])
		if err1 != nil || err2 != nil {
			return 0, fmt.Errorf("non-numeric semver")
		}
		if na != nb {
			if na > nb {
				return 1, nil
			}
			return -1, nil
		}
	}
	return 0, nil
}

func Digest(body []byte) string {
	h := sha256.Sum256(body)
	return hex.EncodeToString(h[:])
}

func Sign(priv ed25519.PrivateKey, body []byte) []byte {
	return ed25519.Sign(priv, body)
}

func (m *Manager) Verify(p Package) error {
	if !m.enabled || len(m.pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: updater disabled (production signing key pending)", ErrUpdateRejected)
	}
	if p.SHA256 != "" && Digest(p.Body) != p.SHA256 {
		return fmt.Errorf("%w: sha256 digest mismatch", ErrUpdateRejected)
	}
	if !ed25519.Verify(m.pub, p.Body, p.Signature) {
		return fmt.Errorf("%w: invalid Ed25519 signature", ErrUpdateRejected)
	}
	cmp, err := compareSemver(p.Version, m.current)
	if err != nil || cmp <= 0 {
		return fmt.Errorf("%w: downgrade or same version %s <= %s rejected", ErrUpdateRejected, p.Version, m.current)
	}
	if p.SchemaVersion > m.maxSchema {
		return fmt.Errorf("%w: incompatible schema %d > %d", ErrUpdateRejected, p.SchemaVersion, m.maxSchema)
	}
	return nil
}

// Install verifies the package; if VPN is active and forceNow is false, defers
// cleanly without changing the installed version or dropping the tunnel (E10-07).
func (m *Manager) Install(p Package, forceNow bool) error {
	if err := m.Verify(p); err != nil {
		return err
	}
	if m.vpnActive && !forceNow {
		return ErrDeferActiveVPN
	}
	m.previous = m.current
	m.current = p.Version
	return nil
}

// Rollback restores the last verified compatible version (E13-02).
func (m *Manager) Rollback() string {
	m.current = m.previous
	return m.current
}
