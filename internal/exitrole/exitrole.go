// Package exitrole keeps the list of computers that may leave through an exit
// server, and writes the file each of them imports.
//
// An exit server has no management interface and no database. Its owner
// manages it over SSH, and this list is a small file only root can read.
package exitrole

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Group is the one group of an exit server.
const Group = "devices"

// Device is a computer that may use this server.
type Device struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	PublicKey string    `json:"publicKey"`
	Index     int       `json:"index"` // names its addresses
	CreatedAt time.Time `json:"createdAt"`
}

// Code is what people compare.
func (d Device) Code() string { return netstate.KeyCode(d.PublicKey) }

// Roster is the list.
type Roster struct {
	SchemaVersion int      `json:"schemaVersion"`
	Devices       []Device `json:"devices"`
}

// Reasons a device cannot be added.
var (
	ErrBadKey = errors.New("not a WireGuard public key")
	ErrOwnKey = errors.New("this is the key of the server itself")
	ErrFull   = errors.New("no address is left")
)

// Load reads the list. A missing file is an empty list.
func Load(path string) (Roster, error) {
	r := Roster{SchemaVersion: 1}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	if r.SchemaVersion != 1 {
		return r, errors.New("the list of devices belongs to a newer version")
	}
	return r, nil
}

// Save writes the list.
func (r Roster) Save(path string) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return nethelper.WriteFile(path, append(b, '\n'), 0o600)
}

// Add enrolls a key. The same key keeps its place, so running a command again
// gives the same result.
func (r *Roster) Add(h netstate.Host, serverKey, key, label string, now time.Time) (Device, error) {
	if _, err := netstate.ParseKey(key); err != nil {
		return Device{}, ErrBadKey
	}
	if key == serverKey {
		return Device{}, ErrOwnKey
	}
	for i := range r.Devices {
		if r.Devices[i].PublicKey == key {
			if label != "" {
				r.Devices[i].Label = label
			}
			return r.Devices[i], nil
		}
	}
	d := Device{ID: gatewaystore.NewID("dev"), Label: label, PublicKey: key, CreatedAt: now.UTC().Truncate(time.Second)}
	for slices.ContainsFunc(r.Devices, func(x Device) bool { return x.Index == d.Index }) {
		d.Index++
	}
	if d.Index >= h.DeviceSlots() {
		return Device{}, ErrFull
	}
	r.Devices = append(r.Devices, d)
	return d, nil
}

// Find returns the device with a code. Spaces, dashes and case do not matter.
func (r Roster) Find(code string) (Device, bool) {
	for _, d := range r.Devices {
		if netstate.SameCode(d.Code(), code) {
			return d, true
		}
	}
	return Device{}, false
}

// Remove takes a device off the list.
func (r *Roster) Remove(id string) {
	r.Devices = slices.DeleteFunc(r.Devices, func(d Device) bool { return d.ID == id })
}

// Peer is the device the way the helper wants it.
func (d Device) Peer(h netstate.Host) netstate.Peer {
	v4, v6, _ := h.Device(d.Index)
	return netstate.Peer{ID: d.ID, PublicKey: d.PublicKey, Address4: v4.Addr(), Address6: v6.Addr(), GroupID: Group, State: netstate.PeerActive}
}

// File is what the computer imports, in the shape of the shared contract. It
// holds public data only.
type File struct {
	SchemaVersion   int            `json:"schemaVersion"`
	Role            string         `json:"role"`
	Label           string         `json:"label,omitempty"`
	Endpoint        string         `json:"endpoint"`
	ExitPublicKey   string         `json:"exitPublicKey"`
	DevicePublicKey string         `json:"devicePublicKey"`
	DeviceAddresses []netip.Prefix `json:"deviceAddresses"`
	AllowedIPs      []netip.Prefix `json:"allowedIps"`
	TunnelDNS       []netip.Addr   `json:"tunnelDns"`
	ExpectedV4      netip.Addr     `json:"expectedEgressV4,omitzero"`
	ExpectedV6      netip.Addr     `json:"expectedEgressV6,omitzero"`
	MTU             int            `json:"mtu,omitempty"`
	Keepalive       int            `json:"keepalive,omitempty"`
}

// keepalive holds the way back open through a home router.
const keepalive = 25

// File writes down how a device reaches this server. A family the server does
// not have is left out, and the app then blocks it instead of guessing.
func (d Device) File(h netstate.Host, serverKey string, v4, v6 bool) File {
	a4, a6, _ := h.Device(d.Index)
	f := File{
		SchemaVersion: 1, Role: "exit", Label: h.Name, Endpoint: netip.AddrPortFrom(h.Endpoints[0], h.ListenPort).String(), ExitPublicKey: serverKey,
		DevicePublicKey: d.PublicKey, MTU: h.MTU, Keepalive: keepalive,
	}
	if f.MTU == 0 {
		f.MTU = 1420
	}
	if v4 {
		f.DeviceAddresses = append(f.DeviceAddresses, a4)
		f.AllowedIPs = append(f.AllowedIPs, netip.MustParsePrefix("0.0.0.0/0"))
		f.TunnelDNS = append(f.TunnelDNS, h.Resolver4(1))
		f.ExpectedV4 = h.Public4
	}
	if v6 {
		f.DeviceAddresses = append(f.DeviceAddresses, a6)
		f.AllowedIPs = append(f.AllowedIPs, netip.MustParsePrefix("::/0"))
		f.TunnelDNS = append(f.TunnelDNS, h.Resolver6(1))
		f.ExpectedV6 = h.Public6
	}
	return f
}

// Encode writes the file.
func (f File) Encode() ([]byte, error) {
	b, err := json.MarshalIndent(f, "", "  ")
	return append(b, '\n'), err
}

// Parse reads such a file, for a gateway that uses this server as its exit.
func Parse(b []byte) (File, error) {
	var f File
	if err := gatewaystore.Strict(b, &f); err != nil {
		return f, err
	}
	if f.SchemaVersion != 1 || f.Role != "exit" || len(f.DeviceAddresses) == 0 {
		return f, errors.New("not an exit file")
	}
	return f, nil
}
