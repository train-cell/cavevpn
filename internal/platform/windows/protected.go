package windows

import "errors"

// The service runs with every right there is. So nobody but an administrator
// may be able to exchange its programs, and that is checked before one of them
// is started or loaded. This file decides, protected_windows.go asks Windows.

// ErrUnprotected means that somebody who is no administrator could exchange a
// program, or that the answer is not certain.
var ErrUnprotected = errors.New("somebody who is no administrator can change the program")

// programAccess gives administrators everything and everybody else the right to
// read and to start. The P keeps out what the folder above would add.
const programAccess = "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidInstaller      = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" // Windows itself
	sidCreator        = "S-1-3-0"                                                        // only a template for new files
	sidOwnerRights    = "S-1-3-4"                                                        // the owner, who is checked
)

func administers(sid string) bool {
	return sid == sidSystem || sid == sidAdministrators || sid == sidInstaller
}

const (
	mayAddFile      = 0x2 // write, for a file
	mayAddFolder    = 0x4 // append, for a file
	mayWriteEA      = 0x10
	mayDeleteChild  = 0x40
	mayWriteAttr    = 0x100
	mayDelete       = 0x10000
	mayWriteDAC     = 0x40000
	mayWriteOwner   = 0x80000
	mayDoEverything = 0x10000000
	mayWrite        = 0x40000000

	// toExchange is what it takes to put something else in the place of an existing
	// file or folder.
	toExchange = mayDelete | mayDeleteChild | mayWriteDAC | mayWriteOwner | mayDoEverything
	// toChange is what it takes to alter a program or to lay a library beside it.
	toChange = toExchange | mayAddFile | mayAddFolder | mayWriteEA | mayWriteAttr | mayWrite
)

// grant is one line of an access list that allows something.
type grant struct {
	sid         string
	mask        uint32
	inheritOnly bool // counts for new files below, not for the folder itself
}

// place is a file or a folder on the way to it.
type place struct {
	path     string
	link     bool // leads somewhere else
	owner    string
	listed   bool // false: no access list at all, so everybody may do everything
	odd      bool // a line of a kind that is not understood
	grants   []grant
	isFolder bool
}

// protected looks at a program, then at its folder, then at everything above.
// The first two must not be changed at all. Further up it is normal that people
// may add folders, as in C:\, but not that they may rename or delete the one
// that leads here. The way may also begin with the folder.
func protected(way []place) error {
	if len(way) == 0 {
		return ErrUnprotected
	}
	own := 0 // the folder of the program
	if !way[0].isFolder {
		own = 1
	}
	if len(way) < own+2 { // C:\ belongs to everybody
		return ErrUnprotected
	}
	for i, p := range way {
		bad := uint32(toChange)
		if i > own {
			bad = toExchange
		}
		if p.link || !p.listed || p.odd || !administers(p.owner) || p.isFolder != (i >= own) {
			return ErrUnprotected
		}
		for _, g := range p.grants {
			if g.inheritOnly || g.sid == sidCreator || g.sid == sidOwnerRights || administers(g.sid) {
				continue
			}
			if g.mask&bad != 0 {
				return ErrUnprotected
			}
		}
	}
	return nil
}
