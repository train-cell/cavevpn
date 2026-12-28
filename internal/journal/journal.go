// Package journal is the durable write-ahead record of agent resource changes
// (BE-08, P05-02): atomic fsync writes, ownership registry, external-change
// conflict detection (RESTORE_CONFLICT), persistent peer revocations that
// survive crash/rollback, and an independent watchdog interface.
package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	ErrRestoreConflict = errors.New("RESTORE_CONFLICT: resource modified externally since agent write")
	ErrStorageFull     = errors.New("STORAGE_FULL: cannot safely persist journal")
)

type Entry struct {
	OpID         string `json:"op_id"`
	ResourceKey  string `json:"resource_key"` // e.g. "nft:cavevpn", "dns:eth0", "wg:wg0"
	Intent       string `json:"intent"`
	Owner        string `json:"owner"`
	PrevValue    string `json:"prev_value"`
	AppliedValue string `json:"applied_value"`
	Undo         string `json:"undo"`
	Stage        string `json:"stage"`
	Generation   uint64 `json:"generation"`
	Done         bool   `json:"done"`
}

type State struct {
	Entries      []Entry           `json:"entries"`
	Owned        map[string]string `json:"owned"`         // resource_key -> last applied value by Cave VPN
	RevokedPeers map[string]bool   `json:"revoked_peers"` // never cleared by rollback or crash recovery
}

type Journal struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	state    State
}

func Open(path string) (*Journal, error) {
	return OpenWithLimit(path, 4*1024*1024)
}

func OpenWithLimit(path string, maxBytes int64) (*Journal, error) {
	j := &Journal{
		path:     path,
		maxBytes: maxBytes,
		state: State{
			Owned:        map[string]string{},
			RevokedPeers: map[string]bool{},
		},
	}
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		if err := json.Unmarshal(b, &j.state); err != nil {
			return nil, fmt.Errorf("corrupt journal: %w", err)
		}
		if j.state.Owned == nil {
			j.state.Owned = map[string]string{}
		}
		if j.state.RevokedPeers == nil {
			j.state.RevokedPeers = map[string]bool{}
		}
	}
	return j, nil
}

// Append records intent BEFORE an irreversible OS change; idempotent by OpID
// so two consecutive crashes never duplicate the same owned resource (P05-02).
func (j *Journal) Append(e Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.state.Entries {
		if j.state.Entries[i].OpID == e.OpID && j.state.Entries[i].ResourceKey == e.ResourceKey {
			j.state.Entries[i] = e
			if e.ResourceKey != "" {
				j.state.Owned[e.ResourceKey] = e.AppliedValue
			}
			return j.flushLocked()
		}
	}
	j.state.Entries = append(j.state.Entries, e)
	if e.ResourceKey != "" {
		j.state.Owned[e.ResourceKey] = e.AppliedValue
	}
	return j.flushLocked()
}

func (j *Journal) MarkDone(opID string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.state.Entries {
		if j.state.Entries[i].OpID == opID {
			j.state.Entries[i].Done = true
		}
	}
	return j.flushLocked()
}

func (j *Journal) Pending() []Entry {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []Entry
	for _, e := range j.state.Entries {
		if !e.Done {
			out = append(out, e)
		}
	}
	return out
}

// RecordRevocation persists a revoked peer ID so rollback/crash recovery
// NEVER restores a stolen/revoked peer (section 4 & P05-02).
func (j *Journal) RecordRevocation(peerID string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.state.RevokedPeers[peerID] = true
	return j.flushLocked()
}

func (j *Journal) IsRevoked(peerID string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state.RevokedPeers[peerID]
}

// Reconcile compares pending entries against current observed OS state.
// If currentOS[resourceKey] differs from what Cave VPN wrote, it reports
// RESTORE_CONFLICT instead of clobbering third-party changes (BE-08).
// Returns undo actions safe to execute and any conflicting resource keys.
func (j *Journal) Reconcile(currentOS map[string]string) (undo []Entry, conflicts []string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	seenRes := map[string]bool{}
	for i := len(j.state.Entries) - 1; i >= 0; i-- {
		e := j.state.Entries[i]
		if e.Done || seenRes[e.ResourceKey] {
			continue
		}
		seenRes[e.ResourceKey] = true
		if cur, ok := currentOS[e.ResourceKey]; ok && e.AppliedValue != "" && cur != e.AppliedValue && cur != e.PrevValue {
			conflicts = append(conflicts, e.ResourceKey)
			continue
		}
		undo = append(undo, e)
	}
	return undo, conflicts
}

func (j *Journal) ReleaseOwned(resourceKey string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	delete(j.state.Owned, resourceKey)
	return j.flushLocked()
}

func (j *Journal) OwnedKeys() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.state.Owned))
	for k := range j.state.Owned {
		out = append(out, k)
	}
	return out
}

func (j *Journal) flushLocked() error {
	b, err := json.MarshalIndent(j.state, "", "  ")
	if err != nil {
		return err
	}
	if j.maxBytes > 0 && int64(len(b)) > j.maxBytes {
		return ErrStorageFull
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	tmp := j.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, j.path)
}

// Watchdog runs an independent confirmation deadline; closing the UI never
// cancels an armed watchdog (BE-08).
type Watchdog struct {
	mu       sync.Mutex
	timer    *time.Timer
	armedOp  string
	onExpire func(opID string)
}

func NewWatchdog(onExpire func(opID string)) *Watchdog {
	return &Watchdog{onExpire: onExpire}
}

func (w *Watchdog) Arm(opID string, d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer != nil {
		w.timer.Stop()
	}
	w.armedOp = opID
	w.timer = time.AfterFunc(d, func() {
		w.mu.Lock()
		op := w.armedOp
		w.armedOp = ""
		w.mu.Unlock()
		if op != "" && w.onExpire != nil {
			w.onExpire(op)
		}
	})
}

func (w *Watchdog) Confirm(opID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.armedOp != opID {
		return false
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.armedOp = ""
	return true
}
