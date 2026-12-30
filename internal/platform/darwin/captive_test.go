package darwin

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// The first one is from a Mac on a network without such a page. The others have
// the words that the program of the system knows.
const (
	captiveNothing = "<dictionary> {\n  Stage : Evaluate\n  WaitingOnUI : FALSE\n}\n"
	captivePage    = "<dictionary> {\n  Stage : UIRequired\n  WaitingOnUI : TRUE\n}\n"
	captiveOnline  = "<dictionary> {\n  Stage : Online\n  WaitingOnUI : FALSE\n}\n"
)

func TestCaptive(t *testing.T) {
	for out, want := range map[string]string{
		captiveNothing: "?", captivePage: "yes", captiveOnline: "no",
		"<dictionary> {\n  Stage : UIRequired\n  WaitingOnUI : FALSE\n}\n": "yes",
		"<dictionary> {\n  Stage : Unknown\n  WaitingOnUI : FALSE\n}\n":    "?",
		"<dictionary> {\n  Stage : Something\n}\n":                         "?",
		"  No such key\n": "?", "": "?",
	} {
		if got := boolText(parseCaptive(out)); got != want {
			t.Errorf("%q says %s instead of %s", out, got, want)
		}
	}
}

// macOS finds the page some seconds after the network is there and tells nobody.
// That somebody signed in is noticed as well, however long it takes.
func TestSignInPageIsNoticed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newMac()
		m.wifi = true
		a := newAdapter(Options{StateDir: t.TempDir()}, m)
		ctx, cancel := context.WithCancel(context.Background())
		ev, err := a.Observe(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if e := <-ev; e.Network.Kind != "wifi" || e.Network.CaptivePortal != nil {
			t.Fatalf("%+v", e.Network)
		}
		note := func(s string) { m.captive.Store(&s) }
		for _, c := range []struct {
			after time.Duration
			note  string
			want  string
		}{{5 * time.Second, captivePage, "yes"}, {30 * time.Minute, captiveOnline, "no"}} {
			time.Sleep(c.after)
			note(c.note)
			began := time.Now()
			e := <-ev
			if got := boolText(e.Network.CaptivePortal); got != c.want || time.Since(began) > slowCheck {
				t.Errorf("after %v it says %s instead of %s", time.Since(began), got, c.want)
			}
		}
		cancel()
		for range ev {
		}
	})
}
