package canary

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEveryFormIsFound(t *testing.T) {
	const name = "quokka.example.net"
	raw := []byte("0123456789abcdef0123456789abcdef")
	key := base64.StdEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(name))
	for form, b := range map[string][]byte{
		"plain":       []byte("GET " + name),
		"other case":  []byte("Quokka.Example.NET."),
		"base64":      []byte(base64.StdEncoding.EncodeToString([]byte(name))),
		"digest":      sum[:],
		"hex digest":  []byte(hex.EncodeToString(sum[:])),
		"question":    []byte("\x06quokka\x07example\x03net\x00"),
		"key":         []byte("k=" + key),
		"key as is":   raw,
		"key in hex":  []byte(strings.ToUpper(hex.EncodeToString(raw))),
		"nothing":     []byte("quokka example net"),
		"only a part": []byte("example.net"),
	} {
		s := New(Mark{Name: "name", Value: name}, Mark{Name: "key", Value: key})
		s.Look("somewhere", b)
		if found, want := len(s.Strays()) > 0, form != "nothing" && form != "only a part"; found != want {
			t.Errorf("%s: %q", form, s.Strays())
		}
	}
}

func TestDigestOfSomethingRandomIsNoTrace(t *testing.T) {
	s := New(Mark{Name: "token", Value: "tXk29", Random: true})
	sum := sha256.Sum256([]byte("tXk29"))
	if s.Look("store", sum[:]); len(s.Strays()) != 0 {
		t.Errorf("%q", s.Strays())
	}
	if s.Look("store", []byte("t=tXk29")); len(s.Strays()) != 1 {
		t.Error("the token itself was not found")
	}
}

func TestHomes(t *testing.T) {
	s := New(Mark{Name: "a", Value: "quokka", Home: []string{"file agent.db"}}, Mark{Name: "b", Value: "wombat", Home: []string{"file agent.db"}})
	dir := t.TempDir()
	for name, text := range map[string]string{"agent.db": "quokka", "agent.db.backup": "quokka", "other": "a quokka", "wombat": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Files(dir); err != nil {
		t.Fatal(err)
	}
	if got := s.Strays(); !slices.Equal(got, []string{"a (itself) in file other", "b (itself) in file name"}) {
		t.Errorf("%q", got)
	}
	if got := s.Unseen(); !slices.Equal(got, []string{"b"}) {
		t.Errorf("%q", got)
	}
	if !s.Looked("file agent") || s.Looked("answer") {
		t.Error("it does not know where it looked")
	}
}
