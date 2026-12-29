// Package local holds the few things every adapter keeps on the computer.
package local

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// WriteFile replaces a file so that a crash leaves the old or the new content.
func WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".new-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return err
	}
	return syncDir(dir)
}

// RemoveFile deletes a file. A file that is already gone is no error.
func RemoveFile(path string) error {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" { // it has no such call and writes through instead
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// NetworkKey makes network IDs meaningless outside this installation.
func NetworkKey(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		return b, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, WriteFile(path, b)
}

// NetworkID identifies a network without storing its name. The name alone is
// not enough, because anyone can copy it: the router's hardware address is part
// of the hash.
func NetworkID(key []byte, kind, name, routerMAC string) string {
	if routerMAC == "" || len(key) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, key)
	for _, part := range []string{"cavevpn-network-v1", kind, name, strings.ToLower(routerMAC)} {
		m.Write([]byte{byte(len(part))})
		m.Write([]byte(part))
	}
	return "net_" + hex.EncodeToString(m.Sum(nil)[:16])
}
