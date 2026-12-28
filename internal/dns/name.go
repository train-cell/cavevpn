// Package dns holds the filter rules: how names are compared, a compact index
// for lists with a million entries, the list parser, and the one function that
// decides whether a name is blocked. The DNS relay and the "Why is this
// blocked?" tool call the same function, so they cannot disagree.
package dns

import (
	"errors"
	"strings"

	"golang.org/x/net/idna"
)

// ErrName means the text is not a usable domain name.
var ErrName = errors.New("not a domain name")

// Normalize turns what a person typed into the form names have on the wire:
// lower case, no trailing dot, other alphabets as Punycode.
func Normalize(s string) (string, error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if s == "" || len(s) > 1024 {
		return "", ErrName
	}
	if !plain(s) {
		a, err := idna.Lookup.ToASCII(s)
		if err != nil {
			return "", ErrName
		}
		s = a
	}
	b := []byte(s)
	if !clean(b) {
		return "", ErrName
	}
	return string(b), nil
}

// plain reports whether s needs no conversion from another alphabet.
func plain(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// clean lowers b in place and reports whether it is a well-formed name with at
// least two labels. One label would block a whole top-level domain.
func clean(b []byte) bool {
	if len(b) == 0 || len(b) > 253 {
		return false
	}
	label, dots, letter := 0, 0, false
	for i, c := range b {
		switch {
		case c == '.':
			if label == 0 || label > 63 || b[i-1] == '-' {
				return false
			}
			label = 0
			dots++
			letter = false
			continue
		case 'A' <= c && c <= 'Z':
			b[i] = c + 32
			letter = true
		case 'a' <= c && c <= 'z':
			letter = true
		case '0' <= c && c <= '9', c == '_':
		case c == '-':
			if label == 0 {
				return false
			}
		default:
			return false
		}
		label++
	}
	// The last label of a name has a letter. Without one it is an IP address.
	return label > 0 && label <= 63 && b[len(b)-1] != '-' && dots > 0 && letter
}

// sep separates labels inside a key. It sorts before every character of a
// name, so a name is followed directly by everything below it.
const sep = 0x01

// AppendKey appends the key of a name: its labels in reverse order. Names from
// the network may contain any byte. Bytes that never occur in a rule become one
// that matches nothing.
func AppendKey[T string | []byte](key []byte, name T) []byte {
	if n := len(name); n > 0 && name[n-1] == '.' {
		name = name[:n-1]
	}
	for end := len(name); end > 0; {
		start := end
		for start > 0 && name[start-1] != '.' {
			start--
		}
		if end != len(name) {
			key = append(key, sep)
		}
		for i := start; i < end; i++ {
			c := name[i]
			switch {
			case 'A' <= c && c <= 'Z':
				c += 32
			case c <= 0x20:
				c = 0x02
			}
			key = append(key, c)
		}
		end = start - 1
	}
	return key
}

// nameOf is the reverse of AppendKey.
func nameOf(key []byte) string {
	var b strings.Builder
	for end := len(key); end >= 0; {
		start := end
		for start > 0 && key[start-1] != sep {
			start--
		}
		if end != len(key) {
			b.WriteByte('.')
		}
		b.Write(key[start:end])
		end = start - 1
	}
	return b.String()
}

// under reports whether key is parent or a name below it.
func under(key, parent []byte) bool {
	return len(key) >= len(parent) && string(key[:len(parent)]) == string(parent) &&
		(len(key) == len(parent) || key[len(parent)] == sep)
}
