package linux

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestSessionStates(t *testing.T) {
	for state, want := range map[string]bool{"active": true, "online": true, "opening": true, "lingering": false, "closing": false, "offline": false} {
		if hasSession(state) != want {
			t.Errorf("%s counts as %v", state, !want)
		}
	}
	if !nobodyThere(dbus.Error{Name: "org.freedesktop.login1.NoSuchUser"}) {
		t.Error("somebody who is not there stays unknown")
	}
	for _, err := range []error{errors.New("some text"), dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"}, dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied"}} {
		if nobodyThere(err) {
			t.Errorf("%v is taken for an answer", err)
		}
	}
}

// Whoever asked cannot take silence for "nobody is signed in".
func TestSessionsWithoutAnAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	deafBus(t)
	if in, known := SignedIn(ctx, "1000"); in || known {
		t.Errorf("a bus that hangs says %v %v", in, known)
	}
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "nothing"))
	if in, known := SignedIn(context.Background(), "1000"); in || known {
		t.Errorf("without a bus: %v %v", in, known)
	}
}
