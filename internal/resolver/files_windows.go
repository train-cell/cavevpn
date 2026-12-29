package resolver

import (
	"golang.org/x/sys/windows"

	"github.com/train-cell/cavevpn/internal/dns/relay"
)

// readOnly lets the account of the resolver read, and nobody else. The folders
// above are closed to it, but Windows lets every account pass through them.
const readOnly = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;LS)"

// giveGroup lets the resolver read its own files without owning them, so it
// cannot change its configuration.
func giveGroup(a *relay.Account, paths ...string) error {
	if a == nil {
		return nil
	}
	sd, err := windows.SecurityDescriptorFromString(readOnly)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
			return err
		}
	}
	return nil
}
