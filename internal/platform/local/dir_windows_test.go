package local

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// The setup makes these folders as an administrator, before the service has ever
// run. They must belong to the system all the same.
func TestPrivateDirBelongsToTheSystem(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs administrator rights")
	}
	dir := filepath.Join(t.TempDir(), productDir, "guard")
	for _, again := range []bool{false, true} {
		if err := PrivateDir(dir); err != nil {
			t.Fatalf("again %v: %v", again, err)
		}
		for _, d := range []string{filepath.Dir(dir), dir} {
			sd, err := windows.GetNamedSecurityInfo(d, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
			if err != nil {
				t.Fatal(err)
			}
			if got := sd.String(); got != "O:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" && got != "O:SYD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" {
				t.Errorf("again %v: %s has %s", again, d, got)
			}
		}
	}
	if err := WriteFile(filepath.Join(dir, "guard"), []byte("x")); err != nil {
		t.Error(err)
	}
}
