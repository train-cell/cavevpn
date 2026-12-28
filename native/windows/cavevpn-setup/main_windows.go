// Command cavevpn-setup is what an installer for Windows runs. It registers the
// service, starts it, and takes everything back.
//
//	cavevpn-setup install    register and start cavevpn-agent.exe beside this file
//	cavevpn-setup uninstall  stop and remove the service, then the filters
//
// Running a command twice is safe. Every command needs administrator rights.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	syswin "golang.org/x/sys/windows"

	"github.com/train-cell/cavevpn/internal/agentapi"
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
		if errors.As(err, &ae) {
			code = ae.Code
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
	if err := windows.Start(); err != nil {
		// Leave nothing half installed behind.
		return errors.Join(err, windows.Uninstall())
	}
	return nil
}

func stop(code int, text string) {
	fmt.Fprintln(os.Stderr, text)
	os.Exit(code)
}
