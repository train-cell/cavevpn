package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// folderAccess: only the system and administrators, also for everything that is
// created inside later.
const folderAccess = "O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// Prepare makes the private folder.
func Prepare(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(folderAccess)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	const what = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, what, owner, nil, acl, nil)
}

// sinceBoot counts standby as well, unlike the clock behind Go's timers.
func sinceBoot() time.Duration { return windows.DurationSinceBoot() }

var createKey = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyExW")

// bootID is a new random text at every start of the computer. It lives in a key
// that Windows keeps in memory only.
func bootID() (string, error) {
	const (
		path     = `SOFTWARE\Cave VPN\Boot`
		name     = "ID"
		volatile = 1
	)
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	parent, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Cave VPN`, registry.CREATE_SUB_KEY)
	if err != nil {
		return "", err
	}
	parent.Close()
	var h windows.Handle
	r, _, _ := createKey.Call(uintptr(registry.LOCAL_MACHINE), uintptr(unsafe.Pointer(p)), 0, 0, volatile,
		registry.QUERY_VALUE|registry.SET_VALUE, 0, uintptr(unsafe.Pointer(&h)), 0)
	if r != 0 {
		return "", windows.Errno(r)
	}
	k := registry.Key(h)
	defer k.Close()
	if id, _, err := k.GetStringValue(name); err == nil && id != "" {
		return id, nil
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	return id, k.SetStringValue(name, id)
}
