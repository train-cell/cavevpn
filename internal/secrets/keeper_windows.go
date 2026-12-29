package secrets

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/train-cell/cavevpn/internal/platform/local"
)

const dpapiFile = "store-key.dpapi"

// New opens the store in dir, usually %ProgramData%\Cave VPN\secrets.
//
// The key is protected with DPAPI for the account the agent runs under, which is
// Local System. Other accounts and copies on another computer cannot open it. An
// administrator of this computer can.
func New(dir string) *Store { return newStore(dir, &dpapi{path: filepath.Join(dir, dpapiFile)}) }

type dpapi struct{ path string }

// entropy ties the data to this purpose, so that another service under the same
// account cannot open it by accident.
var entropy = []byte("cavevpn secret store 1")

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func take(out *windows.DataBlob) []byte {
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	b := unsafe.Slice(out.Data, out.Size)
	c := append([]byte(nil), b...)
	clear(b)
	return c
}

func (d *dpapi) load(context.Context) ([]byte, error) {
	b, err := os.ReadFile(d.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoKey
	}
	if err != nil {
		return nil, err
	}
	var out windows.DataBlob
	// A service has no desktop, so a prompt would wait forever.
	if err := windows.CryptUnprotectData(blob(b), nil, blob(entropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, errLocked
	}
	return take(&out), nil
}

func (d *dpapi) create(_ context.Context, key []byte) error {
	var out windows.DataBlob
	if err := windows.CryptProtectData(blob(key), nil, blob(entropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return errUnavailable
	}
	return local.WriteFile(d.path, take(&out))
}

func noSpace(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
