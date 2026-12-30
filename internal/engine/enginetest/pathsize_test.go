package enginetest

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/pathsize"
)

// sizes makes the other end of the tunnel answer, and tells who was asked.
func (w *world) sizes(r pathsize.Result, err error) (asked *atomic.Pointer[netip.Addr], times *atomic.Int32) {
	asked, times = &atomic.Pointer[netip.Addr]{}, &atomic.Int32{}
	w.path = func(_ context.Context, at netip.Addr, _ []netip.Prefix) (pathsize.Result, error) {
		asked.Store(&at)
		times.Add(1)
		time.Sleep(3 * time.Second)
		return r, err
	}
	return asked, times
}

func (a *app) size() map[string]any {
	a.w.t.Helper()
	for range 10 {
		m, _ := a.ask("health.run", set{"checks": []string{"pathSize"}})["pathSize"].(map[string]any)
		if m["status"] != "pending" {
			return m
		}
		if m["reasonCode"] != nil || m["largest"] != nil {
			a.w.t.Errorf("before the answer is there it says %v", m)
		}
	}
	a.w.t.Fatal("no answer comes")
	return nil
}

func TestPathSize(t *testing.T) {
	for name, c := range map[string]struct {
		result       pathsize.Result
		err          error
		status, code string
	}{
		"fits":       {pathsize.Result{Tunnel: 1420, Largest: 1420}, nil, "pass", "PATH_SIZE_FITS"},
		"lost":       {pathsize.Result{Tunnel: 1420, Largest: 1332}, nil, "fail", "PATH_SIZE_TOO_LARGE"},
		"very small": {pathsize.Result{Tunnel: 1420, Largest: 1000}, nil, "fail", "PATH_SIZE_VERY_SMALL"},
		"silent":     {pathsize.Result{}, pathsize.ErrNoAnswer, "unknown", "PATH_SIZE_NO_ANSWER"},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				asked, times := w.sizes(c.result, c.err)
				a, _ := w.ready(nil)
				if r := a.size(); r["reasonCode"] != "PATH_SIZE_NO_TUNNEL" || times.Load() != 0 {
					t.Errorf("without a tunnel it says %v", r)
				}
				a.wantOp(a.connect("p1"), "ok", "")
				time.Sleep(time.Hour)
				if times.Load() != 0 {
					t.Error("it was checked, and nobody asked for it")
				}
				before := say(a.snap())
				r := a.size()
				if r["status"] != c.status || r["reasonCode"] != c.code {
					t.Errorf("it says %v", r)
				}
				if c.err == nil && (r["largest"] != float64(c.result.Largest) || r["tunnel"] != float64(c.result.Tunnel)) {
					t.Errorf("the sizes are %v", r)
				}
				// The exit in the file of the test has this address inside the tunnel.
				if at := asked.Load(); at == nil || at.String() != "10.7.0.1" {
					t.Errorf("%v was asked", at)
				}
				if s := say(a.snap()); s != before {
					t.Errorf("the state went from %s to %s", before, s)
				}
				for range 5 {
					a.size()
				}
				if n := times.Load(); n != 1 {
					t.Errorf("asked %d times", n)
				}
				if r := a.ask("health.run", set{"checks": []string{"tunnel"}}); r["pathSize"] != nil {
					t.Error("it is said without being asked for")
				}
			})
		})
	}
}

// A public name server can belong to anybody. It is not asked, not even through
// the tunnel.
func TestPathSizeAsksNoStranger(t *testing.T) {
	in(t, func(w *world) {
		_, times := w.sizes(pathsize.Result{Tunnel: 1420, Largest: 1420}, nil)
		a, _ := w.ready(nil)
		x := a.addExitWith("public names", wgNames("203.0.113.9:51820", "198.51.100.53"))
		a.addProfile("p2", set{"preferredExitId": x})
		a.wantOp(a.connect("p2"), "ok", "")
		if r := a.size(); r["reasonCode"] != "PATH_SIZE_NOBODY_TO_ASK" || times.Load() != 0 {
			t.Errorf("it says %v and asked %d times", r, times.Load())
		}
	})
}

// The connection ends while the packets are on their way. That they do not come
// back says nothing about their size.
func TestPathSizeOfAConnectionThatEnds(t *testing.T) {
	in(t, func(w *world) {
		_, times := w.sizes(pathsize.Result{Tunnel: 1420, Largest: 1280}, nil)
		a, _ := w.ready(nil)
		a.wantOp(a.connect("p1"), "ok", "")
		said := make(chan map[string]any)
		b := w.app(ann)
		go func() { said <- b.size() }()
		for times.Load() == 0 {
			time.Sleep(10 * time.Millisecond)
		}
		a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
		if r := <-said; r["reasonCode"] != "PATH_SIZE_NO_TUNNEL" {
			t.Errorf("it says %v", r)
		}
	})
}
