package windows

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// programAccess gives administrators everything and everybody else the right to
// read and to start. The P keeps out what the folder above would add.
const programAccess = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

// ProgramDir is the only place the service runs from.
func ProgramDir() (string, error) {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Cave VPN"), nil
}

// MakeProgramDir creates the folder when it is not there. One that is there
// stays as it is, and is refused when somebody else can change it.
func MakeProgramDir() (string, error) {
	dir, err := ProgramDir()
	if err != nil {
		return "", err
	}
	sa, err := programSecurity()
	if err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	if err := windows.CreateDirectory(name, sa); err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return "", err
	}
	way, err := wayTo(dir)
	if err != nil {
		return "", err
	}
	return dir, protected(way)
}

// CreateProgram makes a new file that only administrators can change, from its
// first moment.
func CreateProgram(path string) (*os.File, error) {
	sa, err := programSecurity()
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func programSecurity() (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString(programAccess)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

// CheckProgram returns ErrUnprotected unless only administrators can change the
// program, its folder and the folders above.
func CheckProgram(path string) error {
	way, err := wayTo(path)
	if err != nil {
		return err
	}
	if way[0].isFolder {
		return ErrUnprotected
	}
	return protected(way)
}

func wayTo(path string) ([]place, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// A network share or a stick can hand out another file at any time.
	vol := filepath.VolumeName(path)
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil || len(vol) != 2 || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return nil, ErrUnprotected
	}
	var way []place
	for at := path; ; at = filepath.Dir(at) {
		p, err := look(at)
		if err != nil {
			return nil, err
		}
		way = append(way, p)
		if at == filepath.Dir(at) {
			return way, nil
		}
	}
}

// Beside returns the path of a program that came with this one, or nothing when
// somebody else could have exchanged it.
func Beside(name string) string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	path := filepath.Join(filepath.Dir(self), name)
	if CheckProgram(path) != nil {
		return ""
	}
	return path
}

func look(path string) (place, error) {
	p := place{path: path}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return p, err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return p, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return p, err
	}
	p.isFolder = info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	// A second name for the same file may lie in a folder with other rights.
	p.link = info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || !p.isFolder && info.NumberOfLinks > 1

	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return p, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return p, err
	}
	if owner != nil {
		p.owner = owner.String()
	}
	acl, _, err := sd.DACL()
	if err != nil && err != windows.ERROR_OBJECT_NOT_FOUND {
		return p, err
	}
	if acl == nil {
		return p, nil
	}
	p.listed = true
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return p, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			p.grants = append(p.grants, grant{sid: (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String(),
				mask: uint32(ace.Mask), inheritOnly: ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0})
		case windows.ACCESS_DENIED_ACE_TYPE: // only ever takes away
		default:
			p.odd = true
		}
	}
	return p, nil
}
