package gatewaystore

import (
	"database/sql"
	"errors"
	"time"
)

// Status of a device.
const (
	Invited = "invited" // has an address and five minutes, but no key yet
	Pending = "pending" // key known, has not answered from inside the tunnel
	Active  = "active"
	Revoked = "revoked"
	Expired = "expired"
)

// Device is one binding between a key and an address.
type Device struct {
	ID           string
	Name         string
	GroupID      string
	Status       string
	PublicKey    string
	AddressIndex int
	CreatedAt    time.Time
	ExpiresAt    *time.Time
	ActiveAt     *time.Time
	EndedAt      *time.Time
	AccessEndsAt *time.Time // of a guest, set with the invitation
	Replaces     string     // the device that this one is, with its old key
}

const deviceColumns = "id, name, group_id, status, public_key, address_index, created_at, expires_at, active_at, ended_at, access_ends_at, replaces"

func scanDevice(scan func(...any) error) (Device, error) {
	var d Device
	var key, replaces sql.NullString
	var created int64
	var expires, active, ended, access sql.NullInt64
	err := scan(&d.ID, &d.Name, &d.GroupID, &d.Status, &key, &d.AddressIndex, &created, &expires, &active, &ended, &access, &replaces)
	d.PublicKey, d.CreatedAt, d.Replaces = key.String, fromMilli(created), replaces.String
	d.ExpiresAt, d.ActiveAt, d.EndedAt, d.AccessEndsAt = pointer(expires), pointer(active), pointer(ended), pointer(access)
	return d, err
}

// Devices lists everything except bindings that ended more than a day ago
// without ever working. Oldest first, so rows do not jump on the screen.
func (t *Tx) Devices() ([]Device, error) {
	list := []Device{}
	err := t.many("SELECT "+deviceColumns+" FROM device_bindings ORDER BY created_at, rowid", nil, func(scan func(...any) error) error {
		d, err := scanDevice(scan)
		list = append(list, d)
		return err
	})
	return list, err
}

func (t *Tx) Device(id string) (Device, error) {
	return scanDevice(func(into ...any) error {
		return t.one("SELECT "+deviceColumns+" FROM device_bindings WHERE id = ?", []any{id}, into...)
	})
}

// DeviceAt finds the device that owns a tunnel address right now.
func (t *Tx) DeviceAt(index int) (Device, error) {
	return scanDevice(func(into ...any) error {
		// The first condition repeats the one of the index, or SQLite reads the
		// whole table.
		return t.one("SELECT "+deviceColumns+" FROM device_bindings WHERE address_index = ? AND status IN ('invited', 'pending', 'active') AND status <> 'invited'", []any{index}, into...)
	})
}

// Invite reserves the lowest free address for a new device. A guest stays for
// a time that starts now. Nobody else has one.
func (t *Tx) Invite(name, group string, slots int, life, stay time.Duration) (Device, error) {
	used := map[int]bool{}
	if err := t.many("SELECT address_index FROM device_bindings WHERE status IN ('invited', 'pending', 'active')", nil, func(scan func(...any) error) error {
		var i int
		err := scan(&i)
		used[i] = true
		return err
	}); err != nil {
		return Device{}, err
	}
	free := 0
	for used[free] {
		free++
	}
	if free >= slots {
		return Device{}, ErrFull
	}
	end := t.now.Add(life)
	d := Device{ID: NewID("dev"), Name: name, GroupID: group, Status: Invited, AddressIndex: free, CreatedAt: t.now, ExpiresAt: &end}
	var access any
	if stay > 0 {
		at := t.now.Add(stay)
		d.AccessEndsAt, access = &at, at.UnixMilli()
	}
	_, err := t.exec("INSERT INTO device_bindings ("+deviceColumns+") VALUES (?, ?, ?, ?, NULL, ?, ?, ?, NULL, NULL, ?, NULL)",
		d.ID, d.Name, d.GroupID, d.Status, d.AddressIndex, d.CreatedAt.UnixMilli(), end.UnixMilli(), access)
	return d, err
}

// InviteAgain invites a device that is active to come back with another key. It
// stays as it is until then, so an attempt that fails costs nothing.
func (t *Tx) InviteAgain(id string, slots int, life time.Duration) (Device, error) {
	old, err := t.Device(id)
	if err != nil {
		return old, err
	}
	if old.Status != Active {
		return old, ErrConflict
	}
	d, err := t.Invite(old.Name, old.GroupID, slots, life, 0)
	if err != nil {
		return d, err
	}
	if _, err := t.exec("UPDATE device_bindings SET replaces = ?1, access_ends_at = (SELECT access_ends_at FROM device_bindings WHERE id = ?1) WHERE id = ?2", id, d.ID); err != nil {
		return d, err
	}
	return t.Device(d.ID)
}

