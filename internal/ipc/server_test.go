//go:build linux || darwin

package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// echo is a backend whose answers show what reached it.
type echo struct {
	hub     *Hub
	mu      sync.Mutex
	seen    []agentapi.Caller
	allowed func(agentapi.Caller) bool
	handle  func(env contracts.Envelope) *Reply
}

func (e *echo) Authorize(c agentapi.Caller) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, c)
	return e.allowed == nil || e.allowed(c)
}

const body = `"revision":7,"state":"OFF"}`

func (e *echo) Handle(_ context.Context, c *Conn, env contracts.Envelope) *Reply {
	if env.Command == "core.snapshot" {
		var p struct {
			Subscribe bool  `json:"subscribe"`
			Visible   *bool `json:"visible"`
		}
		_ = json.Unmarshal(env.Payload, &p)
		if p.Subscribe {
			e.hub.Subscribe(c, p.Visible == nil || *p.Visible)
		}
		c.SendSnapshot(env.RequestID, 7, []byte(body))
		return nil
	}
	if e.handle != nil {
		return e.handle(env)
	}
	return &Reply{Revision: 7, Result: []byte(`{"command":` + strconv.Quote(env.Command) + `}`)}
}

func start(t *testing.T, e *echo) (*Server, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "run", "a.sock")
	if e.hub == nil {
		e.hub = NewHub()
	}
	s := NewServer(Unix{Path: path}, e.hub, e)
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	t.Cleanup(s.Close)
	return s, path
}

func dial(t *testing.T, path string) *Client {
	t.Helper()
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(nc)
	t.Cleanup(func() { c.Close() })
	return c
}

func do(t *testing.T, c *Client, env contracts.Envelope) contracts.ResponseFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f, err := c.Do(ctx, env)
	if err != nil {
		t.Fatalf("%s: %v", env.Command, err)
	}
	return f
}

func TestManyRequestsShareOneConnection(t *testing.T) {
	release := make(chan struct{})
	e := &echo{}
	e.handle = func(env contracts.Envelope) *Reply {
		if env.Command == "slow.one" {
			<-release
		}
		return &Reply{Revision: 7, Result: []byte(`{"command":` + strconv.Quote(env.Command) + `}`)}
	}
	_, path := start(t, e)
	c := dial(t, path)
	slow := make(chan contracts.ResponseFrame, 1)
	go func() {
		f, _ := c.Do(context.Background(), contracts.Envelope{Command: "slow.one"})
		slow <- f
	}()
	for i := 0; i < 20; i++ {
		f := do(t, c, contracts.Envelope{Command: "fast." + string(rune('a'+i))})
		if !f.OK || f.Revision != 7 || string(f.Result) != `{"command":"fast.`+string(rune('a'+i))+`"}` {
			t.Fatalf("wrong answer: %+v", f)
		}
	}
	close(release)
	if f := <-slow; string(f.Result) != `{"command":"slow.one"}` {
		t.Fatalf("slow answer: %s", f.Result)
	}
	if got := e.seen[0]; got.UID != strconv.Itoa(os.Getuid()) || got.PID != os.Getpid() {
		t.Fatalf("caller %+v is not what the kernel knows", got)
	}
}

func TestStrangersAreRefusedBeforeTheyAreHeard(t *testing.T) {
	e := &echo{allowed: func(agentapi.Caller) bool { return false }}
	e.handle = func(contracts.Envelope) *Reply { t.Error("a stranger reached the backend"); return nil }
	_, path := start(t, e)
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	_ = nc.SetDeadline(time.Now().Add(3 * time.Second))
	r := bufio.NewReader(nc)
	line, err := r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var f contracts.ResponseFrame
	if json.Unmarshal(line, &f) != nil || f.OK || f.Error == nil || f.Error.ReasonCode != "PERMISSION_DENIED" {
		t.Fatalf("got %s", line)
	}
	if _, err := r.ReadByte(); err == nil {
		t.Fatal("the connection stayed open")
	}
}

