// Package local holds the few things every adapter keeps on the computer.
package local

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/train-cell/cavevpn/internal/platform"
)

// TempPrefix starts the name of a file that is still being written. One that is
// older than the process was left behind by a crash.
const TempPrefix = "tmp-"

// ErrForeign means that a folder belongs to somebody else, who could exchange
// the files in it.
var ErrForeign = errors.New("the folder belongs to somebody else")

// SameTunnel says whether a running link has the keys of the plan: its own, and
// those of exactly one peer. Another program that manages networks can bring an
// earlier exit back, beside the one of the plan or in its place, and with a fresh
// handshake that would pass every other check. own is nil where the system does
// not tell it. The address of the exit is not compared, because WireGuard follows
// an exit that answers from another one.
func SameTunnel(t *platform.Tunnel, own []byte, peers ...[]byte) bool {
	if len(peers) != 1 || !bytes.Equal(peers[0], t.PublicKey) {
		return false
	}
	if own == nil {
		return true
	}
	key, err := ecdh.X25519().NewPrivateKey(t.PrivateKey)
	return err == nil && bytes.Equal(own, key.PublicKey().Bytes())
}

// IntendAll records every change that is planned before the first of them starts.
// A journal that can do so writes them as one entry and waits for the disk once.
// Another one gets them in turn.
func IntendAll(rec platform.Recorder, planned ...platform.Resource) error {
	if r, ok := rec.(interface {
		IntendAll([]platform.Resource) error
	}); ok {
		return r.IntendAll(planned)
	}
	for _, r := range planned {
		if err := rec.Intend(r); err != nil {
			return err
		}
	}
	return nil
}

// WriteFile replaces a file so that a crash leaves the old or the new content.
// Its folder is made private.
func WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := PrivateDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, TempPrefix)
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
	return SyncDir(dir)
}

// RemoveFile deletes a file. A file that is already gone is no error.
func RemoveFile(path string) error {
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return SyncDir(filepath.Dir(path))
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
