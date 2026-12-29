package linux

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// deafBus takes every connection and never says a word, like a bus that hangs.
func deafBus(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bus")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+path)
}

// The library waits for the greeting without an end. Whoever sets a guard cannot.
func TestABusThatHangs(t *testing.T) {
	deafBus(t)
	a := &Adapter{}
	began := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	f := a.findFacts(ctx)
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("it waited for %v", d)
	}
	// Nobody knows what is there, so nothing is called missing.
	if !f.BusSilent {
		t.Error("nobody answered, and it does not say so")
	}
	if c := Choose(f); len(c.certain(c.MissingDNS)) != 0 {
		t.Errorf("it says that %q is missing", c.certain(c.MissingDNS))
	}
}

// Without a bus at all the answer is there, and it is no.
func TestNoBus(t *testing.T) {
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "nothing"))
	if f := (&Adapter{}).findFacts(context.Background()); f.BusSilent || f.Resolved || f.NM {
		t.Errorf("%+v", f)
	}
}
