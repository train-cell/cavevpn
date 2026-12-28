package updates

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Why an update was refused. The app has a sentence for each.
const (
	KeyMissing      = "SIGNING_KEY_MISSING" // this build has no public key, so nothing could be checked
	ConsentRequired = "CONSENT_REQUIRED"    // the person did not turn update checks on
	NotManagedHere  = "NOT_MANAGED_HERE"    // the system's package manager installed this part
	VersionUnknown  = "VERSION_UNKNOWN"     // this build does not say which version it is
	Unreachable     = "SOURCE_UNREACHABLE"
	BadSignature    = "SIGNATURE_INVALID"
	BadManifest     = "MANIFEST_INVALID"
	WrongTarget     = "WRONG_TARGET" // for another part or another system
	Expired         = "MANIFEST_EXPIRED"
	Older           = "VERSION_OLDER"
	Incompatible    = "INCOMPATIBLE"
	Damaged         = "PACKAGE_DAMAGED" // size or checksum differ
	Unsafe          = "PACKAGE_UNSAFE"  // the archive holds something it must not
	CheckFailed     = "SELF_CHECK_FAILED"
	HealthFailed    = "HEALTH_CHECK_FAILED"
	Interrupted     = "INTERRUPTED"
	NoSpace         = "STORAGE_FULL"
	Active          = "ACTIVE_CONNECTION"
)

const (
	manifestSchema = 1
	mostManifest   = 64 << 10
	mostPackage    = 512 << 20
	// The signature covers this line too. A signature made for anything else
	// can therefore never pass as one for an update.
	domain = "cavevpn update manifest v1\n"
)

// Manifest describes one version of one part for one system.
type Manifest struct {
	Schema      int       `json:"schema"`
	Channel     string    `json:"channel"`
	Platform    string    `json:"platform"` // or "any" for data
	Version     string    `json:"version"`
	Released    time.Time `json:"released"`
	Expires     time.Time `json:"expires"`
	File        string    `json:"file"` // next to the manifest
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256"`
	Protocol    int       `json:"protocol"`              // version of the messages between app and service
	UpgradeFrom string    `json:"upgradeFrom,omitempty"` // oldest version that can go straight to this one
}

// envelope is the file as published. Manifest and signature travel together,
// so they can never belong to different releases.
type envelope struct {
	Manifest  string `json:"manifest"`
	Signature string `json:"signature"`
}

// Sign makes the file for a manifest. Only the release tool and tests use it.
func Sign(m Manifest, key ed25519.PrivateKey) ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{
		Manifest:  base64.StdEncoding.EncodeToString(raw),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte(domain), raw...))),
	})
}

// open checks the signature and only then looks at the content.
func open(file []byte, key ed25519.PublicKey) (*Manifest, string) {
	var e envelope
	if len(file) > mostManifest || json.Unmarshal(file, &e) != nil {
		return nil, BadManifest
	}
	raw, err := base64.StdEncoding.DecodeString(e.Manifest)
	if err != nil {
		return nil, BadManifest
	}
	signature, err := base64.StdEncoding.DecodeString(e.Signature)
	if err != nil || len(key) != ed25519.PublicKeySize ||
		!ed25519.Verify(key, append([]byte(domain), raw...), signature) {
		return nil, BadSignature
	}
	var m Manifest
	if json.Unmarshal(raw, &m) != nil {
		return nil, BadManifest
	}
	return &m, ""
}

// Platform is the name of this system in a manifest.
func Platform() string {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	system := map[string]string{"darwin": "macos", "linux": "linux", "windows": "windows"}[runtime.GOOS]
	return system + "-" + arch
}

func platformOf(channel string) string {
	if isData(channel) {
		return "any"
	}
	return Platform()
}

func isData(channel string) bool { return slices.Contains([]string{"atlas", "filters"}, channel) }

// fits checks a signed manifest against this installation.
func (m *Manifest) fits(channel, current, highest string, protocol int, now time.Time) string {
	if m.Schema != manifestSchema {
		return Incompatible
	}
	if m.Channel != channel || m.Platform != platformOf(channel) {
		return WrongTarget
	}
	if _, ok := parseVersion(m.Version); !ok {
		return BadManifest
	}
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != 32 || m.Size <= 0 || m.Size > mostPackage || !plainName(m.File) {
		return BadManifest
	}
	// Next to an unknown version every old one looks new.
	if !released(current) {
		return VersionUnknown
	}
	if m.Expires.IsZero() || !now.Before(m.Expires) {
		return Expired
	}
	// Somebody who controls the server could replay an old, still signed
	// manifest with a known hole. The newest one ever seen is the floor.
	if newer(current, m.Version) || (highest != "" && newer(highest, m.Version)) {
		return Older
	}
	if m.Protocol != protocol || (m.UpgradeFrom != "" && newer(m.UpgradeFrom, current)) {
		return Incompatible
	}
	return ""
}

func plainName(name string) bool {
	return name != "" && len(name) <= 120 && name[0] != '.' &&
		strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") == ""
}
