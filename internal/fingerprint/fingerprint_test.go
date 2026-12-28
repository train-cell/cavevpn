package fingerprint

import "testing"

// The expected text is fixed on purpose: changing it would make an updated app
// show a different fingerprint from an older server for the same key.
func TestKeyIsStable(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i)
	}
	const want = "630D-CD29-66C4-3366-9112-5448"
	if got := Key(raw); got != want {
		t.Fatalf("Key() = %s, want %s", got, want)
	}
	raw[31] ^= 1
	if Key(raw) == want {
		t.Fatal("a different key gave the same fingerprint")
	}
}
