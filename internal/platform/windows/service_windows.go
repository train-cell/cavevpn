package windows

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/train-cell/cavevpn/internal/platform/local"
)

const (
	// ServiceName is how Windows knows the agent.
	ServiceName = "CaveVPNAgent"
	serviceKey  = `SYSTEM\CurrentControlSet\Services\` + ServiceName
	// PipeName is where the app reaches the agent.
	PipeName = `\\.\pipe\cavevpn-agent`

	// ClientRights is what a client may ask for when it opens the pipe: to read
	// and to write. GENERIC_WRITE asks for more and is refused, because it
	// contains the right to add a pipe of the same name. Whoever has that could
	// answer in place of the agent.
	ClientRights = 0x12019b
	// serviceAccess: only administrators may change the service. Everybody may
	// see whether it runs.
	serviceAccess = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x2008d;;;IU)"
)

// changesFromService hands sleep, resume, sign-in and power changes from the
// service to Observe.
type changesFromService struct {
	mu   sync.Mutex
	next int
	to   map[int]func(change)
}

var serviceChanges = changesFromService{to: map[int]func(change){}}

func (c *changesFromService) add(f func(change)) (stop func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	id := c.next
	c.to[id] = f
	return func() { c.mu.Lock(); defer c.mu.Unlock(); delete(c.to, id) }
}

func (c *changesFromService) send(x change) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.to {
		f(x)
	}
}

// IsService says whether Windows started this process as a service.
func IsService() bool { ok, err := svc.IsWindowsService(); return err == nil && ok }

// RunService runs f as the service until Windows stops it. f calls ready once
// it can answer. An error makes Windows start the service again. It does not
// run a program that somebody else could have exchanged.
func RunService(f func(ctx context.Context, ready func()) error) error {
	h := &handler{run: func(ctx context.Context, ready func()) error {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if err := CheckProgram(self); err != nil {
			return err
		}
		return f(ctx, ready)
	}}
	if err := svc.Run(ServiceName, h); err != nil {
		return err
	}
	return h.err
}

type handler struct {
	run func(context.Context, func()) error
	err error
}

func (h *handler) Execute(_ []string, in <-chan svc.ChangeRequest, out chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPowerEvent | svc.AcceptSessionChange
	out <- svc.Status{State: svc.StartPending, WaitHint: 30_000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, ended := make(chan struct{}), make(chan error, 1)
	var once sync.Once
	go func() { ended <- h.run(ctx, func() { once.Do(func() { close(ready) }) }) }()
	state := svc.Status{State: svc.StartPending}
	stopping := false
	for {
		select {
		case <-ready:
			ready = nil
			state = svc.Status{State: svc.Running, Accepts: accepted}
			out <- state
		case h.err = <-ended:
			if h.err != nil && !stopping {
				return true, 1
			}
			return false, 0
		case r := <-in:
			switch r.Cmd {
			case svc.Interrogate:
				out <- state
			case svc.Stop, svc.Shutdown:
				stopping = true
				state = svc.Status{State: svc.StopPending, WaitHint: 20_000}
				out <- state
				cancel()
			case svc.PowerEvent:
				const suspend, resume, status = 0x4, 0x12, 0xA
				switch r.EventType {
				case suspend:
					serviceChanges.send(changeSuspend)
				case resume:
					serviceChanges.send(changeResume)
				case status:
					serviceChanges.send(changePower)
				}
			case svc.SessionChange:
				const consoleConnect, consoleDisconnect = 0x1, 0x2
				if r.EventType == consoleConnect || r.EventType == consoleDisconnect {
					serviceChanges.send(changeUser)
				}
			}
		}
	}
}

// Install registers the agent as a service that starts with Windows. Running it
// again updates the entry. A program that somebody else could exchange is
// refused with ErrUnprotected, because it would run with every right there is.
func Install(program string) error {
	if err := CheckProgram(program); err != nil {
		return err
	}
	// Take the folder now, before another account can make one with its name.
	if err := local.PrivateDir(defaultStateDir()); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	cfg := entry()
	s, err := m.OpenService(ServiceName)
	if err == nil {
		cfg.BinaryPathName = windows.EscapeArg(program)
		err = s.UpdateConfig(cfg)
	} else if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		s, err = m.CreateService(ServiceName, program, cfg)
	}
	if err != nil {
		return err
	}
	defer s.Close()
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, serviceKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	err = quiet(k)
	k.Close()
	if err != nil {
		return err
	}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: time.Second}, {Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second}}, 24*60*60); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(serviceAccess)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(s.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil)
}

// quiet sets the environment of the service. What Go itself prints about a crash
// can hold a key, see internal/crash. Only the environment turns that off, the
// program cannot do it for itself.
func quiet(service registry.Key) error {
	return service.SetStringsValue("Environment", []string{"GOTRACEBACK=none"})
}

// entry is what Windows notes about the service. The type is the default for a
// new one, but Windows refuses to change an entry when it is left out.
func entry() mgr.Config {
	return mgr.Config{
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS,
		DisplayName: "Cave VPN", Description: "Creates the VPN tunnel and keeps traffic inside it.",
		StartType: mgr.StartAutomatic, ErrorControl: mgr.ErrorNormal, SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED,
		// The filtering service has to run first.
		Dependencies: []string{"BFE", "Nsi"},
	}
}

// Start starts the service and waits until it runs.
func Start() error {
	return withService(func(s *mgr.Service) error {
		if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		return waitFor(s, svc.Running)
	})
}

// Stop stops the service and waits until it has. The guard stays. A service
// that is not there is no error.
func Stop() error {
	if err := withService(stopped); !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return err
	}
	return nil
}

func stopped(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return err
	}
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return err
	}
	return waitFor(s, svc.Stopped)
}

// Uninstall stops the service and removes its entry. A missing one is no error.
func Uninstall() error {
	err := withService(func(s *mgr.Service) error {
		if err := stopped(s); err != nil {
			return err
		}
		return s.Delete()
	})
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	return err
}

func withService(f func(*mgr.Service) error) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	if err != nil {
		return err
	}
	defer s.Close()
	return f(s)
}

func waitFor(s *mgr.Service, want svc.State) error {
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		st, err := s.Query()
		if err != nil {
			return err
		}
		if st.State == want {
			return nil
		}
		if want == svc.Running && st.State == svc.Stopped {
			return fmt.Errorf("the service stopped with code %d", st.Win32ExitCode)
		}
	}
	return context.DeadlineExceeded
}

// Listen opens the pipe for the app. It fails when another program already has
// the name, because that program could pretend to be the agent.
func Listen() (net.Listener, error) {
	return winio.ListenPipe(PipeName, &winio.PipeConfig{SecurityDescriptor: pipeAccess, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
}

var (
	advapi32    = windows.NewLazySystemDLL("advapi32.dll")
	impersonate = advapi32.NewProc("ImpersonateNamedPipeClient")
)

// pipeAccess: the system owns the pipe, people who are signed in at this
// computer get ClientRights, and callers over the network are refused.
var pipeAccess = fmt.Sprintf("O:SYG:SYD:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)(A;;%#x;;;IU)", ClientRights)

// ErrNotTheService means that another program answers under the agent's name.
var ErrNotTheService = errors.New("the pipe belongs to another program")

// Dial connects to the agent. The agent can see who is calling, which
// winio.DialPipe does not allow, but cannot act as that account.
//
// Any program can create a pipe with our name while the agent is not running.
// It cannot make the system or the administrators its owner, so only such a
// pipe is believed. The app does the same (crates/core/src/wire.rs).
func Dial(ctx context.Context) (net.Conn, error) {
	c, err := winio.DialPipeAccessImpLevel(ctx, PipeName, ClientRights, winio.PipeImpLevelIdentification)
	if err != nil {
		return nil, err
	}
	if !ownedBySystem(c) {
		c.Close()
		return nil, ErrNotTheService
	}
	return c, nil
}

func ownedBySystem(c net.Conn) bool {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	d, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := d.Owner()
	return err == nil && owner != nil &&
		(owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

// ErrTooEarly means that nothing has been read from the connection yet. Windows
// tells who is calling only after that.
var ErrTooEarly = errors.New("read from the pipe first")

// CallerSID returns the account at the other end of a connection from Listen.
// Windows vouches for it, unlike a process number, which can be reused.
func CallerSID(c net.Conn) (string, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return "", errors.New("not a pipe")
	}
	// The identity belongs to the thread, so the goroutine must stay on it.
	runtime.LockOSThread()
	if r, _, err := impersonate.Call(f.Fd()); r == 0 {
		runtime.UnlockOSThread()
		if errors.Is(err, windows.ERROR_CANNOT_IMPERSONATE) {
			return "", ErrTooEarly
		}
		return "", err
	}
	sid, err := threadUser()
	if e := windows.RevertToSelf(); e != nil {
		// The thread would go on as somebody else. Leaving it locked makes Go
		// destroy it together with this goroutine.
		return "", e
	}
	runtime.UnlockOSThread()
	return sid, err
}

func threadUser() (string, error) {
	var t windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &t); err != nil {
		return "", err
	}
	defer t.Close()
	u, err := t.GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}
