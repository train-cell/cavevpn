package gatewaystore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// BackupKind marks a backup file.
const BackupKind = "cavevpn-gateway-backup"

// Backup is everything needed to set a gateway up again, and nothing that
// would let somebody else pretend to be it: no private key, no password, no
// session, no statistics.
type Backup struct {
	SchemaVersion int               `json:"schemaVersion"`
	Kind          string            `json:"kind"`
	CreatedAt     time.Time         `json:"createdAt"`
	GatewayKey    string            `json:"gatewayPublicKey"`
	Label         string            `json:"label"`
	Policy        netstate.Policy   `json:"policy"`
	Groups        []Group           `json:"groups"`
	Profiles      map[string]string `json:"profiles"`
	Devices       []BackupDevice    `json:"devices"`
	RetiredKeys   []string          `json:"retiredKeys"`
	Settings      map[string]string `json:"settings"`
}

// BackupDevice is the public side of one device.
type BackupDevice struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	GroupID      string    `json:"groupId"`
	PublicKey    string    `json:"publicKey"`
	AddressIndex int       `json:"addressIndex"`
	CreatedAt    time.Time `json:"createdAt"`
}

// portable are the settings that mean the same on another machine.
var portable = []string{"audit", "history"}

// Export collects a backup.
func (t *Tx) Export(gatewayKey string) (Backup, error) {
	b := Backup{SchemaVersion: 1, Kind: BackupKind, CreatedAt: t.now, GatewayKey: gatewayKey, Devices: []BackupDevice{}, Settings: map[string]string{}}
	i, err := t.Installation()
	if err != nil {
		return b, err
	}
	b.Label = i.Label
	if b.Policy, err = t.ActivePolicy(); err != nil {
		return b, err
	}
	if b.Groups, err = t.Groups(); err != nil {
		return b, err
	}
	if b.Profiles, err = t.ProfileNames(); err != nil {
		return b, err
	}
	if b.RetiredKeys, err = t.RetiredKeys(); err != nil {
		return b, err
	}
	list, err := t.Devices()
	if err != nil {
		return b, err
	}
	for _, d := range list {
		if d.Status == Active {
			b.Devices = append(b.Devices, BackupDevice{d.ID, d.Name, d.GroupID, d.PublicKey, d.AddressIndex, d.CreatedAt})
		}
	}
	return b, t.many("SELECT key, value FROM settings", nil, func(scan func(...any) error) error {
		var k, v string
		err := scan(&k, &v)
		if slices.Contains(portable, k) {
			b.Settings[k] = v
		}
		return err
	})
}

// envelope carries a hash, so a damaged file is noticed before anything
// changes. It is no signature: whoever can edit the file can edit the hash.
// That is why Unknown exists.
type envelope struct {
	SHA256 string          `json:"sha256"`
	Backup json.RawMessage `json:"backup"`
}

// Encode writes a backup file.
func (b Backup) Encode() ([]byte, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return json.Marshal(envelope{hex.EncodeToString(sum[:]), raw})
}

// ErrDamaged means that the content does not match its hash or is no backup.
var ErrDamaged = errors.New("the backup is damaged")

// DecodeBackup reads and checks a backup file.
func DecodeBackup(file []byte) (Backup, error) {
	var e envelope
	var b Backup
	if Strict(file, &e) != nil {
		return b, ErrDamaged
	}
	sum := sha256.Sum256(e.Backup)
	if hex.EncodeToString(sum[:]) != e.SHA256 || Strict(e.Backup, &b) != nil {
		return b, ErrDamaged
	}
	if b.SchemaVersion != 1 || b.Kind != BackupKind {
		return b, ErrNewer
	}
	return b, nil
}

// Strict decodes one JSON document and refuses unknown fields and trailing text.
func Strict(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrDamaged
	}
	return nil
}

// Unknown lists the devices of a backup that would get in and whose key no
// device of this gateway has now. After the loss of the database that is all of
// them. Otherwise one of them may belong to somebody who could write to the
// file, so the owner has to know each one.
func (t *Tx) Unknown(b Backup) ([]BackupDevice, error) {
	now, err := t.Devices()
	if err != nil {
		return nil, err
	}
	retired, err := t.RetiredKeys()
	if err != nil {
		return nil, err
	}
	out := []BackupDevice{}
	for _, d := range b.Devices {
		if !holds(now, d.PublicKey) && !slices.Contains(retired, d.PublicKey) && !slices.Contains(b.RetiredKeys, d.PublicKey) {
			out = append(out, d)
		}
	}
	return out, nil
}

// holds reports whether a confirmed device has this key.
func holds(list []Device, key string) bool {
	return slices.ContainsFunc(list, func(d Device) bool { return d.Status == Active && d.PublicKey == key })
}

// Import replaces devices, groups and names with the ones of a backup. Keys
// that were retired here or there stay retired. On another machine the gateway
// has another key, so its devices have to be confirmed again: they come back
// as expired lines the owner can invite from. So does an unknown device whose
// ID is not in admit. The answer is how many came back that way.
//
// The policy is not switched here. It goes through a change like any other.
func (t *Tx) Import(b Backup, sameGateway bool, admit []string) (expired int, err error) {
	for _, k := range b.RetiredKeys {
		if err := t.RetireKey(k); err != nil {
			return 0, err
		}
	}
	// What is connected now and unknown to the backup would come back with a
	// stolen file, so it is retired as well.
	now, err := t.Devices()
	if err != nil {
		return 0, err
	}
	for _, d := range now {
		if d.PublicKey != "" && !slices.ContainsFunc(b.Devices, func(x BackupDevice) bool { return x.PublicKey == d.PublicKey }) {
			if err := t.RetireKey(d.PublicKey); err != nil {
				return 0, err
			}
		}
	}
	if _, err := t.exec("DELETE FROM device_bindings"); err != nil {
		return 0, err
	}
	for _, g := range b.Groups {
		if err := t.PutGroup(g.ID, g.Name); err != nil {
			return 0, err
		}
	}
	for id, name := range b.Profiles {
		if err := t.PutProfileName(id, name); err != nil {
			return 0, err
		}
	}
	for k, v := range b.Settings {
		if !slices.Contains(portable, k) || v != "on" && v != "off" {
			continue
		}
		if err := t.Set(k, v); err != nil {
			return 0, err
		}
	}
	if b.Label != "" {
		if err := t.SetLabel(b.Label); err != nil {
			return 0, err
		}
	}
	retired, err := t.RetiredKeys()
	if err != nil {
		return 0, err
	}
	for _, d := range b.Devices {
		status, key, ended := Active, any(d.PublicKey), any(nil)
		if !sameGateway || slices.Contains(retired, d.PublicKey) || !holds(now, d.PublicKey) && !slices.Contains(admit, d.ID) {
			status, key, ended = Expired, nil, t.now.UnixMilli()
			expired++
		}
		if _, err := t.exec("INSERT INTO device_bindings ("+deviceColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)",
			d.ID, d.Name, d.GroupID, status, key, d.AddressIndex, d.CreatedAt.UnixMilli(), d.CreatedAt.UnixMilli(), ended); err != nil {
			return 0, err
		}
	}
	// Whoever restores a gateway starts with a new sign-in.
	return expired, t.EndAllSessions()
}
