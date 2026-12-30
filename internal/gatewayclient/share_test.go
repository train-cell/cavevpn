package gatewayclient

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// signedIn opens the way to the gateway and signs its owner in.
func (w *world) signedIn(gateway, fingerprint string) (session string) {
	w.t.Helper()
	var s struct{ SessionID string }
	w.until("gatewayAdmin.open", obj{"gatewayId": gateway, "fingerprint": fingerprint}, &s)
	if r := w.ask(s.SessionID, "POST", "/v1/session", obj{"password": password}); r.Status != 201 {
		w.t.Fatalf("%+v", r)
	}
	return s.SessionID
}

// hurry makes the module give up on an answer soon, as after its real patience.
func (w *world) hurry() { w.m.patience = 30 * time.Millisecond }

// The gateway keeps the question for news open for a quarter of a minute. The
// window gets an empty answer in time, and what happens meanwhile is not lost.
func TestNewsNeedNoLongAnswer(t *testing.T) {
	w := start(t)
	b, p := w.join()
	id := w.signedIn(b.GatewayID, b.GatewayFingerprint)
	next := func(after string) (r struct {
		Status int
		Body   struct {
			Events []struct{ Topic string }
			Last   string
		}
	}) {
		t.Helper()
		q := obj{"background": "1"}
		if after != "" {
			q["after"] = after
		}
		w.ok("gatewayAdmin.read", obj{"sessionId": id, "path": news, "query": q}, &r)
		if r.Status != 200 {
			t.Fatalf("%+v", r)
		}
		return r
	}
	last := next("").Body.Last
	if last == "" {
		t.Fatal("no place to go on from")
	}
	w.hurry()
	for range 3 {
		began := time.Now()
		if r := next(last); len(r.Body.Events) != 0 || r.Body.Last != last {
			t.Fatalf("news out of nothing: %+v", r)
		}
		if took := time.Since(began); took > time.Second {
			t.Fatalf("the window waited %v", took)
		}
	}
	if n := w.works(); n != 1 {
		t.Fatalf("%d questions are open at the gateway", n)
	}
	p.do("POST", "/v1/enrollments", obj{"name": "Phone", "groupId": "home"})
	for range 200 {
		if r := next(last); len(r.Body.Events) > 0 {
			if r.Body.Events[0].Topic != "devices" || r.Body.Last == last {
				t.Fatalf("%+v", r)
			}
			return
		}
	}
	t.Fatal("the news never came")
}

func (w *world) works() int {
	w.m.admin.mu.Lock()
	defer w.m.admin.mu.Unlock()
	return len(w.m.admin.work)
}

