package nethelper

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// SeedFrom reads the filter lists that come with the package. A list whose
// content does not match its recorded hash is left out, and its category then
// says that it needs a download instead of pretending to protect.
func SeedFrom(dir string) ([]FilterArgs, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var man struct {
		Bundled []struct {
			Category, File, Source, License, Version, SHA256 string
		}
	}
	if err := json.Unmarshal(raw, &man); err != nil {
		return nil, err
	}
	var out []FilterArgs
	for _, m := range man.Bundled {
		if filepath.Base(m.File) != m.File {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, m.File))
		if err != nil {
			continue
		}
		if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != strings.ToLower(m.SHA256) {
			continue
		}
		out = append(out, FilterArgs{Category: m.Category, Source: m.Source, License: m.License, Version: m.Version, Domains: ParseList(string(b))})
	}
	return out, nil
}

// ParseList reads names from a plain list or a hosts file, one per line.
func ParseList(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		switch {
		case len(f) == 1:
			out = append(out, f[0])
		case len(f) == 2 && (f[0] == "0.0.0.0" || f[0] == "127.0.0.1"):
			out = append(out, f[1])
		}
	}
	return out
}
