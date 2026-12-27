// Package changes implements preview/apply/confirm/rollback with mandatory
// revision locking (E08-05), single-use apply, before/after diff, affected
// device counts, and an independent watchdog (P06-05, T09).
package changes

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	ErrUnknownChange  = errors.New("unknown change")
	ErrStaleRevision  = errors.New("STALE_REVISION")
	ErrExpired        = errors.New("preview expired")
	ErrAlreadyApplied = errors.New("change already applied")
	ErrNotApplied     = errors.New("change not applied")
)

type Change struct {
	ID              string    `json:"id"`
	BaseRevision    uint64    `json:"baseRevision"`
	TargetRevision  uint64    `json:"targetRevision"`
	Kind            string    `json:"kind"` // firewall | dns | profile | exception | group
	Before          string    `json:"before"`
	After           string    `json:"after"`
	AffectedDevices int       `json:"affectedDevices"`
	Risks           []string  `json:"risks"`
	ExpiresAt       time.Time `json:"expiresAt"`
	Applied         bool      `json:"applied"`
	AppliedAt       time.Time `json:"appliedAt,omitempty"`
	Confirmed       bool      `json:"confirmed"`
	RolledBack      bool      `json:"rolledBack"`
	OwnerSession    string    `json:"-"`
}

type Manager struct {
	mu           sync.Mutex
	pending      map[string]*Change
	revision     uint64
	nextID       uint64
	watchdog     time.Duration
	now          func() time.Time
	lastSafe     string
	currentState string
}

func NewManager(watchdog time.Duration) *Manager {
	if watchdog <= 0 {
		watchdog = 60 * time.Second
	}
	return &Manager{
		pending:      map[string]*Change{},
		watchdog:     watchdog,
		now:          time.Now,
		lastSafe:     "baseline-safe",
		currentState: "baseline-safe",
	}
}

func (m *Manager) Revision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

func (m *Manager) CurrentState() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentState
}

func (m *Manager) Preview(kind, after string, affected int, risks []string, sessionID string) *Change {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	c := &Change{
		ID:              fmt.Sprintf("chg-%04d", m.nextID),
		BaseRevision:    m.revision,
		TargetRevision:  m.revision + 1,
		Kind:            kind,
		Before:          m.currentState,
		After:           after,
		AffectedDevices: affected,
		Risks:           risks,
		ExpiresAt:       m.now().UTC().Add(60 * time.Second),
		OwnerSession:    sessionID,
	}
	m.pending[c.ID] = c
	cp := *c
	return &cp
}

// Apply enforces expectedRevision == current revision (E08-05 concurrent admin
// conflict), preview expiry, and single-use execution.
func (m *Manager) Apply(id string, expectedRev uint64) (*Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.pending[id]
	if !ok {
		return nil, ErrUnknownChange
	}
	if c.Applied {
		return nil, ErrAlreadyApplied
	}
	if expectedRev != m.revision || c.BaseRevision != m.revision {
		return nil, ErrStaleRevision
	}
	if m.now().UTC().After(c.ExpiresAt) {
		return nil, ErrExpired
	}
	c.Applied = true
	c.AppliedAt = m.now().UTC()
	m.revision++
	c.TargetRevision = m.revision
	m.currentState = c.After
	cp := *c
	return &cp, nil
}

func (m *Manager) Confirm(id string) (*Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.pending[id]
	if !ok {
		return nil, ErrUnknownChange
	}
	if !c.Applied || c.RolledBack {
		return nil, ErrNotApplied
	}
	c.Confirmed = true
	m.lastSafe = c.After
	cp := *c
	return &cp, nil
}

func (m *Manager) Rollback(id string) (*Change, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.pending[id]
	if !ok {
		return nil, ErrUnknownChange
	}
	c.RolledBack = true
	m.currentState = m.lastSafe
	m.revision++
	cp := *c
	return &cp, nil
}

// WatchdogFire automatically rolls back any applied-but-unconfirmed change
// whose confirmation window elapsed without confirmation (T09, section 4).
func (m *Manager) WatchdogFire(now time.Time) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var fired []string
	for id, c := range m.pending {
		if c.Applied && !c.Confirmed && !c.RolledBack && now.UTC().After(c.AppliedAt.Add(m.watchdog)) {
			c.RolledBack = true
			m.currentState = m.lastSafe
			m.revision++
			fired = append(fired, id)
		}
	}
	return fired
}
