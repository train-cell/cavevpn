// Package secrets keeps private keys, preshared keys and access data of exits.
//
// Every secret is a small encrypted file. The one key that opens them is held
// by the operating system: systemd credentials on Linux, the system keychain on
// macOS, DPAPI on Windows. When that key cannot be reached the store says so.
// It never falls back to plain files.
//
// What this protects against: another account on the computer, and a copy of
// the folder in a backup or on a stolen memory stick. What it does not protect
// against: an administrator of the running computer, who can always read what
// the agent can read. See docs/adr for the details of each system.
package secrets

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// The three states of agentapi.SecretStore.
const (
	Ready       = "ready"
	Locked      = "locked"      // secrets exist, but their key cannot be opened now
	Unavailable = "unavailable" // this computer has no place for the key
)

const (
	magic      = "CVS1"
	suffix     = ".secret"
	maxSecret  = 64 << 10
	retryAfter = 5 * time.Second
)

var (
	errLocked      = errors.New("the key of the secret store cannot be opened")
	errUnavailable = errors.New("this computer has no secret store")
	errNoKey       = errors.New("no key yet")
	errDamaged     = errors.New("the stored secret is damaged")

	kindPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	refPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}_[0-9a-f]{32}$`)
)

// keeper holds the key of the store in the operating system. load returns
// errNoKey, errLocked or errUnavailable.
type keeper interface {
	load(ctx context.Context) ([]byte, error)
	create(ctx context.Context, key []byte) error
}

// Store implements agentapi.SecretStore and agentapi.SecretLister.
type Store struct {
	dir  string
	keep keeper

	mu     sync.Mutex
	seal   cipher.AEAD
	failed error
	until  time.Time // when to try again after a failure
}

var (
	_ agentapi.SecretStore  = (*Store)(nil)
	_ agentapi.SecretLister = (*Store)(nil)
)

func newStore(dir string, k keeper) *Store { return &Store{dir: dir, keep: k} }

// State tells whether secrets can be used now. It never opens a prompt.
func (s *Store) State() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch _, err := s.open(ctx, false); {
	case err == nil, errors.Is(err, errNoKey):
		return Ready
	case errors.Is(err, errLocked):
		return Locked
	}
	return Unavailable
}

// Put encrypts a secret and returns its reference. The kind is part of the
// reference, so it must not say anything private.
func (s *Store) Put(ctx context.Context, kind string, secret []byte) (string, error) {
	if !kindPattern.MatchString(kind) || len(secret) == 0 || len(secret) > maxSecret {
		return "", &agentapi.Error{Code: "INVALID_REQUEST"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	seal, err := s.open(ctx, true)
	if err != nil {
		return "", fail(err)
	}
	random := make([]byte, 16+seal.NonceSize())
	if _, err := rand.Read(random); err != nil {
		return "", fail(err)
	}
	ref := kind + "_" + hex.EncodeToString(random[:16])
	nonce := random[16:]
	out := append([]byte(magic), nonce...)
	// The reference is authenticated, so one file cannot take another's place.
	out = seal.Seal(out, nonce, secret, []byte(ref))
	if err := writeFile(filepath.Join(s.dir, ref+suffix), out); err != nil {
		return "", fail(err)
	}
	return ref, nil
}

// Get returns a secret. A damaged or exchanged file is an error, never data.
func (s *Store) Get(ctx context.Context, ref string) ([]byte, error) {
	if !refPattern.MatchString(ref) {
		return nil, &agentapi.Error{Code: "NOT_FOUND"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(filepath.Join(s.dir, ref+suffix))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &agentapi.Error{Code: "NOT_FOUND"}
	}
	if err != nil {
		return nil, fail(err)
	}
	seal, err := s.open(ctx, false)
	if errors.Is(err, errNoKey) {
		err = errLocked
	}
	if err != nil {
		return nil, fail(err)
	}
	head := len(magic) + seal.NonceSize()
	if len(b) < head || string(b[:len(magic)]) != magic {
		return nil, fail(errDamaged)
	}
	secret, err := seal.Open(nil, b[len(magic):head], b[head:], []byte(ref))
	if err != nil {
		return nil, fail(errDamaged)
	}
	return secret, nil
}

// Delete removes a secret. It works while the store is locked, and removing a
// secret that is already gone is fine.
func (s *Store) Delete(_ context.Context, ref string) error {
	if !refPattern.MatchString(ref) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.dir, ref+suffix))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fail(err)
	}
	return fail(syncDir(s.dir))
}

// List returns the references in the store, also while it is locked.
func (s *Store) List(context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs, err := s.refs()
	return refs, fail(err)
}

func (s *Store) refs() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, e := range entries {
		if ref, ok := strings.CutSuffix(e.Name(), suffix); ok && refPattern.MatchString(ref) {
			refs = append(refs, ref)
		}
	}
	slices.Sort(refs)
	return refs, nil
}

// open returns the cipher and, when asked, makes the key first. A key is only
// made for an empty store: with secrets present a missing key means that
// something is wrong, and a new one would lock them away for good.
func (s *Store) open(ctx context.Context, create bool) (cipher.AEAD, error) {
	if s.seal != nil {
		return s.seal, nil
	}
	if s.failed != nil && time.Now().Before(s.until) {
		return nil, s.failed
	}
	if err := secureDir(s.dir); err != nil {
		return nil, s.remember(err)
	}
	// A power cut can leave an unfinished file. It holds only encrypted data.
	if old, err := filepath.Glob(filepath.Join(s.dir, "tmp-*")); err == nil {
		for _, f := range old {
			_ = os.Remove(f)
		}
	}
	key, err := s.keep.load(ctx)
	if errors.Is(err, errNoKey) {
		refs, lerr := s.refs()
		if lerr != nil {
			return nil, lerr
		}
		if len(refs) > 0 {
			return nil, s.remember(errLocked)
		}
		if !create {
			return nil, errNoKey
		}
		key = make([]byte, chacha20poly1305.KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := s.keep.create(ctx, key); err != nil {
			return nil, s.remember(err)
		}
		// Read it back before anything depends on it.
		again, err := s.keep.load(ctx)
		if err != nil || !slices.Equal(again, key) {
			return nil, s.remember(errUnavailable)
		}
	} else if err != nil {
		return nil, s.remember(err)
	}
	if len(key) != chacha20poly1305.KeySize {
		return nil, s.remember(errLocked)
	}
	seal, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	s.seal, s.failed = seal, nil
	return seal, nil
}

func (s *Store) remember(err error) error {
	s.failed, s.until = err, time.Now().Add(retryAfter)
	return err
}

// fail turns an error into a reason code. The cause stays inside the agent.
func fail(err error) error {
	var ae *agentapi.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, errLocked), errors.Is(err, errNoKey):
		return &agentapi.Error{Code: "PERMISSION_DENIED", Params: map[string]any{"store": Locked}, Retryable: true, Cause: err}
	case errors.Is(err, errDamaged):
		return &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": "SECRET_DAMAGED"}, Cause: err}
	case errors.Is(err, errUnavailable):
		return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"secret-store"}}, Cause: err}
	case noSpace(err):
		return &agentapi.Error{Code: "STORAGE_FULL", Cause: err}
	case errors.Is(err, fs.ErrPermission):
		return &agentapi.Error{Code: "PERMISSION_DENIED", Cause: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &agentapi.Error{Code: "TIMEOUT", Retryable: true, Cause: err}
	}
	return &agentapi.Error{Code: "INTERNAL", Cause: err}
}

// writeFile makes sure the file is complete or absent, also after a power cut.
func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "tmp-") // readable by the owner only
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}
