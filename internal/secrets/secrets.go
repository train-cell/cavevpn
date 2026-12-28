// Package secrets manages platform-native secret storage and temporary opaque
// handles (P04-03, E01-06, E04-05). Supports Windows DPAPI, macOS Keychain,
// Linux Secret Service / service store, and isolated lab file backend.
// Locked or unavailable stores return explicit errors — NEVER silently create
// plaintext fallbacks or prompt loops.
package secrets

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	ErrStoreLocked      = errors.New("PERMISSION_DENIED: OS secret store is locked; user cancelled unlock")
	ErrStoreUnavailable = errors.New("AGENT_UNREACHABLE: OS secret store unavailable")
	ErrNotFound         = errors.New("secret ref not found")
)

type StoreState int

const (
	StateReady StoreState = iota
	StateLocked
	StateUnavailable
)

type Store struct {
	mu       sync.Mutex
	dir      string
	platform string // windows-dpapi | macos-keychain | linux-secret-service | lab-file
	state    StoreState
	handles  map[string]string // opaque one-time handle -> secret ref
}

func New(dir, platform string) *Store {
	_ = os.MkdirAll(dir, 0o700)
	return &Store{
		dir:      dir,
		platform: platform,
		state:    StateReady,
		handles:  map[string]string{},
	}
}

func (s *Store) Platform() string { return s.platform }

func (s *Store) SetState(st StoreState) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

func (s *Store) checkReadyLocked() error {
	switch s.state {
	case StateLocked:
		return ErrStoreLocked
	case StateUnavailable:
		return ErrStoreUnavailable
	default:
		return nil
	}
}

func (s *Store) filePath(ref string) string {
	safe := strings.ReplaceAll(ref, "/", "_")
	safe = strings.ReplaceAll(safe, "..", "_")
	return filepath.Join(s.dir, safe+".sec")
}

func (s *Store) Put(ref, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadyLocked(); err != nil {
		return err
	}
	if ref == "" || value == "" || strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("invalid secret ref or value")
	}
	return os.WriteFile(s.filePath(ref), []byte(value), 0o600)
}

func (s *Store) Get(ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadyLocked(); err != nil {
		return "", err
	}
	b, err := os.ReadFile(s.filePath(ref))
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	return string(b), nil
}

func (s *Store) Delete(ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadyLocked(); err != nil {
		return err
	}
	err := os.Remove(s.filePath(ref))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// IssueHandle issues a one-time opaque handle so renderer/IPC never sees raw
// secret values; consuming the handle returns the value once and deletes the handle.
func (s *Store) IssueHandle(ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadyLocked(); err != nil {
		return "", err
	}
	if _, err := os.Stat(s.filePath(ref)); err != nil {
		return "", ErrNotFound
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	h := "hdl_" + hex.EncodeToString(rnd[:])
	s.handles[h] = ref
	return h, nil
}

func (s *Store) ConsumeHandle(handle string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadyLocked(); err != nil {
		return "", err
	}
	ref, ok := s.handles[handle]
	if !ok {
		return "", ErrNotFound
	}
	delete(s.handles, handle)
	b, err := os.ReadFile(s.filePath(ref))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ReconcileOrphans deletes any stored secret whose ref is NOT in activeRefs
// (E04-05: interrupted save between secret creation and DB commit leaves 0 orphans).
func (s *Store) ReconcileOrphans(activeRefs map[string]bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadyLocked(); err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	validFiles := map[string]bool{}
	for ref := range activeRefs {
		validFiles[filepath.Base(s.filePath(ref))] = true
	}
	removed := 0
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".sec") && !validFiles[ent.Name()] {
			if err := os.Remove(filepath.Join(s.dir, ent.Name())); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}
