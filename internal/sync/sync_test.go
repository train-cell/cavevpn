package sync

import (
	"errors"
	"testing"
)

func TestE01_03GapStreamChangeAndE12_03Coalescing(t *testing.T) {
	q := NewQueue(4, "s1", 39, 5)
	if err := q.Push(Event{StreamID: "s1", Sequence: 40, Generation: 5, Kind: "connection.state", Terminal: true, Payload: "CHECKING"}); err != nil {
		t.Fatal(err)
	}
	// Stale generation dropped cleanly without advancing sequence
	if err := q.Push(Event{StreamID: "s1", Sequence: 41, Generation: 4, Kind: "connection.state", Terminal: true, Payload: "OLD"}); err != nil {
		t.Fatal(err)
	}
	// Sequence gap 40 -> 42 triggers resyncNeeded
	if err := q.Push(Event{StreamID: "s1", Sequence: 42, Generation: 5, Kind: "connection.state", Terminal: true}); err == nil || !q.ResyncNeeded() {
		t.Fatal("expected gap resync")
	}
	// Snapshot resets cleanly to stream s2
	q.ApplySnapshot("s2", 10, 6)
	if q.ResyncNeeded() {
		t.Fatal("resync flag should clear after snapshot")
	}
	// Storm of metrics between two terminal transitions (E12-03)
	_ = q.Push(Event{StreamID: "s2", Sequence: 11, Generation: 6, Kind: "connection.state", Terminal: true, Payload: "CONNECTING"})
	for seq := uint64(12); seq <= 30; seq++ {
		_ = q.Push(Event{StreamID: "s2", Sequence: seq, Generation: 6, Kind: "metrics.bytes", Terminal: false, Payload: "bytes"})
	}
	_ = q.Push(Event{StreamID: "s2", Sequence: 31, Generation: 6, Kind: "connection.state", Terminal: true, Payload: "EXIT_ACTIVE"})
	evs := q.Drain()
	if len(evs) != 3 || evs[0].Payload != "CONNECTING" || evs[2].Payload != "EXIT_ACTIVE" {
		t.Fatalf("terminal transitions must survive metrics storm: %+v", evs)
	}
}

func TestBE09Translate(t *testing.T) {
	if got := Translate(errors.New("raw kernel error: DNS timeout")); got != "DNS_UNAVAILABLE" {
		t.Fatalf("got %s", got)
	}
	if got := Translate(errors.New("quota exceeded")); got != "STORAGE_FULL" {
		t.Fatalf("got %s", got)
	}
	if got := Translate(errors.New("something unknown /var/lib/secret")); got != "AGENT_UNREACHABLE" {
		t.Fatalf("raw error must map to closed code, got %s", got)
	}
}
