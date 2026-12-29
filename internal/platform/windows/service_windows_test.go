package windows

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// An update changes the entry of the service. Zero is no type, and Windows then
// refuses the whole change. tools/real-systems/windows.py does it for real.
func TestAnUpdateNamesTheType(t *testing.T) {
	if got := entry().ServiceType; got != windows.SERVICE_WIN32_OWN_PROCESS {
		t.Errorf("type %#x", got)
	}
}

// A program without rights can take the agent's name while the agent is not
// running. "cavevpn status" must not repeat what such a program says.
func TestDialBelievesOnlyTheService(t *testing.T) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, owner string
		want        error
	}{
		{"an ordinary account", u.User.Sid.String(), ErrNotTheService},
		{"the administrators", "BA", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := winio.ListenPipe(PipeName, &winio.PipeConfig{SecurityDescriptor: "O:" + c.owner + "D:P(A;;GA;;;WD)"})
			if err != nil {
				t.Skip("the name is taken, or this account may not choose the owner: ", err)
			}
			defer l.Close()
			go func() { // nobody can open the pipe before somebody accepts
				if c, err := l.Accept(); err == nil {
					defer c.Close()
					_, _ = c.Read(make([]byte, 1)) // until the other end is closed
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, err := Dial(ctx)
			if err == nil {
				conn.Close()
			}
			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}
