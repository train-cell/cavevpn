// Package canary looks for made-up names, keys and addresses in everything that
// a program writes, sends or prints. Only tests use it.
package canary

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Mark is something that is nowhere else in the world.
type Mark struct {
	Name  string // what it stands for
	Value string
	// Home are the places where it belongs, each as the beginning of a name. A
	// key has none.
	Home []string
	// Random is set for what a computer drew. Nobody finds it again with its
	// digest, so that one may be anywhere.
	Random bool
}

// Search collects where marks turn up.
type Search struct {
	marks []Mark
	forms map[string][]form

	mu     sync.Mutex
	strays []string
	seen   map[string]bool
	places map[string]bool
}

type form struct {
	name string
	b    []byte
	text bool // upper and lower case are the same
}

// New prepares a search.
func New(marks ...Mark) *Search {
	s := &Search{marks: marks, forms: map[string][]form{}, seen: map[string]bool{}, places: map[string]bool{}}
	for _, m := range marks {
		s.forms[m.Name] = forms(m.Value, !m.Random)
	}
	return s
}

// forms are the ways in which a value can hide. A digest counts as the value: a
// name that somebody guesses can be found again with it.
func forms(v string, digest bool) (out []form) {
	add := func(name string, b []byte) {
		out = append(out, form{name, b, false}, form{name + " in base64", []byte(base64.RawStdEncoding.EncodeToString(b)), false},
			form{name + " in base64", []byte(base64.RawURLEncoding.EncodeToString(b)), false}, form{name + " in hexadecimal", []byte(hex.EncodeToString(b)), true})
	}
	add("itself", []byte(v))
	out[0].text = true
	if digest {
		sum := sha256.Sum256([]byte(v))
		add("its digest", sum[:])
	}
	if raw, err := base64.StdEncoding.DecodeString(v); err == nil && len(raw) >= 16 {
		add("its bytes", raw)
	}
	if strings.Contains(v, ".") {
		var wire []byte // as in a question for a name
		for _, l := range strings.Split(v, ".") {
			wire = append(append(wire, byte(len(l))), l...)
		}
		out = append(out, form{"a question for it", wire, true})
	}
	return out
}

// Look searches one place, such as a file or an answer.
func (s *Search) Look(place string, b []byte) {
	lower := bytes.ToLower(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.places[place] = true
	for _, m := range s.marks {
		for _, f := range s.forms[m.Name] {
			if f.text && !bytes.Contains(lower, bytes.ToLower(f.b)) || !f.text && !bytes.Contains(b, f.b) {
				continue
			}
			if slices.ContainsFunc(m.Home, func(h string) bool { return strings.HasPrefix(place, h) }) {
				s.seen[m.Name] = true
				break
			}
			if line := m.Name + " (" + f.name + ") in " + place; !slices.Contains(s.strays, line) {
				s.strays = append(s.strays, line)
			}
			break
		}
	}
}

// Files searches everything below a folder. The place is "file" and the name.
func (s *Search) Files(dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		s.Look("file name", []byte(p[len(dir):]))
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s.Look("file "+d.Name(), b)
		return nil
	})
}

// Strays says what turned up where it does not belong.
func (s *Search) Strays() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.strays)
}

// Unseen are the marks that have a home and never got there. Then the test did
// not do what it says.
func (s *Search) Unseen() (names []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.marks {
		if len(m.Home) > 0 && !s.seen[m.Name] {
			names = append(names, m.Name)
		}
	}
	return names
}

// Looked reports whether there was such a place.
func (s *Search) Looked(place string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.places {
		if strings.HasPrefix(p, place) {
			return true
		}
	}
	return false
}
