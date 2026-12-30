package windows

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	users    = "S-1-5-32-545"
	signedIn = "S-1-5-11"
	everyone = "S-1-1-0"
	maria    = "S-1-5-21-1004336348-1177238915-682003330-1001"
	appBox   = "S-1-15-2-1"

	full     = 0x1f01ff
	modify   = 0x1301bf
	readRun  = 0x1200a9
	genericX = 0xe0010000 // read, write, run and delete, in the general form
)

func folder(path, owner string, g ...grant) place {
	return place{path: path, owner: owner, listed: true, isFolder: true, grants: g}
}

// What Windows 11 sets up by itself.
func driveC() place {
	return folder(`C:\`, sidInstaller, grant{sidAdministrators, full, false}, grant{sidSystem, full, false},
		grant{users, readRun, false}, grant{signedIn, genericX, true}, grant{signedIn, mayAddFolder, false})
}

func programFiles() place {
	return folder(`C:\Program Files`, sidInstaller, grant{sidInstaller, full, false}, grant{sidSystem, modify, false},
		grant{sidAdministrators, modify, false}, grant{users, readRun, false}, grant{sidCreator, mayDoEverything, true}, grant{appBox, readRun, false})
}

func ourFolder() place {
	return folder(`C:\Program Files\Cave VPN`, sidAdministrators, grant{sidSystem, full, false}, grant{sidAdministrators, full, false}, grant{users, readRun, false})
}

func agentFile() place {
	p := ourFolder()
	p.path, p.isFolder = p.path+`\cavevpn-agent.exe`, false
	return p
}

func TestProtected(t *testing.T) {
	good := func() []place { return []place{agentFile(), ourFolder(), programFiles(), driveC()} }
	if err := protected(good()); err != nil {
		t.Fatalf("the usual place is refused: %v", err)
	}
	mine := func(path string, isFolder bool) place {
		return place{path: path, owner: maria, listed: true, isFolder: isFolder,
			grants: []grant{{sidSystem, full, false}, {sidAdministrators, full, false}, {maria, full, false}}}
	}
	usersDir := folder(`C:\Users`, sidSystem, grant{sidSystem, full, false}, grant{sidAdministrators, full, false}, grant{users, readRun, false}, grant{everyone, readRun, false})
	alter := func(i int, f func(*place)) []place {
		w := good()
		w[i].grants = slices.Clone(w[i].grants)
		f(&w[i])
		return w
	}
	give := func(i int, sid string, mask uint32) []place {
		return alter(i, func(p *place) { p.grants = append(p.grants, grant{sid, mask, false}) })
	}
	for name, way := range map[string][]place{
		"unpacked in Downloads": {mine(`C:\Users\maria\Downloads\cave\cavevpn-agent.exe`, false), mine(`C:\Users\maria\Downloads\cave`, true),
			mine(`C:\Users\maria\Downloads`, true), mine(`C:\Users\maria`, true), usersDir, driveC()},
		// C:\ lets everybody who is signed in add a folder, and hands them its contents.
		"a new folder in C:\\": {
			{path: `C:\cave\cavevpn-agent.exe`, owner: sidAdministrators, listed: true, grants: []grant{{signedIn, modify, false}}},
			folder(`C:\cave`, sidAdministrators, grant{signedIn, modify, false}), driveC()},
		"directly in C:\\":                          {agentFile(), driveC()},
		"the file belongs to a person":              alter(0, func(p *place) { p.owner = maria }),
		"the folder belongs to a person":            alter(1, func(p *place) { p.owner = maria }),
		"a folder above belongs to a person":        alter(2, func(p *place) { p.owner = maria }),
		"people may write the file":                 give(0, users, mayAddFile),
		"people may give rights to the file":        give(0, users, mayWriteDAC),
		"people may lay a library beside it":        give(1, users, mayAddFile),
		"an administrator's own account may write":  give(1, maria, modify),
		"people may delete in the folder above":     give(2, users, mayDeleteChild),
		"people may rename the folder above":        give(2, users, mayDelete),
		"everybody has the general right to write":  give(1, everyone, mayWrite),
		"everybody may do everything further above": give(3, everyone, mayDoEverything),
		"no access list, as on a stick":             alter(1, func(p *place) { p.listed, p.grants = false, nil }),
		"a link instead of the folder":              alter(1, func(p *place) { p.link = true }),
		"a second name for the file":                alter(0, func(p *place) { p.link = true }),
		"a line that is not understood":             alter(1, func(p *place) { p.odd = true }),
		"the folder alone, people may write":        give(1, users, mayAddFile)[1:],
		"no owner":                                  alter(1, func(p *place) { p.owner = "" }),
		"a file in place of the folder":             alter(1, func(p *place) { p.isFolder = false }),
		"C:\\ itself":                               {driveC()},
		"nothing":                                   nil,
	} {
		if protected(way) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, way := range map[string][]place{
		"the folder before the programs are there": good()[1:],
		"people may add a folder in Program Files": give(2, users, mayAddFolder),
		"people may read":                          give(1, everyone, readRun),
		"rights only for new files":                alter(1, func(p *place) { p.grants = append(p.grants, grant{users, full, true}) }),
	} {
		if err := protected(way); err != nil {
			t.Errorf("%s: refused", name)
		}
	}
}

// The installer with the window makes the folder before a program of ours runs.
func TestInstallerGivesTheSameRights(t *testing.T) {
	b, err := os.ReadFile("../../../scripts/desktop/windows/hooks.nsh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `!define CAVE_ACCESS "`+programAccess+`"`) {
		t.Error("the installer makes the folder of the programs with other rights than cavevpn-setup")
	}
}