// Over SSH the first word can take longer than a window waits. Asking again
// joins the same attempt and the same change, and neither happens twice.
func TestAskingAgainJoinsTheSameWork(t *testing.T) {
	w := start(t)
	b, p := w.join()
	real, gate, dials := w.m.admin.dial, make(chan struct{}), make(chan struct{}, 32)
	w.m.admin.dial = func(ctx context.Context, target, uid string) (net.Conn, error) {
		dials <- struct{}{}
		<-gate
		return real(ctx, target, uid)
	}
	w.hurry()
	open := obj{"gatewayId": b.GatewayID, "fingerprint": b.GatewayFingerprint}
	for range 3 {
		w.refused("gatewayAdmin.open", open, "TIMEOUT", "")
	}
	if len(dials) != 1 {
		t.Fatalf("%d attempts for one wish", len(dials))
	}
	close(gate)
	var s struct{ SessionID string }
	w.until("gatewayAdmin.open", open, &s)
	if len(w.m.admin.open) != 1 {
		t.Fatalf("%d channels", len(w.m.admin.open))
	}
	w.until("gatewayAdmin.request", obj{"sessionId": s.SessionID, "method": "POST", "path": "/v1/session", "body": obj{"password": password}, "idempotencyKey": "sign-in-1"}, nil)

	// A change on a line that hangs.
	gate = make(chan struct{})
	w.m.admin.take(s.SessionID, "501").c.CloseIdleConnections()
	wish := func(name string) obj {
		return obj{"sessionId": s.SessionID, "method": "POST", "path": "/v1/enrollments", "body": obj{"name": name, "groupId": "home"}, "idempotencyKey": "one-wish-1"}
	}
	w.refused("gatewayAdmin.request", wish("Phone"), "TIMEOUT", "")
	w.refused("gatewayAdmin.request", wish("Another phone"), "CONFLICT", "KEY_REUSED")
	w.refused("gatewayAdmin.request", wish("Phone"), "TIMEOUT", "")
	// Another person at this computer has no part in it.
	if err := w.call("502", "gatewayAdmin.request", wish("Phone"), nil); err == nil || err.Params["reason"] != "ADMIN_SESSION_OVER" {
		t.Fatalf("%v", err)
	}
	close(gate)
	var r reply
	w.until("gatewayAdmin.request", wish("Phone"), &r)
	if r.Status != 201 {
		t.Fatalf("%+v", r)
	}
	if list := p.do("GET", "/v1/devices", nil)["devices"].([]any); len(list) != 2 {
		t.Fatalf("one wish made %d devices", len(list)-1)
	}
	if n := w.works(); n != 0 {
		t.Fatalf("%d answers are kept after somebody had them", n)
	}

	// The end of the session is the end of its work.
	gate = make(chan struct{})
	defer close(gate)
	w.m.admin.take(s.SessionID, "501").c.CloseIdleConnections()
	w.refused("gatewayAdmin.read", obj{"sessionId": s.SessionID, "path": "/v1/status"}, "TIMEOUT", "")
	w.ok("gatewayAdmin.close", obj{"sessionId": s.SessionID}, nil)
	if n := w.works(); n != 0 {
		t.Fatalf("%d", n)
	}
}

// until asks again as the window does.
func (w *world) until(name string, q, into any) {
	w.t.Helper()
	for range 500 {
		if err := w.call("501", name, q, into); err == nil {
			return
		} else if err.Code != "TIMEOUT" || !err.Retryable {
			w.t.Fatalf("%s: %+v", name, err)
		}
	}
	w.t.Fatal(name, " never ends")
}

func TestReadingTheGatewayHasTheSameLimits(t *testing.T) {
	w := start(t)
	b, _ := w.join()
	id := w.signedIn(b.GatewayID, b.GatewayFingerprint)
	var r reply
	w.ok("gatewayAdmin.read", obj{"sessionId": id, "path": "/v1/devices", "query": obj{"background": "1"}}, &r)
	if r.Status != 200 || len(r.Body["devices"].([]any)) != 1 {
		t.Fatalf("%+v", r)
	}
	if err := w.call("502", "gatewayAdmin.read", obj{"sessionId": id, "path": "/v1/devices"}, nil); err == nil || err.Params["reason"] != "ADMIN_SESSION_OVER" {
		t.Fatalf("another user of this computer uses the session: %v", err)
	}
	for _, path := range []string{"/v1/events", "/v1/backups", "/v1/console/code", "/v1/devices/x/revoke", "/v1/"} {
		w.refused("gatewayAdmin.read", obj{"sessionId": id, "path": path}, "PERMISSION_DENIED", "ADMIN_CALL")
	}
	w.refused("gatewayAdmin.read", obj{"sessionId": id, "path": "/v1/devices", "query": obj{"x": []string{"y"}}}, "INVALID_REQUEST", "")

	// A window that asks for everything at once is stopped, not served.
	w.hurry()
	gate := make(chan struct{})
	defer close(gate)
	for n := range maxWork {
		go w.m.share(context.Background(), fmt.Sprint("x", n), 0, func(context.Context) (any, *agentapi.Error) { <-gate; return nil, nil })
	}
	for w.works() < maxWork {
		time.Sleep(time.Millisecond)
	}
	if err := w.call("501", "gatewayAdmin.read", obj{"sessionId": id, "path": "/v1/devices"}, nil); err == nil || err.Code != "BUSY" {
		t.Fatalf("%v", err)
	}
	if mark([]byte("a"), "b") == mark([]byte("ab")) || mark([]byte("a"), "b") != mark([]byte("a"), "b") {
		t.Fatal("a mark does not tell one request from another")
	}
}
