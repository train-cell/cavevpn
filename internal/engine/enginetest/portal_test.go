package enginetest

import (
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// A laptop in a hotel. The exit does not answer, because the Wi-Fi first wants
// somebody to sign in. Where the system does not say that, the reason names it as
// something that is possible, and only where it is.
func TestTheExitIsSilentOnWifi(t *testing.T) {
	no := false
	for name, c := range map[string]struct {
		network platform.NetworkInfo
		before  bool // a connection worked there
		want    string
	}{
		"a new Wi-Fi":            {platform.NetworkInfo{ID: "net-hotel", Kind: "wifi"}, false, "NO_HANDSHAKE_ON_WIFI"},
		"one without a name":     {platform.NetworkInfo{Kind: "wifi"}, false, "NO_HANDSHAKE_ON_WIFI"},
		"it worked here":         {platform.NetworkInfo{ID: "net-hotel", Kind: "wifi"}, true, "NO_HANDSHAKE"},
		"the system knows of no": {platform.NetworkInfo{ID: "net-hotel", Kind: "wifi", CaptivePortal: &no}, false, "NO_HANDSHAKE"},
		"a cable":                {platform.NetworkInfo{ID: "net-hotel", Kind: "wired"}, false, "NO_HANDSHAKE"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, _ := w.ready(set{"failureMode": "strict"})
				w.os.move(c.network)
				time.Sleep(20 * time.Second)
				if c.before {
					a.wantOp(a.connect("p1"), "ok", "")
					a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
				}
				w.os.set(func(o *fakeOS) { o.dead[athens] = true })
				a.wantOp(a.connect("p1"), "error", c.want)
				a.until("BLOCKED " + c.want)
			})
		})
	}
}

// Everything is closed, so the system finds out nothing any more. The page that
// it saw before that is still what the person has to know about.
func TestThePageIsRememberedBehindTheGuard(t *testing.T) {
	yes := true
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		hotel := platform.NetworkInfo{ID: "net-hotel", Kind: "wifi", CaptivePortal: &yes}
		w.os.move(hotel)
		w.os.set(func(o *fakeOS) { o.dead[athens] = true })
		time.Sleep(time.Second)
		a.wantOp(a.connect("p1"), "error", "NO_HANDSHAKE")
		a.until("BLOCKED CAPTIVE_PORTAL")
		hotel.CaptivePortal = nil
		w.os.move(hotel)
		time.Sleep(10 * time.Minute)
		if s := say(a.snap()); s != "BLOCKED CAPTIVE_PORTAL" {
			t.Errorf("after the system lost sight of it: %s", s)
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		w.os.move(hotel) // now the system could ask again, and it does not know
		w.os.set(func(o *fakeOS) { clear(o.dead) })
		time.Sleep(time.Second)
		a.wantOp(a.connect("p1"), "ok", "")
	})
}
