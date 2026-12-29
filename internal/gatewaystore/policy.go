package gatewaystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// ActivePolicy returns the version in force.
func (t *Tx) ActivePolicy() (netstate.Policy, error) {
	var p netstate.Policy
	var raw string
	if err := t.one("SELECT policy FROM policy_revisions WHERE state = 'active'", nil, &raw); errors.Is(err, ErrNotFound) {
		return p, ErrNoPolicy
	} else if err != nil {
		return p, err
	}
	return p, json.Unmarshal([]byte(raw), &p)
}

// SavePolicy makes p the version in force. Older versions are never edited.
func (t *Tx) SavePolicy(p netstate.Policy) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var parent any
	if old, err := t.ActivePolicy(); err == nil {
		if old.Revision == p.Revision {
			return nil
		}
		parent = int64(old.Revision)
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	if _, err := t.exec("UPDATE policy_revisions SET state = 'replaced' WHERE state = 'active'"); err != nil {
		return err
	}
	// The helper decides which number is in force. After its files were lost it
	// counts from the beginning again and may meet an old number here.
	_, err = t.exec(`INSERT INTO policy_revisions (revision, parent, policy, state, created_at) VALUES (?, ?, ?, 'active', ?)
		ON CONFLICT (revision) DO UPDATE SET parent = excluded.parent, policy = excluded.policy, state = 'active', created_at = excluded.created_at`,
		int64(p.Revision), parent, string(raw), t.now.UnixMilli())
	return err
}

// Stages of a change.
const (
	Previewed  = "previewed"
	Applying   = "applying"
	Waiting    = "waiting"
	Confirmed  = "confirmed"
	RolledBack = "rolled-back"
	Failed     = "failed"
)

// Operation is one change from preview to end.
type Operation struct {
	ID           string
	Kind         string
	Login        string // the sign-in that saw the preview
	BaseRevision uint64
	Policy       netstate.Policy
	Preview      json.RawMessage
	Names        json.RawMessage // names that take effect with the change
	Stage        string
	Reason       string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	AppliedAt    *time.Time
	SettledAt    *time.Time
}

const operationColumns = "id, kind, login, base_revision, policy, preview, names, stage, reason, created_at, expires_at, applied_at, settled_at"

func scanOperation(scan func(...any) error) (Operation, error) {
	var o Operation
	var policy, preview, names string
	var base, created, expires int64
	var applied, settled sql.NullInt64
	if err := scan(&o.ID, &o.Kind, &o.Login, &base, &policy, &preview, &names, &o.Stage, &o.Reason, &created, &expires, &applied, &settled); err != nil {
		return o, err
	}
	o.BaseRevision, o.Preview, o.Names = uint64(base), json.RawMessage(preview), json.RawMessage(names)
	o.CreatedAt, o.ExpiresAt, o.AppliedAt, o.SettledAt = fromMilli(created), fromMilli(expires), pointer(applied), pointer(settled)
	return o, json.Unmarshal([]byte(policy), &o.Policy)
}

func (t *Tx) Operation(id string) (Operation, error) {
	return scanOperation(func(into ...any) error {
		return t.one("SELECT "+operationColumns+" FROM operations WHERE id = ?", []any{id}, into...)
	})
}

// CurrentOperation is the one being applied or waiting for confirmation.
func (t *Tx) CurrentOperation() (Operation, error) {
	return scanOperation(func(into ...any) error {
		return t.one("SELECT "+operationColumns+" FROM operations WHERE stage IN ('applying', 'waiting')", nil, into...)
	})
}

// LastOperation is the newest one that ended.
func (t *Tx) LastOperation() (Operation, error) {
	return scanOperation(func(into ...any) error {
		return t.one("SELECT "+operationColumns+" FROM operations WHERE settled_at IS NOT NULL ORDER BY settled_at DESC LIMIT 1", nil, into...)
	})
}

// AddOperation stores a preview.
func (t *Tx) AddOperation(o Operation) error {
	raw, err := json.Marshal(o.Policy)
	if err != nil {
		return err
	}
	_, err = t.exec("INSERT INTO operations ("+operationColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, 'previewed', '', ?, ?, NULL, NULL)",
		o.ID, o.Kind, o.Login, int64(o.BaseRevision), string(raw), string(o.Preview), string(o.Names), o.CreatedAt.UnixMilli(), o.ExpiresAt.UnixMilli())
	return err
}

// Advance moves an operation one stage. A stage is reached once: a second
// apply of the same change finds nothing to advance.
func (t *Tx) Advance(id string, from []string, to, reason string) error {
	args := []any{to, reason}
	set := "stage = ?, reason = ?"
	switch to {
	case Waiting:
		set += ", applied_at = ?"
		args = append(args, t.now.UnixMilli())
	case Confirmed, RolledBack, Failed:
		set += ", settled_at = ?"
		args = append(args, t.now.UnixMilli())
	}
	args = append(args, id)
	for _, s := range from {
		args = append(args, s)
	}
	return t.step("UPDATE operations SET "+set+" WHERE id = ? AND stage IN ("+placeholders(len(from))+")", args...)
}