// Successor is the open invitation that would replace a device.
func (t *Tx) Successor(id string) (Device, error) {
	return scanDevice(func(into ...any) error {
		return t.one("SELECT "+deviceColumns+" FROM device_bindings WHERE replaces = ? AND status IN ('invited', 'pending')", []any{id}, into...)
	})
}

// KeyUsed reports whether a key belongs to a device or was retired.
func (t *Tx) KeyUsed(key string) (bool, error) {
	var n int
	err := t.one("SELECT (SELECT count(*) FROM retired_keys WHERE public_key = ?1) + (SELECT count(*) FROM device_bindings WHERE public_key = ?1)", []any{key}, &n)
	return n > 0, err
}

// RetiredKeys lists keys that must never be accepted again.
func (t *Tx) RetiredKeys() ([]string, error) {
	list := []string{}
	err := t.many("SELECT public_key FROM retired_keys ORDER BY public_key", nil, func(scan func(...any) error) error {
		var k string
		err := scan(&k)
		list = append(list, k)
		return err
	})
	return list, err
}

func (t *Tx) RetireKey(key string) error {
	if key == "" {
		return nil
	}
	_, err := t.exec("INSERT INTO retired_keys (public_key, retired_at) VALUES (?, ?) ON CONFLICT DO NOTHING", key, t.now.UnixMilli())
	return err
}

// step changes a device only from the states it may come from.
func (t *Tx) step(q string, args ...any) error {
	n, err := t.exec(q, args...)
	if err == nil && n == 0 {
		return ErrConflict
	}
	return err
}

// BindKey gives an invited device its key.
func (t *Tx) BindKey(id, key string) error {
	if used, err := t.KeyUsed(key); err != nil || used {
		return errors.Join(err, ErrConflict)
	}
	return t.step("UPDATE device_bindings SET public_key = ?, status = 'pending' WHERE id = ? AND status = 'invited' AND expires_at > ?", key, id, t.now.UnixMilli())
}

// Activate ends the waiting of a device that answered from inside. When it
// replaces another one it becomes what that one is now, and the old key ends.
func (t *Tx) Activate(id string) error {
	d, err := t.Device(id)
	if err != nil {
		return err
	}
	if d.Replaces != "" {
		old, err := t.Device(d.Replaces)
		if err != nil || old.Status != Active {
			return errors.Join(err, ErrConflict)
		}
		if err := t.step("UPDATE device_bindings SET (name, group_id, access_ends_at) = (SELECT name, group_id, access_ends_at FROM device_bindings WHERE id = ?) WHERE id = ?", old.ID, id); err != nil {
			return err
		}
		if err := t.activate(id); err != nil {
			return err
		}
		return errors.Join(t.Revoke(old.ID), t.Forget(old.ID))
	}
	return t.activate(id)
}

func (t *Tx) activate(id string) error {
	return t.step("UPDATE device_bindings SET status = 'active', active_at = coalesce(active_at, ?1), expires_at = NULL WHERE id = ?2 AND status = 'pending' AND expires_at > ?1 AND coalesce(access_ends_at > ?1, true)", t.now.UnixMilli(), id)
}

// ReplaceKey retires the old key and waits for the device to answer with the
// new one.
func (t *Tx) ReplaceKey(id, key string, life time.Duration) error {
	d, err := t.Device(id)
	if err != nil {
		return err
	}
	if used, err := t.KeyUsed(key); err != nil || used {
		return errors.Join(err, ErrConflict)
	}
	if err := t.RetireKey(d.PublicKey); err != nil {
		return err
	}
	return t.step("UPDATE device_bindings SET public_key = ?, status = 'pending', expires_at = ? WHERE id = ? AND status = 'active'", key, t.now.Add(life).UnixMilli(), id)
}

