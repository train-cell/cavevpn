// Package fingerprint turns a public key into short text two people can
// compare. The app, cavectl and the admin panel must all show the same text.
package fingerprint

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Key returns the first 96 bits of the SHA-256 of the raw key bytes as six
// groups of four uppercase hex digits, such as AA11-BB22-CC33-DD44-EE55-FF66.
func Key(raw []byte) string {
	sum := sha256.Sum256(raw)
	text := strings.ToUpper(hex.EncodeToString(sum[:12]))
	groups := make([]string, 0, 6)
	for i := 0; i < len(text); i += 4 {
		groups = append(groups, text[i:i+4])
	}
	return strings.Join(groups, "-")
}
