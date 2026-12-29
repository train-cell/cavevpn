package advice

import (
	"strings"
	"testing"
)

func TestOnlyAProgramOnThisComputer(t *testing.T) {
	for _, s := range []string{"http://127.0.0.1:11434", "http://127.0.0.1:11434/", "http://[::1]:8080", "http://127.8.9.1"} {
		if !ValidURL(s) {
			t.Errorf("%s is refused", s)
		}
	}
	for _, s := range []string{"", "127.0.0.1:11434", "https://127.0.0.1:1", "http://localhost:11434", "http://192.168.1.5:11434", "http://0.0.0.0:11434", "http://[::]:1",
		"http://10.0.0.1", "http://example.org", "http://127.0.0.1.example.org", "http://user:pass@127.0.0.1:1", "http://127.0.0.1:1/v1", "http://127.0.0.1:1?x=1", "http://127.0.0.1:1#x",
		"http://127.0.0.1:0", "http://127.0.0.1:99999", "http://[::ffff:127.0.0.1]:1", "http://[::1%25lo]:1", "http://2130706433:1", "http://127.1:1", "http://127.0.0.1:1\n", "file:///etc/passwd", "unix:///run/x"} {
		if ValidURL(s) {
			t.Errorf("%q is accepted", s)
		}
	}
	for s, want := range map[string]bool{"qwen3:4b": true, "org/model-7B.gguf@q4": true, "": false, "a b": false, "a\nb": false, "../x": false, "<b>": false, strings.Repeat("a", 101): false} {
		if ValidName(s) != want {
			t.Errorf("name %q", s)
		}
	}
}
