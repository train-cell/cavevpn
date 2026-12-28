package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
)

// ErrClosed means the connection to the agent ended.
var ErrClosed = errors.New("connection to the agent closed")

// Client is a small client for the agent channel. The console commands of the
// agent use it, and the tests drive a real agent with it.
type Client struct {
	nc     net.Conn
	next   atomic.Int64
	mu     sync.Mutex
	wait   map[string]chan contracts.ResponseFrame
	err    error
	done   chan struct{}
	Events chan contracts.StreamEvent // closed when the connection ends
}

// NewClient starts reading from an open connection.
func NewClient(nc net.Conn) *Client {
	c := &Client{nc: nc, wait: map[string]chan contracts.ResponseFrame{}, done: make(chan struct{}), Events: make(chan contracts.StreamEvent, 1024)}
	go c.read()
	return c
}

// Close ends the connection.
func (c *Client) Close() error { return c.nc.Close() }

func (c *Client) read() {
	r := bufio.NewReaderSize(c.nc, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		var probe struct {
			Event     string `json:"event"`
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(line, &probe) != nil {
			break
		}
		if probe.Event != "" {
			var ev contracts.StreamEvent
			if json.Unmarshal(line, &ev) != nil {
				break
			}
			c.Events <- ev
			continue
		}
		var f contracts.ResponseFrame
		if json.Unmarshal(line, &f) != nil {
			break
		}
		c.mu.Lock()
		ch := c.wait[f.RequestID]
		delete(c.wait, f.RequestID)
		if ch == nil && f.RequestID == NoRequest && f.Error != nil {
			c.err = errors.New(f.Error.ReasonCode)
		}
		c.mu.Unlock()
		if ch != nil {
			ch <- f
		}
	}
	c.nc.Close()
	c.mu.Lock()
	if c.err == nil {
		c.err = ErrClosed
	}
	for id, ch := range c.wait {
		close(ch)
		delete(c.wait, id)
	}
	c.mu.Unlock()
	close(c.done)
	close(c.Events)
}

// Do sends one request and waits for its answer. It fills in the request ID and
// schema version when they are missing.
func (c *Client) Do(ctx context.Context, env contracts.Envelope) (contracts.ResponseFrame, error) {
	if env.SchemaVersion == 0 {
		env.SchemaVersion = contracts.SupportedSchemaVersion
	}
	if env.RequestID == "" {
		env.RequestID = "req-" + strconv.FormatInt(c.next.Add(1), 10)
	}
	if len(env.Payload) == 0 {
		env.Payload = json.RawMessage(`{}`)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return contracts.ResponseFrame{}, err
	}
	ch := make(chan contracts.ResponseFrame, 1)
	c.mu.Lock()
	if c.err != nil {
		defer c.mu.Unlock()
		return contracts.ResponseFrame{}, c.err
	}
	c.wait[env.RequestID] = ch
	c.mu.Unlock()
	if _, err := c.nc.Write(append(b, '\n')); err != nil {
		// The agent hung up. What it said before that is still to be read.
		select {
		case <-c.done:
		case <-time.After(time.Second):
		}
		return contracts.ResponseFrame{}, c.failure(err)
	}
	select {
	case f, ok := <-ch:
		if !ok {
			return contracts.ResponseFrame{}, c.failure(ErrClosed)
		}
		return f, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.wait, env.RequestID)
		c.mu.Unlock()
		return contracts.ResponseFrame{}, ctx.Err()
	}
}

func (c *Client) failure(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return err
}
