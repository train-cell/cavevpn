package windows

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestSignInPage(t *testing.T) {
	for level, want := range map[int32]string{0: "?", 1: "?", 2: "?", 3: "no", 4: "yes", 5: "?"} {
		if got := boolText(signInPage(level)); got != want {
			t.Errorf("level %d says %s instead of %s", level, got, want)
		}
	}
}

// Windows changes its mind without a change of the network.
func TestSignInPageIsNoticed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &pc{changes: make(chan change, 4)}
		a := newAdapter(t.TempDir(), m)
		ctx, cancel := context.WithCancel(context.Background())
		ev, err := a.Observe(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if e := <-ev; e.Network.CaptivePortal != nil {
			t.Fatalf("%+v", e.Network)
		}
		for level, want := range []string{levelInternet: "no", levelConstrained: "yes"} {
			if want == "" {
				continue
			}
			time.Sleep(time.Minute)
			m.level.Store(int32(level))
			began := time.Now()
			e := <-ev
			if got := boolText(e.Network.CaptivePortal); got != want || time.Since(began) > slowCheck {
				t.Errorf("after %v it says %s instead of %s", time.Since(began), got, want)
			}
		}
		cancel()
		for range ev {
		}
	})
}
