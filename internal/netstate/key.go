package netstate

import (
	"encoding/base64"
	"strings"
)

// ParseKey decodes a public key the way WireGuard tools print it. It refuses
// the zero key and any second spelling of the same bytes, so equal keys always
// have equal text.
func ParseKey(text string) ([]byte, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil || len(raw) != 32 || base64.StdEncoding.EncodeToString(raw) != text {
		return nil, invalid("public key")
	}
	var any byte
	for _, b := range raw {
		any |= b
	}
	if any == 0 {
		return nil, invalid("public key")
	}
	return raw, nil
}

// SameCode compares two codes and ignores case, spaces and dashes, because
// people retype them.
func SameCode(a, b string) bool {
	strip := func(s string) string {
		return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "").Replace(strings.TrimSpace(s)))
	}
	a, b = strip(a), strip(b)
	return len(a) == 24 && a == b
}
