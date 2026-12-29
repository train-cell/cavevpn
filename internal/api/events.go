package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewaystore"
)

// Topics of the event stream. An event says that something is worth reading
// again and never what it is, so the stream needs no filter for each reader.
const (
	TopicDevices  = "devices"
	TopicPolicy   = "policy"
	TopicChange   = "change"
	TopicHealth   = "health"
	TopicIdentity = "identity"
	TopicSettings = "settings"
	TopicReset    = "reset" // something was missed, read everything again
)

const (
	backlog    = 256
	maxStreams = 16
	heartbeat  = 15 * time.Second
)

// Notice is one event.
type Notice struct {
	ID    string    `json:"id"`
	Topic string    `json:"topic"`
	At    time.Time `json:"at"`
	n     uint64
}

// Bus keeps the last events, so a reader that was away for a moment continues
// where it stopped. Numbers start again with the program, therefore the
// program's own name is part of every id.
type Bus struct {
	mu      sync.Mutex
	run     string
	n       uint64
	ring    []Notice
	wake    chan struct{}
	streams int
	arrived chan struct{}
}

// NewBus starts empty.
func NewBus() *Bus {
	return &Bus{run: gatewaystore.NewID("ev"), wake: make(chan struct{}), arrived: make(chan struct{}, 1)}
}

// Publish announces a topic.
func (b *Bus) Publish(topic string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	b.ring = append(b.ring, Notice{ID: b.run + "." + strconv.FormatUint(b.n, 10), Topic: topic, At: time.Now().UTC(), n: b.n})
	if len(b.ring) > backlog {
		b.ring = append(b.ring[:0:0], b.ring[len(b.ring)-backlog:]...)
	}
	close(b.wake)
	b.wake = make(chan struct{})
}

// Wake lets every open stream look again whether its reader may still read. It
// follows each step that ends sessions.
func (b *Bus) Wake() {
	b.mu.Lock()
	defer b.mu.Unlock()
	close(b.wake)
	b.wake = make(chan struct{})
}

// After returns what happened after an id, the newest id, and a channel that
// closes with the next event. An id from another run, or one that is too old,
// gives a reset.
func (b *Bus) After(id string) ([]Notice, string, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	last := b.run + "." + strconv.FormatUint(b.n, 10)
	if id == "" {
		return nil, last, b.wake
	}
	run, num, _ := strings.Cut(id, ".")
	n, err := strconv.ParseUint(num, 10, 64)
	oldest := b.n + 1
	if len(b.ring) > 0 {
		oldest = b.ring[0].n
	}
	if err != nil || run != b.run || n > b.n || n+1 < oldest {
		return []Notice{{ID: last, Topic: TopicReset, At: time.Now().UTC()}}, last, b.wake
	}
	var out []Notice
	for _, e := range b.ring {
		if e.n > n {
			out = append(out, e)
		}
	}
	return out, last, b.wake
}

func (b *Bus) enter() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.streams >= maxStreams {
		return false
	}
	b.streams++
	if b.streams == 1 {
		select {
		case b.arrived <- struct{}{}:
		default:
		}
	}
	return true
}

func (b *Bus) leave() { b.mu.Lock(); defer b.mu.Unlock(); b.streams-- }

// Arrived signals that the first screen was opened.
func (b *Bus) Arrived() <-chan struct{} { return b.arrived }

// Watched reports whether somebody looks at a screen right now.
func (b *Bus) Watched() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.streams > 0 }

// stream sends events as they happen. Reading them does not count as activity,
// and it ends when the session ends.
func (s *Server) stream(c *call) (any, error) {
	if !s.Events.enter() {
		return nil, refuse("BUSY", "too-many-streams")
	}
	defer s.Events.leave()
	c.raw = true
	rc := http.NewResponseController(c.w)
	h := c.w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("X-Accel-Buffering", "no")
	send := func(text string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := c.w.Write([]byte(text))
		return err == nil && rc.Flush() == nil
	}
	list, last, wake := s.Events.After(c.Header.Get("Last-Event-ID"))
	hello := last
	if len(list) > 0 {
		hello = c.Header.Get("Last-Event-ID") // nothing is skipped when the line breaks right here
	}
	if !send(fmt.Sprintf("retry: 2000\nid: %s\nevent: hello\ndata: {}\n\n", strings.Map(printable, hello))) {
		return nil, nil
	}
	// The request's own time limit is for ordinary answers.
	gone := c.client.Done()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		for _, e := range list {
			b, _ := json.Marshal(e)
			if !send(fmt.Sprintf("id: %s\nevent: notice\ndata: %s\n\n", e.ID, b)) {
				return nil, nil
			}
			last = e.ID
		}
		select {
		case <-gone:
			return nil, nil
		case <-s.closing:
			return nil, nil
		case <-wake:
		case <-beat.C:
			if !send(": \n\n") {
				return nil, nil
			}
		}
		if !s.still(c) {
			send("event: signed-out\ndata: {}\n\n")
			return nil, nil
		}
		list, _, wake = s.Events.After(last)
	}
}

func printable(r rune) rune {
	if r <= ' ' || r > '~' {
		return -1
	}
	return r
}

// still checks that the session was not ended in the meantime.
func (s *Server) still(c *call) bool {
	if c.session == nil {
		return true
	}
	in := false
	err := s.Store.Do(c.client, func(t *gatewaystore.Tx) (err error) { in, err = t.SignedIn(c.session.Login); return err })
	return in || err != nil // a store that is busy for a moment signs nobody out
}

// next is the same for a reader that can only ask and wait, like the desktop
// app behind its own channel.
func (s *Server) next(c *call) (any, error) {
	if !s.Events.enter() {
		return nil, refuse("BUSY", "too-many-streams")
	}
	defer s.Events.leave()
	after := c.URL.Query().Get("after")
	list, last, wake := s.Events.After(after)
	if after != "" && len(list) == 0 {
		t := time.NewTimer(heartbeat)
		defer t.Stop()
		select {
		case <-wake:
			list, last, _ = s.Events.After(after)
		case <-t.C:
		case <-s.closing:
		case <-c.client.Done():
		}
	}
	if list == nil {
		list = []Notice{}
	}
	return map[string]any{"events": list, "last": last}, nil
}
