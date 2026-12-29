package secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// memory stands in for the operating system.
type memory struct {
	key  []byte
	err  error
	made int
}

func (m *memory) load(context.Context) ([]byte, error) {
	if m.err != nil {
		return nil, m.err
	}
	if m.key == nil {
		return nil, errNoKey
	}
	return m.key, nil
}

func (m *memory) create(_ context.Context, key []byte) error {
	if m.err != nil {
		return m.err
	}
	m.key, m.made = slices.Clone(key), m.made+1
	return nil
}

var ctx = context.Background()

func code(err error) string {
	var ae *agentapi.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func files(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = b
	}
	return out
}

func TestSecretsSurviveARestartAndStayEncrypted(t *testing.T) {
	dir, sys := filepath.Join(t.TempDir(), "s"), &memory{}
	s := newStore(dir, sys)
	if s.State() != Ready || sys.made != 0 {
		t.Fatalf("state %s, keys made %d: looking must not change anything", s.State(), sys.made)
	}
	secret := []byte("a private key that must not appear anywhere")
	ref, err := s.Put(ctx, "exit-key", secret)
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range files(t, dir) {
		if bytes.Contains(b, secret[:12]) {
			t.Errorf("%s holds the secret in the clear", name)
		}
		if runtime.GOOS != "windows" {
			if fi, _ := os.Stat(filepath.Join(dir, name)); fi.Mode().Perm() != 0o600 {
				t.Errorf("%s has mode %o", name, fi.Mode().Perm())
			}
		}
	}
	again := newStore(dir, sys) // a new process
	got, err := again.Get(ctx, ref)
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("got %q, %v", got, err)
	}
	if refs, _ := again.List(ctx); !slices.Equal(refs, []string{ref}) {
		t.Errorf("list %v", refs)
	}
	for range 2 { // removing twice is fine
		if err := again.Delete(ctx, ref); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := again.Get(ctx, ref); code(err) != "NOT_FOUND" {
		t.Errorf("got %v", err)
	}
}

func TestDamagedOrExchangedFilesAreRefused(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir, &memory{})
	one, _ := s.Put(ctx, "exit-key", []byte("one"))
	two, _ := s.Put(ctx, "exit-key", []byte("two"))
	path := filepath.Join(dir, one+suffix)
	good, _ := os.ReadFile(path)
	for i := range good {
		bad := slices.Clone(good)
		bad[i] ^= 1
		if err := os.WriteFile(path, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := s.Get(ctx, one); err == nil {
			t.Fatalf("a flipped bit in byte %d went unnoticed: %q", i, b)
		}
	}
	other, _ := os.ReadFile(filepath.Join(dir, two+suffix))
	_ = os.WriteFile(path, other, 0o600)
	if b, err := s.Get(ctx, one); err == nil {
		t.Errorf("another secret took its place: %q", b)
	}
	_ = os.WriteFile(path, nil, 0o600)
	if _, err := s.Get(ctx, one); err == nil {
		t.Error("an empty file was accepted")
	}
}

// A store without its key says so. It never writes anything it cannot protect.
func TestNoFallbackToPlainFiles(t *testing.T) {
	for _, c := range []struct {
		err         error
		state, code string
	}{{errLocked, Locked, "PERMISSION_DENIED"}, {errUnavailable, Unavailable, "PROFILE_UNSUPPORTED"}} {
		dir, sys := t.TempDir(), &memory{}
		ref, err := newStore(dir, sys).Put(ctx, "exit-key", []byte("before"))
		if err != nil {
			t.Fatal(err)
		}
		before := files(t, dir)
		sys.err = c.err
		s := newStore(dir, sys)
		if s.State() != c.state {
			t.Errorf("state %s, want %s", s.State(), c.state)
		}
		if _, err := s.Put(ctx, "exit-key", []byte("secret")); code(err) != c.code {
			t.Errorf("put: %v", err)
		}
		if _, err := s.Get(ctx, ref); code(err) != c.code {
			t.Errorf("get: %v", err)
		}
		if len(files(t, dir)) != len(before) {
			t.Error("something was written without a key")
		}
		if refs, err := s.List(ctx); err != nil || len(refs) != 1 {
			t.Errorf("a person must still see and remove secrets: %v %v", refs, err)
		}
		if err := s.Delete(ctx, ref); err != nil {
			t.Errorf("delete: %v", err)
		}
	}
}

// Making a new key while secrets exist would lock them away for good.
func TestALostKeyIsNotReplaced(t *testing.T) {
	dir, sys := t.TempDir(), &memory{}
	if _, err := newStore(dir, sys).Put(ctx, "exit-key", []byte("x")); err != nil {
		t.Fatal(err)
	}
	sys.key = nil
	s := newStore(dir, sys)
	if s.State() != Locked {
		t.Errorf("state %s", s.State())
	}
	if _, err := s.Put(ctx, "exit-key", []byte("y")); code(err) != "PERMISSION_DENIED" || sys.made != 1 {
		t.Errorf("put: %v, keys made %d", err, sys.made)
	}
}

func TestReferencesCannotLeaveTheFolder(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside.secret")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	s := newStore(filepath.Join(root, "s"), &memory{})
	for _, ref := range []string{"../outside", "..", "", "exit-key_", "exit-key_" + strings.Repeat("g", 32), "/etc/passwd"} {
		if _, err := s.Get(ctx, ref); code(err) != "NOT_FOUND" {
			t.Errorf("get %q: %v", ref, err)
		}
		_ = s.Delete(ctx, ref)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("a reference removed a file outside the store")
	}
	for _, kind := range []string{"", "../x", "Exit", "a_b"} {
		if _, err := s.Put(ctx, kind, []byte("x")); code(err) != "INVALID_REQUEST" {
			t.Errorf("kind %q: %v", kind, err)
		}
	}
}

func TestUnfinishedFilesAreNotSecrets(t *testing.T) {
	dir := t.TempDir()
	left := filepath.Join(dir, "tmp-123")
	_ = os.WriteFile(left, []byte("half"), 0o600)
	s := newStore(dir, &memory{})
	if refs, _ := s.List(ctx); len(refs) != 0 {
		t.Errorf("list %v", refs)
	}
	if _, err := s.Put(ctx, "exit-key", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("the unfinished file is still there")
	}
}

// The tool of macOS is replaced by one that behaves as its documentation says.
// Nothing here touches a keychain.
func TestKeychainTool(t *testing.T) {
	item, status := "", 0
	var args [][]string
	k := &keychain{path: "/tmp/some.keychain", run: func(_ context.Context, in string, a ...string) (string, int, error) {
		args = append(args, a)
		if status != 0 {
			return "", status, nil
		}
		if a[0] == "-i" {
			f := strings.Fields(in)
			item = f[slices.Index(f, "-w")+1]
			return "", 0, nil
		}
		if item == "" {
			return "", secNotFound, nil
		}
		return item + "\n", 0, nil
	}}
	s := newStore(t.TempDir(), k)
	ref, err := s.Put(ctx, "exit-key", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := newStore(s.dir, k).Get(ctx, ref); err != nil || string(b) != "secret" {
		t.Fatalf("%q %v", b, err)
	}
	for _, a := range args {
		if slices.Contains(a, item) {
			t.Errorf("the key is visible in the arguments %v", a)
		}
	}
	for st, want := range map[int]string{secNoInteraction: Locked, secAuthFailed: Locked, 50: Unavailable} {
		status = st
		if got := newStore(s.dir, k).State(); got != want {
			t.Errorf("exit state %d: %s, want %s", st, got, want)
		}
	}
}