// Revoke ends a device for good, and with it the invitation to come back with
// another key.
func (t *Tx) Revoke(id string) error {
	d, err := t.Device(id)
	if err != nil {
		return err
	}
	if d.Status == Revoked {
		return nil
	}
	if next, err := t.Successor(id); err == nil {
		err = t.end(next)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	if err := t.RetireKey(d.PublicKey); err != nil {
		return err
	}
	return t.step("UPDATE device_bindings SET status = 'revoked', ended_at = ?, expires_at = NULL WHERE id = ?", t.now.UnixMilli(), id)
}

// Forget removes the line of a device that has ended.
func (t *Tx) Forget(id string) error {
	return t.step("DELETE FROM device_bindings WHERE id = ? AND status IN ('revoked', 'expired')", id)
}

// Expire ends invitations and guests whose time is over and returns them as
// they were. The key of one that never became active may be invited again. The
// one of a guest may not.
func (t *Tx) Expire() ([]Device, error) {
	var list []Device
	if err := t.many("SELECT "+deviceColumns+" FROM device_bindings WHERE status IN ('invited', 'pending') AND expires_at <= ?1 OR status IN ('invited', 'pending', 'active') AND access_ends_at <= ?1 ORDER BY status = 'active'", []any{t.now.UnixMilli()}, func(scan func(...any) error) error {
		d, err := scanDevice(scan)
		list = append(list, d)
		return err
	}); err != nil {
		return nil, err
	}
	for _, d := range list {
		var err error
		if d.Status == Active {
			err = errors.Join(t.Revoke(d.ID), t.Audit(Event{Type: "device.ended", Role: "gateway", Result: "ok"}))
		} else {
			err = t.end(d)
		}
		if err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (t *Tx) end(d Device) error {
	return t.step("UPDATE device_bindings SET status = 'expired', ended_at = ?, expires_at = NULL, public_key = NULL WHERE id = ? AND status IN ('invited', 'pending')", t.now.UnixMilli(), d.ID)
}

// Cancel ends one invitation early.
func (t *Tx) Cancel(id string) error {
	d, err := t.Device(id)
	if err != nil {
		return err
	}
	return t.end(d)
}

// NextExpiry is when the next invitation or guest ends.
func (t *Tx) NextExpiry() (time.Time, bool, error) {
	var ms sql.NullInt64
	err := t.one(`SELECT min(at) FROM (
		SELECT expires_at AS at FROM device_bindings WHERE status IN ('invited', 'pending')
		UNION ALL SELECT access_ends_at FROM device_bindings WHERE status IN ('invited', 'pending', 'active'))`, nil, &ms)
	return fromMilli(ms.Int64), ms.Valid, err
}

// Rename changes what people see.
func (t *Tx) Rename(id, name string) error {
	return t.step("UPDATE device_bindings SET name = ? WHERE id = ?", name, id)
}

// Move puts a device into another group.
func (t *Tx) Move(id, group string) error {
	return t.step("UPDATE device_bindings SET group_id = ? WHERE id = ? AND status IN ('invited', 'pending', 'active')", group, id)
}

// Group is a set of devices that share a profile.
type Group struct {
	ID   string
	Name string
}

func (t *Tx) Groups() ([]Group, error) {
	list := []Group{}
	err := t.many("SELECT id, name FROM device_groups ORDER BY created_at, rowid", nil, func(scan func(...any) error) error {
		var g Group
		err := scan(&g.ID, &g.Name)
		list = append(list, g)
		return err
	})
	return list, err
}

func (t *Tx) PutGroup(id, name string) error {
	_, err := t.exec("INSERT INTO device_groups (id, name, created_at) VALUES (?, ?, ?) ON CONFLICT (id) DO UPDATE SET name = excluded.name", id, name, t.now.UnixMilli())
	return err
}

// DropGroup refuses while a device still belongs to it. Lines of ended
// devices do not count.
func (t *Tx) DropGroup(id, moveEndedTo string) error {
	if _, err := t.exec("UPDATE device_bindings SET group_id = ? WHERE group_id = ? AND status IN ('revoked', 'expired')", moveEndedTo, id); err != nil {
		return err
	}
	return t.step("DELETE FROM device_groups WHERE id = ?", id)
}

func (t *Tx) ProfileNames() (map[string]string, error) {
	out := map[string]string{}
	err := t.many("SELECT id, name FROM profiles", nil, func(scan func(...any) error) error {
		var id, name string
		err := scan(&id, &name)
		out[id] = name
		return err
	})
	return out, err
}

func (t *Tx) PutProfileName(id, name string) error {
	_, err := t.exec("INSERT INTO profiles (id, name) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET name = excluded.name", id, name)
	return err
}

func (t *Tx) DropProfileName(id string) error {
	_, err := t.exec("DELETE FROM profiles WHERE id = ?", id)
	return err
}