func TestBadLines(t *testing.T) {
	_, path := start(t, &echo{})
	raw := func(line string) (contracts.ResponseFrame, bool) {
		nc, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		_ = nc.SetDeadline(time.Now().Add(5 * time.Second))
		go nc.Write([]byte(line + "\n"))
		r := bufio.NewReader(nc)
		b, err := r.ReadBytes('\n')
		if err != nil {
			t.Fatalf("no answer to %.40q: %v", line, err)
		}
		var f contracts.ResponseFrame
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		// Is the connection still good for a next request?
		_, _ = nc.Write([]byte(`{"schemaVersion":1,"requestId":"next","command":"a.b","payload":{}}` + "\n"))
		_, err = r.ReadBytes('\n')
		return f, err == nil
	}
	pad := strings.Repeat("x", MaxLine)
	for _, tc := range []struct {
		name, line, id, code string
		alive                bool
	}{
		{"not json", `hello`, "-", "INVALID_REQUEST", true},
		{"newer version", `{"schemaVersion":2,"requestId":"r","command":"a.b","payload":{}}`, "r", "SCHEMA_UNSUPPORTED", true},
		{"newer version with new fields", `{"schemaVersion":2,"requestId":"r","verb":"a.b"}`, "r", "SCHEMA_UNSUPPORTED", true},
		{"identity in the message", `{"schemaVersion":1,"requestId":"r","command":"a.b","payload":{},"uid":0}`, "r", "INVALID_REQUEST", true},
		{"no request id", `{"schemaVersion":1,"command":"a.b","payload":{}}`, "-", "INVALID_REQUEST", true},
		{"negative revision", `{"schemaVersion":1,"requestId":"r","command":"a.b","payload":{},"expectedRevision":-1}`, "r", "INVALID_REQUEST", true},
		{"too long for a normal command", `{"schemaVersion":1,"requestId":"r","command":"a.b","payload":{"x":"` + pad + `"}}`, "r", "INVALID_REQUEST", true},
		{"too long for anything", `{"schemaVersion":1,"requestId":"r","command":"exits.inspect","payload":{"x":"` + strings.Repeat("x", MaxImportLine) + `"}}`, "", "INVALID_REQUEST", false},
	} {
		f, alive := raw(tc.line)
		// An empty id means the line was too long to be sure of its request.
		if f.OK || (tc.id != "" && f.RequestID != tc.id) || f.Error == nil || f.Error.ReasonCode != tc.code || alive != tc.alive {
			t.Errorf("%s: id=%q error=%+v alive=%v", tc.name, f.RequestID, f.Error, alive)
		}
	}
	// The import command may carry a whole file.
	c := dial(t, path)
	big, _ := json.Marshal(map[string]string{"content": strings.Repeat("y", 1<<20)})
	if f := do(t, c, contracts.Envelope{Command: "exits.inspect", Payload: big}); !f.OK {
		t.Fatalf("a 1 MiB import was refused: %+v", f.Error)
	}
}

func TestEventsFollowTheSnapshotWithoutGaps(t *testing.T) {
	e := &echo{}
	_, path := start(t, e)
	c := dial(t, path)
	f := do(t, c, contracts.Envelope{Command: "core.snapshot", Payload: json.RawMessage(`{"subscribe":true}`)})
	var snap contracts.Snapshot
	if err := json.Unmarshal(f.Result, &snap); err != nil || snap.StreamID == "" || snap.Sequence != 0 || snap.State != "OFF" {
		t.Fatalf("snapshot %s: %v", f.Result, err)
	}
	const n = 50
	for i := 1; i <= n; i++ {
		e.hub.Publish(Event{Name: "connection.state", Revision: int64(i), Snapshot: true, Data: []byte(body), Terminal: true})
	}
	for i := 1; i <= n; i++ {
		ev := <-c.Events
		var inner contracts.Snapshot
		_ = json.Unmarshal(ev.Data, &inner)
		if ev.Sequence != int64(i) || ev.Revision != int64(i) || ev.StreamID != snap.StreamID || inner.Sequence != ev.Sequence || inner.StreamID != ev.StreamID {
			t.Fatalf("event %d: %+v", i, ev)
		}
	}
	// Repeating the command updates the same subscription.
	f = do(t, c, contracts.Envelope{Command: "core.snapshot", Payload: json.RawMessage(`{"subscribe":true,"visible":false}`)})
	_ = json.Unmarshal(f.Result, &snap)
	if snap.Sequence != n || e.hub.Subscribers() != 1 || e.hub.Watched() {
		t.Fatalf("after hiding: seq=%d subs=%d watched=%v", snap.Sequence, e.hub.Subscribers(), e.hub.Watched())
	}
	do(t, c, contracts.Envelope{Command: "core.snapshot", Payload: json.RawMessage(`{"subscribe":true}`)})
	if !e.hub.Watched() {
		t.Fatal("a missing visible value must count as visible")
	}
	c.Close()
	waitFor(t, func() bool { return e.hub.Subscribers() == 0 })
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condition not reached")
}

