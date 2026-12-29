package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/updates"
)

func TestAKeySignsAndStaysPrivate(t *testing.T) {
	folder := t.TempDir()
	key, archive := filepath.Join(folder, "key"), filepath.Join(folder, "service-1.2.0.tar.gz")
	var public, out bytes.Buffer
	if err := run([]string{"-new-key", key}, &public); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	sign := []string{"-key", key, "-package", archive, "-channel", "service", "-platform", "linux-x64", "-version", "1.2.0"}
	if err := run(sign, &out); err != nil {
		t.Fatal(err)
	}
	seed, _ := os.ReadFile(key)
	if strings.Contains(out.String()+public.String(), strings.TrimSpace(string(seed))) {
		t.Fatal("the private key was printed")
	}
	var file struct{ Manifest string }
	if err := json.Unmarshal(out.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.StdEncoding.DecodeString(file.Manifest)
	var m updates.Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m.File != "service-1.2.0.tar.gz" || m.Size != 7 || !m.Expires.After(m.Released) {
		t.Fatalf("%+v %v", m, err)
	}

	if err := run([]string{"-new-key", key}, &out); err == nil {
		t.Fatal("it wrote over an existing key")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(key, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run(sign, &out); err == nil {
			t.Fatal("it used a key that everybody can read")
		}
	}
}
