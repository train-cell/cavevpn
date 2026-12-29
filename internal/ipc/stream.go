package ipc

import (
	"encoding/json"
	"strconv"
	"sync"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// Event is something the agent tells every subscriber.
type Event struct {
	Name        string
	Revision    int64
	Generation  int64
	OperationID string
	Data        []byte // one JSON object
	// For makes Data for one subscriber, or nil when the event is not for that
	// person. Without it everybody gets Data.
	For func(agentapi.Caller) []byte
	// Snapshot marks Data as the output of SnapshotBody, which still needs the
	// stream identity of the subscriber it goes to.
	Snapshot bool
	// Terminal events are never dropped: a subscriber that cannot take one is
	// disconnected and has to ask again.
	Terminal bool
	// Latest means only the newest one matters while it waits in a queue.
	Latest bool
}

// Hub hands events to all subscribers without waiting for any of them.
type Hub struct {
	mu   sync.Mutex
	subs map[*Conn]struct{}
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{subs: map[*Conn]struct{}{}} }

// Publish queues ev for every subscriber. The caller decides the order by
// calling it under its own lock.
func (h *Hub) Publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		one := ev
		if ev.For != nil {
			if one.Data = ev.For(c.Caller); one.Data == nil {
				continue
			}
		}
		if !c.push(one) {
			delete(h.subs, c)
			c.fail()
		}
	}
}

// Watched reports whether an app window is on screen.
func (h *Hub) Watched() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		if c.visible.Load() {
			return true
		}
	}
	return false
}

// Subscribers returns how many connections receive events.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Subscribe adds c or updates it. It reports whether c is new.
func (h *Hub) Subscribe(c *Conn, visible bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	c.visible.Store(visible)
	_, had := h.subs[c]
	h.subs[c] = struct{}{}
	return !had
}

func (h *Hub) remove(c *Conn) (had bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, had = h.subs[c]
	delete(h.subs, c)
	return had
}

// SnapshotBody is a snapshot without its stream identity. Rendering it once and
// adding the identity per subscriber keeps a snapshot answer free of work.
const snapshotHead = `{"schemaVersion":1,"streamId":"","sequence":0,`

// SnapshotBody cuts the empty stream identity off an encoded snapshot.
func SnapshotBody(encoded []byte) []byte {
	if len(encoded) < len(snapshotHead) || string(encoded[:len(snapshotHead)]) != snapshotHead {
		return nil
	}
	return encoded[len(snapshotHead):]
}

func appendSnapshot(b []byte, streamID string, seq int64, body []byte) []byte {
	b = append(b, `{"schemaVersion":1,"streamId":"`...)
	b = append(b, streamID...)
	b = append(b, `","sequence":`...)
	b = strconv.AppendInt(b, seq, 10)
	b = append(b, ',')
	return append(b, body...)
}

func appendEvent(b []byte, ev Event, streamID string, seq int64) []byte {
	b = append(b, `{"schemaVersion":1,"streamId":"`...)
	b = append(b, streamID...)
	b = append(b, `","sequence":`...)
	b = strconv.AppendInt(b, seq, 10)
	b = append(b, `,"revision":`...)
	b = strconv.AppendInt(b, ev.Revision, 10)
	b = append(b, `,"generation":`...)
	b = strconv.AppendInt(b, ev.Generation, 10)
	b = append(b, `,"event":"`...)
	b = append(b, ev.Name...)
	b = append(b, '"')
	if ev.OperationID != "" {
		b = append(b, `,"operationId":`...)
		b = appendString(b, ev.OperationID)
	}
	b = append(b, `,"data":`...)
	if ev.Snapshot {
		b = appendSnapshot(b, streamID, seq, ev.Data)
	} else {
		b = append(b, ev.Data...)
	}
	return append(b, '}', '\n')
}

func appendString(b []byte, s string) []byte {
	q, _ := json.Marshal(s)
	return append(b, q...)
}