// A client that stops reading must not hold up the agent, must not lose a
// terminal event silently, and must be able to see that it lost others.
func TestSlowReader(t *testing.T) {
	c := &Conn{wake: make(chan struct{}, 1), streamID: "st"}
	if !c.push(Event{Name: "metrics.tick", Latest: true, Data: []byte(`{"n":1}`)}) || !c.push(Event{Name: "metrics.tick", Latest: true, Data: []byte(`{"n":2}`)}) {
		t.Fatal("ticks refused")
	}
	if len(c.queue) != 1 || string(c.queue[0].ev.Data) != `{"n":2}` {
		t.Fatalf("ticks were not merged: %+v", c.queue)
	}
	for i := c.events; i < maxQueuedEvents; i++ {
		if !c.push(Event{Name: "connection.state", Terminal: true, Data: []byte(`{}`)}) {
			t.Fatal("refused below the limit")
		}
	}
	if !c.push(Event{Name: "exits.changed", Data: []byte(`{}`)}) || c.queue[len(c.queue)-1].kind != itemGap {
		t.Fatal("a dropped event must leave a gap")
	}
	if c.push(Event{Name: "connection.state", Terminal: true, Data: []byte(`{}`)}) {
		t.Fatal("a terminal event was dropped without telling anybody")
	}

	// End to end: the hub throws the stuck client out and others keep going.
	e := &echo{}
	_, path := start(t, e)
	stuck, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Close()
	_, _ = stuck.Write([]byte(`{"schemaVersion":1,"requestId":"r","command":"core.snapshot","payload":{"subscribe":true}}` + "\n"))
	good := dial(t, path)
	do(t, good, contracts.Envelope{Command: "core.snapshot", Payload: json.RawMessage(`{"subscribe":true}`)})
	waitFor(t, func() bool { return e.hub.Subscribers() == 2 })
	blob := []byte(`{"x":"` + strings.Repeat("z", 32<<10) + `"}`)
	got := make(chan int64, 1)
	var read atomic.Int64
	go func() {
		var last int64
		for ev := range good.Events {
			last = ev.Sequence
			read.Store(last)
			if ev.Event == "policy.settled" {
				break
			}
		}
		got <- last
	}()
	const sent = 400
	for i := 0; i < sent; i++ {
		// The good client sets the pace. On a busy machine it would otherwise fall
		// behind as well, and be thrown out for a good reason.
		waitFor(t, func() bool { return int64(i)-read.Load() < maxQueuedEvents/4 })
		start := time.Now()
		e.hub.Publish(Event{Name: "connection.state", Terminal: true, Data: blob})
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Fatalf("publish waited %v for a client", d)
		}
		time.Sleep(200 * time.Microsecond)
	}
	e.hub.Publish(Event{Name: "policy.settled", Terminal: true, Data: []byte(`{}`)})
	if last := <-got; last != sent+1 {
		t.Fatalf("the good client got %d of %d events", last, sent+1)
	}
	// By now, and not only when a write to it has taken too long.
	if n := e.hub.Subscribers(); n != 1 {
		t.Fatalf("%d clients are left, so the stuck one still gets events", n)
	}
}

func TestSocketTakeover(t *testing.T) {
	_, path := start(t, &echo{})
	if _, err := (Unix{Path: path}).Listen(); err != ErrInUse {
		t.Fatalf("a second agent got %v", err)
	}
	dir := filepath.Dir(path)
	// A socket file without a listener is what a crash leaves behind.
	stale := filepath.Join(dir, "stale.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	ln.Close()
	if l, err := (Unix{Path: stale}).Listen(); err != nil {
		t.Fatalf("stale socket: %v", err)
	} else {
		l.Close()
	}
	file := filepath.Join(dir, "file")
	_ = os.WriteFile(file, []byte("mine"), 0o600)
	if _, err := (Unix{Path: file}).Listen(); err == nil {
		t.Fatal("a regular file was replaced")
	}
	if b, _ := os.ReadFile(file); string(b) != "mine" {
		t.Fatal("a regular file was changed")
	}
}

func TestGrowClearsWhatItLeavesBehind(t *testing.T) {
	old := append(make([]byte, 0, 6), "secret"...)
	b := grow(old, []byte("-more"))
	if string(b) != "secret-more" || !bytes.Equal(old, make([]byte, 6)) {
		t.Fatalf("b=%q old=%q", b, old)
	}
}

func TestSnapshotHeadMatchesTheGeneratedType(t *testing.T) {
	b, err := json.Marshal(contracts.Snapshot{SchemaVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	tail := SnapshotBody(b)
	if tail == nil {
		t.Fatalf("the generated snapshot no longer starts with %s", snapshotHead)
	}
	var s contracts.Snapshot
	if err := json.Unmarshal(appendSnapshot(nil, "st-1", 42, tail), &s); err != nil || s.StreamID != "st-1" || s.Sequence != 42 {
		t.Fatalf("%+v %v", s, err)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"schemaVersion":1,"requestId":"r","command":"a.b","payload":{}}`))
	f.Add([]byte(`{"schemaVersion":1,"requestId":"r","command":"a.b","payload":{},"expectedRevision":3,"idempotencyKey":"k"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		env, code := decode(b)
		if code == "" && (env.SchemaVersion != 1 || env.RequestID == "" || env.Command == "") {
			t.Fatalf("accepted %q", b)
		}
		if frame := appendReply(nil, requestID(b), Reply{}); !json.Valid(frame) || bytes.Count(frame, []byte("\n")) != 1 {
			t.Fatalf("broken frame %q", frame)
		}
	})
}

func BenchmarkSnapshotRoundTrip(b *testing.B) {
	dir, _ := os.MkdirTemp("/tmp", "cv")
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "a.sock")
	e := &echo{hub: NewHub()}
	s := NewServer(Unix{Path: path}, e.hub, e)
	if err := s.Listen(); err != nil {
		b.Fatal(err)
	}
	go s.Serve()
	defer s.Close()
	nc, err := net.Dial("unix", path)
	if err != nil {
		b.Fatal(err)
	}
	c := NewClient(nc)
	defer c.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.Do(context.Background(), contracts.Envelope{Command: "core.snapshot"}); err != nil {
			b.Fatal(err)
		}
	}
}
