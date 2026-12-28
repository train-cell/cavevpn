package enginetest

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/ipc"
)

type sockets struct{ net.Listener }

func (s sockets) Listen() (net.Listener, error)        { return s.Listener, nil }
func (sockets) Peer(net.Conn) (agentapi.Caller, error) { return agentapi.Caller{UID: ann}, nil }

// The answer to "what is the state" over a real socket, one after the other:
// go test -run - -bench Snapshot ./internal/engine/enginetest
func BenchmarkSnapshot(b *testing.B) {
	w := &world{dir: b.TempDir(), os: newOS(""), dns: newDNS(), secrets: &fakeSecrets{m: map[string][]byte{}, state: "ready"}, born: time.Now(), boot: "boot-1"}
	e, err := engine.Open(w.options())
	if err != nil {
		b.Fatal(err)
	}
	l, err := net.Listen("unix", b.TempDir()+"/s")
	if err != nil {
		b.Fatal(err)
	}
	srv := ipc.NewServer(sockets{l}, e.Hub(), e)
	if err := srv.Listen(); err != nil {
		b.Fatal(err)
	}
	go srv.Serve()
	if err := e.Start(); err != nil {
		b.Fatal(err)
	}
	defer func() { srv.Close(); e.Close() }()
	nc, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	c := ipc.NewClient(nc)
	defer c.Close()
	time.Sleep(100 * time.Millisecond)
	calls := w.os.count("Inspect") + w.os.count("Verify")
	for b.Loop() {
		if f, err := c.Do(context.Background(), contracts.Envelope{Command: "core.snapshot", Payload: json.RawMessage("{}")}); err != nil || f.Error != nil {
			b.Fatal(err)
		}
	}
	if w.os.count("Inspect")+w.os.count("Verify") != calls {
		b.Error("a question about the state went to the system")
	}
}
