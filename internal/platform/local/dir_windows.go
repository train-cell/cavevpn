package local

import (
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// privateSDDL gives Local System and administrators access and stops the folder
// from inheriting anything wider.
const privateSDDL = "O:SYG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// productDir is our folder below ProgramData.
const productDir = "Cave VPN"

// PrivateDir makes the folder private. It refuses a link in its place and a
// folder that belongs to somebody else, because they could exchange files in it.
//
// Windows lets nobody name another account as the owner, not even an
// administrator, unless the right to restore files is switched on. An
// administrator has that right, but it is off. The setup runs as one, and the
// service as the system itself.
func PrivateDir(dir string) error {
	err := winio.RunWithPrivilege(winio.SeRestorePrivilege, func() error { return privateDir(dir) })
	var missing *winio.PrivilegeError
	if errors.As(err, &missing) {
		return os.ErrPermission
	}
	return err
}

func privateDir(dir string) error {
	// Every account may create folders below ProgramData, and whoever owns the
	// product's folder could exchange the ones inside it.
	parent := filepath.Dir(dir)
	if filepath.Base(parent) == productDir {
		if err := privateDir(parent); err != nil {
			return err
		}
	} else if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(privateSDDL)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	err = windows.CreateDirectory(name, &sa) // private from its first moment
	if err == nil {
		return nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return ErrForeign // a link could lead anywhere
	}
	now, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	has, _, err := now.Owner()
	if err != nil {
		return err
	}
	if has == nil || !has.IsWellKnown(windows.WinLocalSystemSid) && !has.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return ErrForeign
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner, nil, dacl, nil)
}

// SyncDir has nothing to do on Windows: NTFS keeps the change in its journal.
func SyncDir(string) error { return nil }
