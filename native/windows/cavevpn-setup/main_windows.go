// Command cavevpn-setup is what an installer for Windows runs. It registers the
// service, starts it, and takes everything back.
//
//	cavevpn-setup install    register and start cavevpn-agent.exe beside this
//	                         file, and let the person at the screen use the app
//	cavevpn-setup uninstall  stop and remove the service, then the filters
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
		// The service first, because it would repair its filters.
		if err = windows.Uninstall(); err == nil {
			err = windows.New(windows.Options{}).RemoveOwned(context.Background())
		}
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
	agent := filepath.Join(filepath.Dir(self), "cavevpn-agent.exe")
	if _, err := os.Stat(agent); err != nil {
		return &agentapi.Error{Code: "NOT_FOUND", Cause: err}
	}
	if err := windows.Install(agent); err != nil {
		return err
	}
	// The agent reads the list of people when it starts, also after an update.
	if err := windows.Stop(); err != nil {
		return err
	}
	if sid := person(); sid == "" || exec.Command(agent, "allow", sid).Run() != nil {
		fmt.Printf(`Nobody may use the app yet, because it is not clear who installs it.
That person finds their ID with: whoami /user
Then run as administrator in PowerShell, with the ID in place of ID:
  & "%s" allow ID
  Restart-Service %s
`, agent, windows.ServiceName)
	}
	if err := windows.Start(); err != nil {
		// Leave nothing half installed behind.
		return errors.Join(err, windows.Uninstall())
	}
	return nil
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
