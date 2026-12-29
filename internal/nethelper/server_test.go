package nethelper

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

func serve(t *testing.T, e *Engine, uid int, err error) *Client {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the helper runs only on Linux and answers on a Unix socket")
	}
	dir, derr := os.MkdirTemp("", "h") // a socket path has to be short
	if derr != nil {
		t.Fatal(derr)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	ln, lerr := net.Listen("unix", path)
	if lerr != nil {
		t.Fatal(lerr)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = (&Server{Engine: e, DaemonUID: 901, Caller: func(net.Conn) (int, error) { return uid, err }}).Serve(ctx, ln)
	}()
	c := NewClient(path)
	t.Cleanup(func() { c.Close(); stop(); <-done })
	return c
}

func TestStrangersGetNoAnswer(t *testing.T) {
	r := fresh(t)
	for name, who := range map[string]struct {
		uid int
		err error
	}{"another user": {1000, nil}, "unknown": {0, errors.New("no credentials")}} {
		c := serve(t, r.Engine, who.uid, who.err)
		if _, err := c.Hello(bg); Code(err) != "AGENT_UNREACHABLE" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDaemonCannotTouchKeysOrTheMachine(t *testing.T) {
	r := fresh(t)
	c := serve(t, r.Engine, 901, nil)
	if _, err := c.Hello(bg); err != nil {
		t.Fatal(err)
	}
	_, err := c.PrepareExit(bg, "ex-9")
	wantCode(t, err, "PERMISSION_DENIED")
	_, err = c.SaveExit(bg, ExitSaveArgs{})
	wantCode(t, err, "PERMISSION_DENIED")
	wantCode(t, c.RemoveAll(bg), "PERMISSION_DENIED")
	_, err = c.PutFilter(bg, FilterArgs{Category: "ads"})
	wantCode(t, err, "PERMISSION_DENIED")
	root := serve(t, r.Engine, 0, nil)
	if _, err := root.PrepareExit(bg, "ex-9"); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyKnownRequests(t *testing.T) {
	r := fresh(t)
	c := serve(t, r.Engine, 0, nil)
	wantCode(t, c.call(bg, "exec", map[string]string{"cmd": "id"}, nil), "NOT_IMPLEMENTED")
	wantCode(t, c.call(bg, OpPeerRevoke, map[string]string{"id": "d1", "shell": "id"}, nil), "INVALID_REQUEST")
	if _, there := r.m.peers["d1"]; !there {
		t.Fatal("a refused request changed something")
	}
}

func TestOldProtocolIsRefused(t *testing.T) {
	r := fresh(t)
	c := serve(t, r.Engine, 0, nil)
	conn, err := net.Dial("unix", c.path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := conn.Write([]byte(`{"v":99,"id":1,"op":"hello"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	var got response
	if err := json.NewDecoder(conn).Decode(&got); err != nil || got.Code != "SCHEMA_UNSUPPORTED" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestErrorsNeverCarrySystemText(t *testing.T) {
	r := fresh(t)
	r.m.failAt["put"] = errors.New("/var/lib/secret: permission denied")
	c := serve(t, r.Engine, 901, nil)
	err := c.PutPeer(bg, PeerArgs{Peer: device(3, "home")})
	wantCode(t, err, "INTERNAL")
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("leaked: %v", err)
	}
}

func TestEventsArriveWithoutAsking(t *testing.T) {
	r := fresh(t)
	c := serve(t, r.Engine, 901, nil)
	events, err := c.Watch(bg)
	if err != nil {
		t.Fatal(err)
	}
	p := r.view().Policy.Clone()
	p.Revision++
	p.Profiles[0].Filters = []string{}
	if _, err := c.Apply(bg, ApplyArgs{ChangeID: "c1", Policy: p, ConfirmWithin: time.Minute}); err != nil {
		t.Fatal(err)
	}
	r.c.advance(time.Minute)
	for {
		select {
		case ev := <-events:
			if ev.Kind == "settled" {
				if ev.Settled.Reason != "timeout" {
					t.Fatalf("%+v", ev.Settled)
				}
				return
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the daemon was not told that the change was undone")
		}
	}
}

// The daemon watches again on the same connection when it could not use what it
// learned the first time. It must not wait on a channel that nobody fills.
func TestTheNewestWatchHears(t *testing.T) {
	r := fresh(t)
	c := serve(t, r.Engine, 901, nil)
	old, err := c.Watch(bg)
	r.must(err)
	events, err := c.Watch(bg)
	r.must(err)
	r.publish(Event{Kind: "rules"})
	for _, x := range []struct {
		from <-chan Event
		want bool
	}{{old, false}, {events, true}} {
		select {
		case ev, open := <-x.from:
			if open != x.want || open && ev.Kind != "rules" {
				t.Fatalf("%+v, open %v", ev, open)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("nothing arrived, and the channel is still open")
		}
	}
	select {
	case ev := <-events:
		t.Fatalf("%+v came twice", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestHelloHidesFilesOfTheConsole(t *testing.T) {
	h := host()
	h.Upstream.CAFile = "/etc/cavevpn/ca.pem"
	e, err := New(Options{Host: h, Dir: t.TempDir(), System: newMachine(), Clock: newClock()})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Hello()
	if err != nil || got.Host.Upstream.CAFile != "" {
		t.Fatalf("%v %q", err, got.Host.Upstream.CAFile)
	}
}

func TestLostConnectionIsReported(t *testing.T) {
	r := fresh(t)
	c := serve(t, r.Engine, 901, nil)
	events, err := c.Watch(bg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case _, open := <-events:
		if open {
			t.Fatal("event after close")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the end of the connection went unnoticed")
	}
	if _, err := c.Hello(bg); err != nil {
		t.Fatalf("no new connection: %v", err)
	}
}

func BenchmarkRequest(b *testing.B) {
	dir, err := os.MkdirTemp("", "h")
	if err != nil {
		b.Fatal(err)
	}
	defer os.RemoveAll(dir)
	e, err := New(Options{Host: host(), Dir: b.TempDir(), System: newMachine(), Clock: newClock(), Seed: seed})
	if err != nil {
		b.Fatal(err)
	}
	if err := e.Start(bg); err != nil {
		b.Fatal(err)
	}
	defer e.Stop()
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		b.Fatal(err)
	}
	ctx, stop := context.WithCancel(bg)
	defer stop()
	go func() {
		_ = (&Server{Engine: e, DaemonUID: 901, Caller: func(net.Conn) (int, error) { return 901, nil }}).Serve(ctx, ln)
	}()
	c := NewClient(filepath.Join(dir, "s"))
	defer c.Close()
	b.ResetTimer()
	for b.Loop() {
		if _, err := c.Status(bg); err != nil {
			b.Fatal(err)
		}
	}
	_ = netstate.Categories
}
