package ipc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/crash"
)

const (
	// MaxLine is the limit for ordinary requests.
	MaxLine = 64 << 10
	// MaxImportLine is the limit for the one command that carries a file.
	MaxImportLine = 2 << 20
	// MaxResponse is the limit for an answer.
	MaxResponse = 1 << 20

	importCommand = "exits.inspect"

	maxConns        = 32
	maxInFlight     = 32
	maxQueuedEvents = 256
	lineTimeout     = 10 * time.Second // to finish a line once it started
	writeTimeout    = 5 * time.Second  // for a client that stopped reading
)

// NoRequest is the requestId of an answer to something that had none.
const NoRequest = "-"

// Reply is the outcome of one request.
type Reply struct {
	Revision int64
	Result   []byte // one JSON object
	Err      *contracts.ApiError
}

// Backend decides who may speak and answers requests.
type Backend interface {
	Authorize(agentapi.Caller) bool
	// Handle answers one request. The payload is only valid during the call.
	// It returns nil after it already answered through Conn.SendSnapshot.
	Handle(ctx context.Context, c *Conn, env contracts.Envelope) *Reply
}

// Server accepts connections and moves messages. It knows nothing about what a
// command means.
type Server struct {
	t       Transport
	b       Backend
	hub     *Hub
	ln      net.Listener
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	mu      sync.Mutex
	conns   map[*Conn]struct{}
	onLeave func()
}

// NewServer returns a server that is not listening yet.
func NewServer(t Transport, hub *Hub, b Backend) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{t: t, b: b, hub: hub, ctx: ctx, cancel: cancel, conns: map[*Conn]struct{}{}}
}

// OnLeave sets a function that runs after a subscriber went away.
func (s *Server) OnLeave(f func()) { s.onLeave = f }

// Listen opens the address, so a second agent fails before it touches anything.
func (s *Server) Listen() error {
	ln, err := s.t.Listen()
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

// Serve accepts connections until Close.
func (s *Server) Serve() {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			// Out of descriptors or a similar passing problem.
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		s.accept(nc)
	}
}

