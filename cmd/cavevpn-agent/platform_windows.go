package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	syswin "golang.org/x/sys/windows"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/dns/relay"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/windows"
	"github.com/train-cell/cavevpn/internal/resolver"
)

const target = "windows-x64"

func admin() bool { return syswin.GetCurrentProcessToken().IsElevated() }

func locale() string {
	if l, err := syswin.GetUserPreferredUILanguages(syswin.MUI_LANGUAGE_NAME); err == nil && len(l) > 0 {
		return l[0]
	}
	return ""
}

func thisComputer() computer {
	data, err := syswin.KnownFolderPath(syswin.FOLDERID_ProgramData, 0)
	if err != nil {
		data = `C:\ProgramData`
	}
	state := filepath.Join(data, "Cave VPN")
	self, _ := os.Executable()
	account, _ := relay.FindAccount()
	return computer{
		state:   state,
		run:     filepath.Join(state, "run"),
		adapter: func() platform.Adapter { return windows.New(windows.Options{}) },
		transport: ipc.Late{Open: windows.Listen, Who: func(c net.Conn) (agentapi.Caller, error) {
			const localSystem = "S-1-5-18"
			sid, err := windows.CallerSID(c)
			return agentapi.Caller{UID: sid, Root: sid == localSystem}, err
		}},
		dial: func() (net.Conn, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return windows.Dial(ctx)
		},
		resolver: resolver.Options{
			Unbound: filepath.Join(filepath.Dir(self), "unbound.exe"), Bundled: true, Account: account,
			Addrs: []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, Port: 53,
		},
		command: `& "$env:ProgramFiles\Cave VPN\cavevpn.exe"`,
		start:   "Start-Service " + windows.ServiceName, stop: "Stop-Service " + windows.ServiceName,
	}
}

func asService(f func(ctx context.Context, ready func()) error) error {
	if err := endTogether(); err != nil {
		return err
	}
	if windows.IsService() {
		return windows.RunService(f)
	}
	return untilSignal(f, func() {})
}

// endTogether makes Windows end the resolver and the relay with this process,
// also when it is killed. The handle stays open until then.
func endTogether() error {
	job, err := syswin.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := syswin.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: syswin.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: syswin.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	if _, err := syswin.SetInformationJobObject(job, syswin.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	return syswin.AssignProcessToJobObject(job, syswin.CurrentProcess())
}
