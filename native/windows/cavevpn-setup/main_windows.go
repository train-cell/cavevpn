// Command cavevpn-setup is what an installer for Windows runs. It installs the
// service and takes everything back.
//
//	cavevpn-setup install    copy the programs beside this file to the program
//	                         folder of Windows, register and start the service
//	                         from there, and let the person at the screen use
//	                         the app. An older version is replaced, and comes
//	                         back when the new one does not start.
//	cavevpn-setup uninstall  remove the service, its filters and the programs.
//	                         Profiles and keys stay.
//
// The service runs with every right there is, so it never runs from a folder
// that a person can write to, such as Downloads.
//
// Running a command twice is safe. Every command needs administrator rights.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	syswin "golang.org/x/sys/windows"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/platform/local"
	"github.com/train-cell/cavevpn/internal/platform/windows"
)

func main() {
	if len(os.Args) != 2 {
		stop(2, "usage: cavevpn-setup install | uninstall")
	}
	if !syswin.GetCurrentProcessToken().IsElevated() {
		stop(5, "PERMISSION_DENIED: run this as administrator. Nothing was changed.")
	}
	var err error
	switch os.Args[1] {
	case "install":
		err = install()
	case "uninstall":
		err = uninstall()
	default:
		stop(2, "usage: cavevpn-setup install | uninstall")
	}
	if err != nil {
		code := "INTERNAL"
		var ae *agentapi.Error
		switch {
		case errors.As(err, &ae):
			code = ae.Code
		case errors.Is(err, local.ErrForeign):
			code = "CONFLICT"
		case errors.Is(err, windows.ErrUnprotected):
			dir, _ := windows.ProgramDir()
			stop(1, "CONFLICT: somebody who is no administrator can change the folder "+dir+
				" or one above it.\nThe service has every right on this computer, so it is not installed there. "+
				"Correct the permissions of the folder and try again.")
		}
		stop(1, code+": the command "+os.Args[1]+" did not finish")
	}
	fmt.Println("done")
}

func install() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	from := filepath.Dir(self)
	dir, err := windows.MakeProgramDir()
	if err != nil {
		return err
	}
	agent := filepath.Join(dir, agentFile)
	before := exists(agent)

	var files *swap
	if !strings.EqualFold(from, dir) {
		if files, err = prepare(from, dir, windows.CreateProgram); errors.Is(err, os.ErrNotExist) {
			return &agentapi.Error{Code: "NOT_FOUND", Cause: err}
		} else if err != nil {
			return err
		}
	}
	// Whatever fails from here on, the version before is back afterwards.
	undo := func(err error) error {
		if files != nil {
			err = errors.Join(err, files.back())
		}
		if before {
			return errors.Join(err, windows.Start())
		}
		return errors.Join(err, windows.Uninstall(), remove(dir, atNextStart))
	}
	if err := windows.Stop(); err != nil {
		return err
	}
	if files != nil {
		if err := files.apply(); err != nil {
			return undo(err)
		}
	}
	// Every program, because the service starts or loads each of them.
	for _, n := range programs {
		if p := filepath.Join(dir, n); exists(p) {
			if err := windows.CheckProgram(p); err != nil {
				return undo(err)
			}
		}
	}
	if err := windows.Install(agent); err != nil {
		return undo(err)
	}
	// The agent reads the list of people when it starts, also after an update.
	if sid := person(); sid == "" || exec.Command(agent, "allow", sid).Run() != nil {
		fmt.Printf(`Nobody may use the app yet, because it is not clear who installs it.
That person finds their ID with: whoami /user
Then run as administrator in PowerShell, with the ID in place of ID:
  & "%s" allow ID
  Restart-Service %s
`, agent, windows.ServiceName)
	}
	if err := windows.Start(); err != nil {
		return undo(err)
	}
	if files != nil {
		return files.finish(atNextStart)
	}
	return nil
}

func uninstall() error {
	// The service first, because it would repair its filters. The programs last:
	// if something of ours is still active, they are needed to try again.
	if err := windows.Uninstall(); err != nil {
		return err
	}
	if err := windows.New(windows.Options{}).RemoveOwned(context.Background()); err != nil {
		return err
	}
	dir, err := windows.ProgramDir()
	if err != nil {
		return err
	}
	return remove(dir, atNextStart)
}

// atNextStart lets Windows remove a file that is in use now.
func atNextStart(path string) error {
	p, err := syswin.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return syswin.MoveFileEx(p, nil, syswin.MOVEFILE_DELAY_UNTIL_REBOOT)
}

// person is who sits at the screen.
func person() string {
	u, err := syswin.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	runsAs := account{sid: u.User.Sid.String()}
	if name, domain, _, err := u.User.Sid.LookupAccount(""); err == nil {
		runsAs.name = domain + `\` + name
	}
	const userName, domainName = 5, 7 // of WTS_INFO_CLASS
	return whoInstalls(ofSession(domainName)+`\`+ofSession(userName), runsAs, func(name string) (string, error) {
		sid, _, kind, err := syswin.LookupSID("", name)
		if err == nil && kind != syswin.SidTypeUser {
			err = syswin.ERROR_NONE_MAPPED
		}
		if err != nil {
			return "", err
		}
		return sid.String(), nil
	})
}

var querySession = syswin.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

// ofSession asks Windows about the session this program runs in.
func ofSession(what uintptr) string {
	const thisSession = 0xFFFFFFFF
	var text *uint16
	var n uint32
	ok, _, _ := querySession.Call(0, thisSession, what, uintptr(unsafe.Pointer(&text)), uintptr(unsafe.Pointer(&n)))
	if ok == 0 || text == nil {
		return ""
	}
	defer syswin.WTSFreeMemory(uintptr(unsafe.Pointer(text)))
	return syswin.UTF16PtrToString(text)
}

func stop(code int, text string) {
	fmt.Fprintln(os.Stderr, text)
	os.Exit(code)
}