// Close stops listening and drops every connection.
func (s *Server) Close() {
	s.cancel()
	if s.ln != nil {
		s.ln.Close()
	}
	s.mu.Lock()
	for c := range s.conns {
		c.fail()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Server) accept(nc net.Conn) {
	caller, err := s.t.Peer(nc)
	if err != nil || !s.b.Authorize(caller) {
		refuse(nc, "PERMISSION_DENIED")
		return
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	ctx, cancel := context.WithCancel(s.ctx)
	c := &Conn{Caller: caller, nc: nc, srv: s, ctx: ctx, cancel: cancel, streamID: "st-" + hex.EncodeToString(id), wake: make(chan struct{}, 1)}
	s.mu.Lock()
	if len(s.conns) >= maxConns || s.ctx.Err() != nil {
		s.mu.Unlock()
		cancel()
		refuse(nc, "BUSY")
		return
	}
	s.conns[c] = struct{}{}
	s.wg.Add(2)
	s.mu.Unlock()
	go c.write()
	go c.read()
}

func refuse(nc net.Conn, code string) {
	_ = nc.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = nc.Write(appendReply(nil, NoRequest, Reply{Err: &contracts.ApiError{SchemaVersion: 1, ReasonCode: code, Retryable: code == "BUSY"}}))
	nc.Close()
}

// Conn is one connected client.
type Conn struct {
	Caller   agentapi.Caller
	nc       net.Conn
	srv      *Server
	ctx      context.Context
	cancel   context.CancelFunc
	streamID string
	visible  atomic.Bool

	mu     sync.Mutex
	queue  []item
	events int
	closed bool
	drain  bool // send what is queued, then hang up
	wake   chan struct{}
	seq    int64 // owned by the writer
}

type item struct {
	kind  uint8 // reply | snapshot | event | gap
	frame []byte
	ev    Event
	reqID string
	rev   int64
}

const (
	itemReply = iota
	itemSnapshot
	itemEvent
	itemGap
)

func (c *Conn) fail() {
	c.mu.Lock()
	was := c.closed
	c.closed = true
	c.mu.Unlock()
	if !was {
		c.cancel()
		c.nc.Close()
	}
}

func (c *Conn) enqueue(it item) {
	c.mu.Lock()
	if !c.closed {
		c.queue = append(c.queue, it)
	}
	c.mu.Unlock()
	c.signal()
}

func (c *Conn) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// push queues an event. It returns false when the client is too slow for an
// event that must not be lost.
func (c *Conn) push(ev Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return true
	}
	if ev.Latest {
		for i := len(c.queue) - 1; i >= 0; i-- {
			if c.queue[i].kind == itemEvent && c.queue[i].ev.Name == ev.Name {
				c.queue[i].ev = ev
				return true
			}
		}
	}
	if c.events >= maxQueuedEvents {
		if ev.Terminal {
			return false
		}
		// The client must notice, so the lost event keeps its number.
		if n := len(c.queue); n == 0 || c.queue[n-1].kind != itemGap {
			c.queue = append(c.queue, item{kind: itemGap})
		}
		return true
	}
	c.queue = append(c.queue, item{kind: itemEvent, ev: ev})
	c.events++
	c.signal()
	return true
}

// SendSnapshot answers a request with a snapshot that carries the identity of
// this client's stream. Call it under the lock that orders Publish.
func (c *Conn) SendSnapshot(requestID string, revision int64, body []byte) {
	c.enqueue(item{kind: itemSnapshot, reqID: requestID, rev: revision, frame: body})
}

func (c *Conn) write() {
	defer c.srv.wg.Done()
	defer c.fail()
	buf := make([]byte, 0, 4096)
	for {
		c.mu.Lock()
		batch := c.queue
		c.queue = nil
		c.events = 0
		closed, drain := c.closed, c.drain
		c.mu.Unlock()
		if closed || (drain && len(batch) == 0) {
			return
		}
		if len(batch) == 0 {
			select {
			case <-c.wake:
				continue
			case <-c.ctx.Done():
				return
			}
		}
		buf = buf[:0]
		for i := range batch {
			it := &batch[i]
			switch it.kind {
			case itemReply:
				buf = append(buf, it.frame...)
			case itemSnapshot:
				buf = appendReplyHead(buf, it.reqID, true, it.rev)
				buf = append(buf, `,"result":`...)
				buf = appendSnapshot(buf, c.streamID, c.seq, it.frame)
				buf = append(buf, '}', '\n')
			case itemEvent:
				c.seq++
				buf = appendEvent(buf, it.ev, c.streamID, c.seq)
			case itemGap:
				c.seq++
			}
			if len(buf) >= 256<<10 {
				if !c.flush(buf) {
					return
				}
				buf = buf[:0]
			}
		}
		if len(buf) > 0 && !c.flush(buf) {
			return
		}
		if cap(buf) > 512<<10 {
			buf = make([]byte, 0, 4096)
		}
	}
}

func (c *Conn) flush(b []byte) bool {
	_ = c.nc.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := c.nc.Write(b)
	return err == nil
}

func (c *Conn) read() {
	defer c.srv.wg.Done()
	defer func() {
		c.fail()
		c.srv.mu.Lock()
		delete(c.srv.conns, c)
		c.srv.mu.Unlock()
		if c.srv.hub.remove(c) && c.srv.onLeave != nil {
			c.srv.onLeave()
		}
	}()
	inFlight := make(chan struct{}, maxInFlight)
	var pending []byte
	chunk := make([]byte, 16<<10)
	for {
		if len(pending) > 0 {
			_ = c.nc.SetReadDeadline(time.Now().Add(lineTimeout))
		} else {
			_ = c.nc.SetReadDeadline(time.Time{})
		}
		n, err := c.nc.Read(chunk)
		data := chunk[:n]
		for len(data) > 0 {
			i := bytes.IndexByte(data, '\n')
			if i < 0 {
				if len(pending)+len(data) > MaxImportLine {
					c.refuseLine(pending, "INVALID_REQUEST")
					c.hangUp()
					return
				}
				pending = grow(pending, data)
				break
			}
			line := grow(pending, data[:i])
			pending = nil
			data = data[i+1:]
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			if len(line) > MaxImportLine {
				c.refuseLine(line, "INVALID_REQUEST")
				c.hangUp()
				return
			}
			select {
			case inFlight <- struct{}{}:
				c.srv.wg.Add(1)
				go func() {
					defer c.srv.wg.Done()
					defer crash.Report()
					c.serve(line)
					clear(line) // an import carries a private key
					<-inFlight
				}()
			default:
				c.refuseLine(line, "BUSY")
			}
		}
		clear(chunk[:n])
		if err != nil {
			return
		}
	}
}

// grow appends without leaving copies of the old content behind, because a
// line can hold a private key.
func grow(b, more []byte) []byte {
	if len(b)+len(more) <= cap(b) {
		return append(b, more...)
	}
	n := make([]byte, len(b)+len(more), 2*len(b)+len(more))
	copy(n, b)
	copy(n[len(b):], more)
	clear(b)
	return n
}

func (c *Conn) refuseLine(line []byte, code string) {
	c.reply(requestID(line), Reply{Err: &contracts.ApiError{SchemaVersion: 1, ReasonCode: code, Retryable: code == "BUSY"}})
}

// hangUp lets the writer deliver the answer that explains why, then waits for
// it to close the connection.
func (c *Conn) hangUp() {
	c.mu.Lock()
	c.drain = true
	c.mu.Unlock()
	c.signal()
	<-c.ctx.Done()
}

func (c *Conn) reply(id string, r Reply) {
	frame := appendReply(nil, id, r)
	if len(frame) > MaxResponse {
		frame = appendReply(nil, id, Reply{Revision: r.Revision, Err: &contracts.ApiError{SchemaVersion: 1, ReasonCode: "INTERNAL"}})
	}
	c.enqueue(item{kind: itemReply, frame: frame})
}

func (c *Conn) serve(line []byte) {
	env, code := decode(line)
	if code != "" {
		c.reply(orNone(env.RequestID), Reply{Err: &contracts.ApiError{SchemaVersion: 1, ReasonCode: code}})
		return
	}
	// Work a client asked for goes on when the client leaves, so this is the
	// server's context and not the connection's.
	if r := c.srv.b.Handle(c.srv.ctx, c, env); r != nil {
		c.reply(env.RequestID, *r)
	}
	if env.Command == importCommand {
		clear(env.Payload)
	}
}

// decode checks the envelope and nothing else.
func decode(line []byte) (contracts.Envelope, string) {
	var env contracts.Envelope
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		// A newer version may have fields we do not know. Say that it is the
		// version, so the app can explain what to update.
		var v struct {
			SchemaVersion int    `json:"schemaVersion"`
			RequestID     string `json:"requestId"`
		}
		if json.Unmarshal(line, &v) == nil && v.SchemaVersion != 0 && v.SchemaVersion != contracts.SupportedSchemaVersion {
			return contracts.Envelope{RequestID: v.RequestID}, "SCHEMA_UNSUPPORTED"
		}
		return contracts.Envelope{RequestID: v.RequestID}, "INVALID_REQUEST"
	}
	switch {
	case env.SchemaVersion != contracts.SupportedSchemaVersion:
		return env, "SCHEMA_UNSUPPORTED"
	case env.RequestID == "" || len(env.RequestID) > 128 || env.Command == "" || len(env.IdempotencyKey) > 128:
		return env, "INVALID_REQUEST"
	case env.ExpectedRevision != nil && *env.ExpectedRevision < 0:
		return env, "INVALID_REQUEST"
	case len(line) > MaxLine && env.Command != importCommand:
		return env, "INVALID_REQUEST"
	}
	return env, ""
}

func requestID(line []byte) string {
	var v struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(line, &v)
	return orNone(v.RequestID)
}

func orNone(id string) string {
	if id == "" || len(id) > 128 {
		return NoRequest
	}
	return id
}

func appendReplyHead(b []byte, id string, ok bool, rev int64) []byte {
	b = append(b, `{"schemaVersion":1,"requestId":`...)
	b = appendString(b, id)
	b = append(b, `,"ok":`...)
	b = strconv.AppendBool(b, ok)
	b = append(b, `,"revision":`...)
	return strconv.AppendInt(b, rev, 10)
}

func appendReply(b []byte, id string, r Reply) []byte {
	b = appendReplyHead(b, id, r.Err == nil, r.Revision)
	if r.Err != nil {
		e, _ := json.Marshal(r.Err)
		b = append(b, `,"error":`...)
		b = append(b, e...)
	} else {
		b = append(b, `,"result":`...)
		if len(r.Result) == 0 {
			b = append(b, '{', '}')
		} else {
			b = append(b, r.Result...)
		}
	}
	return append(b, '}', '\n')
}
