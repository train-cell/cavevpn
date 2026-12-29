package ipc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestPeerCredAllowlistIdempotencyAndRevision(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has a named pipe instead, and this socket does not say who asks there")
	}
	dir, err := os.MkdirTemp("/tmp", "cvpn-ipc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	var calls int32
	srv, err := Serve(sock, []string{"connection.connect", "core.snapshot"}, func(cred PeerCred, cmd string, payload json.RawMessage) (json.RawMessage, string, bool) {
		if cred.Pid <= 0 {
			t.Errorf("expected real peer PID > 0, got %+v", cred)
		}
		if cmd == "connection.connect" {
			atomic.AddInt32(&calls, 1)
			return json.RawMessage(`{"op":"op-1"}`), "", true
		}
		return json.RawMessage(`{"state":"OFF"}`), "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. E01-01 unknown schema version rejected
	rBadVer, err := Call(sock, Request{SchemaVersion: 2, RequestID: "r0", Command: "core.snapshot", Payload: json.RawMessage(`{}`)}, 2*time.Second)
	if err != nil || rBadVer.OK || rBadVer.ReasonCode != "UPDATE_REJECTED" {
		t.Fatalf("expected UPDATE_REJECTED for v2, got %+v (%v)", rBadVer, err)
	}

	// 2. Command outside allowlist rejected
	rBadCmd, err := Call(sock, Request{SchemaVersion: 1, RequestID: "r1", Command: "shell.exec", Payload: json.RawMessage(`{}`)}, 2*time.Second)
	if err != nil || rBadCmd.OK || rBadCmd.ReasonCode != "PERMISSION_DENIED" {
		t.Fatalf("expected PERMISSION_DENIED, got %+v (%v)", rBadCmd, err)
	}

	// 3. E01-02 idempotency replay returns same result without double execution; different payload conflicts
	rev0 := uint64(0)
	r1, err := Call(sock, Request{
		SchemaVersion: 1, RequestID: "r2", Command: "connection.connect",
		ExpectedRevision: &rev0, IdempotencyKey: "k-1", Payload: json.RawMessage(`{"exit":"e1"}`),
	}, 2*time.Second)
	if err != nil || !r1.OK || r1.Revision != 1 {
		t.Fatalf("first connect failed: %+v (%v)", r1, err)
	}
	r2, err := Call(sock, Request{
		SchemaVersion: 1, RequestID: "r3", Command: "connection.connect",
		ExpectedRevision: &rev0, IdempotencyKey: "k-1", Payload: json.RawMessage(`{"exit":"e1"}`),
	}, 2*time.Second)
	if err != nil || !r2.OK || string(r2.Result) != string(r1.Result) {
		t.Fatalf("idempotent replay failed: %+v (%v)", r2, err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("expected 1 real mutation, got %d", calls)
	}

	rConflict, err := Call(sock, Request{
		SchemaVersion: 1, RequestID: "r4", Command: "connection.connect",
		IdempotencyKey: "k-1", Payload: json.RawMessage(`{"exit":"e2"}`),
	}, 2*time.Second)
	if err != nil || rConflict.OK || rConflict.ReasonCode != "STALE_REVISION" {
		t.Fatalf("expected conflict on mismatched idempotency payload, got %+v (%v)", rConflict, err)
	}

	// 4. Stale expectedRevision rejected
	rStale, err := Call(sock, Request{
		SchemaVersion: 1, RequestID: "r5", Command: "connection.connect",
		ExpectedRevision: &rev0, IdempotencyKey: "k-2", Payload: json.RawMessage(`{"exit":"e2"}`),
	}, 2*time.Second)
	if err != nil || rStale.OK || rStale.ReasonCode != "STALE_REVISION" {
		t.Fatalf("expected STALE_REVISION, got %+v (%v)", rStale, err)
	}

	// 5. E05-06: IPC retry after commit using same idempotency key returns original operation without creating a second interface
	rAfterDrop, err := Call(sock, Request{
		SchemaVersion: 1, RequestID: "r6-after-drop", Command: "connection.connect",
		IdempotencyKey: "k-1", Payload: json.RawMessage(`{"exit":"e1"}`),
	}, 2*time.Second)
	if err != nil || !rAfterDrop.OK || string(rAfterDrop.Result) != string(r1.Result) || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("E05-06 failed: replay after IPC drop caused duplicate commit (%d calls): %+v", calls, rAfterDrop)
	}
}
