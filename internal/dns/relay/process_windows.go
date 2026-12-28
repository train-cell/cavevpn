package relay

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const rootDir = `C:\`

// Account is who the child processes run as.
type Account struct{}

// FindAccount returns the built-in Local Service account.
func FindAccount(...string) (*Account, error) { return &Account{}, nil }

// Restrict makes cmd run as Local Service.
func Restrict(cmd *exec.Cmd, a *Account) error { return restrict(cmd, a) }

var logonUser = windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW")

func restrict(cmd *exec.Cmd, a *Account) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if a == nil {
		if windows.GetCurrentProcessToken().IsElevated() {
			return errors.New("refusing to start a child with full rights")
		}
		return nil
	}
	name, _ := windows.UTF16PtrFromString("LocalService")
	domain, _ := windows.UTF16PtrFromString("NT AUTHORITY")
	var t windows.Token
	const logonService, providerDefault = 5, 0
	ok, _, err := logonUser.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(domain)), 0, logonService, providerDefault, uintptr(unsafe.Pointer(&t)))
	if ok == 0 {
		return err
	}
	cmd.SysProcAttr.Token = syscall.Token(t)
	return nil
}

func inUse(err error) bool {
	return errors.Is(err, windows.WSAEADDRINUSE) || errors.Is(err, windows.WSAEACCES)
}

// handOver releases the sockets and lets the relay bind them. Windows has no
// simple way to hand over a socket and does not reserve port 53, so the relay
// needs no extra right for it. The price is that the port is free for a moment
// when the relay restarts.
func (s *Sockets) handOver() ([]string, []*os.File, error) {
	s.Close()
	var args []string
	for _, a := range s.Addrs {
		args = append(args, "listen="+a.String())
	}
	return args, nil, nil
}
