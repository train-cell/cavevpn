package linux

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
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
	// Somebody else may hold the line for longer than this one has time.
	a.busMu.Lock()
	defer a.busMu.Unlock()
	began = time.Now()
	short, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	if _, err := a.system(short); !silent(err) || time.Since(began) > time.Second {
		t.Errorf("after %v: %v", time.Since(began), err)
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

// The guard does not wait for the services of the system, and the next start of
// the computer stays closed too. Only when they say that nothing would close it
// is a strict guard refused.
func TestStrictGuardWithoutAnAnswer(t *testing.T) {
	needKernel(t)
	dummyUplink(t)
	t.Cleanup(func() { _ = removeGuard() })
	deafBus(t)
	ctx, strict := context.Background(), platform.Plan{Strict: true}
	a := New(Options{StateDir: t.TempDir(), RunDir: t.TempDir()})
	for _, when := range []string{"at first", "again"} {
		began := time.Now()
		if err := a.Guard(ctx, strict, nil); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if d := time.Since(began); d > 3*time.Second {
			t.Errorf("%s: everything may have been open for %v", when, d)
		}
		if live, err := readGuard(); err != nil || !live.Ours || !a.armed() {
			t.Errorf("%s: guard %v (%v), next start closed %v", when, live.Ours, err, a.armed())
		}
	}
	if err := a.RemoveOwned(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Prepare(ctx, strict, nil); err == nil {
		t.Error("a connection could begin without the answer")
	}

	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+filepath.Join(t.TempDir(), "nothing"))
	b := New(Options{StateDir: t.TempDir(), RunDir: t.TempDir()})
	if err := b.Guard(ctx, strict, nil); err == nil || b.armed() {
		t.Errorf("nothing would close the next start, and the guard was set: %v", err)
	}
}
