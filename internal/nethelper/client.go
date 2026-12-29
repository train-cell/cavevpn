package nethelper

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Socket is where the helper listens on an installed machine.
const Socket = "/run/cavevpn-net/helper.sock"

// Client talks to the helper. One connection carries every request, so a
// request costs a few hundred microseconds and no new process.
type Client struct {
	path string
	dial func(ctx context.Context) (net.Conn, error)

	mu     sync.Mutex
	conn   net.Conn
	next   uint64
	calls  map[uint64]chan response
	events chan Event // nil until Watch
}

// NewClient does not connect yet. The first call does.
func NewClient(path string) *Client {
	c := &Client{path: path, calls: map[uint64]chan response{}}
	c.dial = func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", c.path)
	}
	return c
}

// Close ends the connection.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *Client) connect(ctx context.Context) error {
	if c.conn != nil {
		return nil
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return &Error{Code: "AGENT_UNREACHABLE", Cause: err}
	}
	c.conn = conn
	go c.read(conn)
	return nil
}

func (c *Client) read(conn net.Conn) {
	in := bufio.NewReaderSize(conn, 64<<10)
	for {
		line, err := readLine(in)
		if err != nil {
			break
		}
		var r response
		if json.Unmarshal(line, &r) != nil {
			break
		}
		c.mu.Lock()
		if r.Event != nil {
			if c.events != nil {
				select {
				case c.events <- *r.Event:
				default:
				}
			}
			c.mu.Unlock()
			continue
		}
		wait := c.calls[r.ID]
		delete(c.calls, r.ID)
		c.mu.Unlock()
		if wait != nil {
			wait <- r
		}
	}
	_ = conn.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != conn {
		return
	}
	c.conn = nil
	for id, wait := range c.calls {
		wait <- response{ID: id, Code: "AGENT_UNREACHABLE"}
		delete(c.calls, id)
	}
	if c.events != nil {
		close(c.events)
		c.events = nil
	}
}

func (c *Client) call(ctx context.Context, op string, args, result any) error {
	q := request{Version: Version, Op: op}
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		q.Args = b
	}
	wait := make(chan response, 1)
	c.mu.Lock()
	if err := c.connect(ctx); err != nil {
		c.mu.Unlock()
		return err
	}
	c.next++
	q.ID = c.next
	b, err := json.Marshal(q)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	c.calls[q.ID] = wait
	conn := c.conn
	if op == OpWatch {
		// Only the newest one listens. Whoever watched before has given up.
		if c.events != nil {
			close(c.events)
		}
		c.events = result.(chan Event)
	}
	_, err = conn.Write(append(b, '\n'))
	if err != nil {
		delete(c.calls, q.ID)
		c.mu.Unlock()
		_ = conn.Close()
		return &Error{Code: "AGENT_UNREACHABLE", Cause: err}
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.calls, q.ID)
		c.mu.Unlock()
		return &Error{Code: "TIMEOUT", Cause: ctx.Err()}
	case r := <-wait:
		if r.Code != "" {
			return fail(r.Code, r.Detail)
		}
		if result == nil || op == OpWatch {
			return nil
		}
		if err := json.Unmarshal(r.Result, result); err != nil {
			return &Error{Code: "SCHEMA_UNSUPPORTED", Cause: err}
		}
		return nil
	}
}

// Watch delivers events until the connection ends, then closes the channel.
func (c *Client) Watch(ctx context.Context) (<-chan Event, error) {
	events := make(chan Event, 32)
	return events, c.call(ctx, OpWatch, nil, events)
}

func (c *Client) Hello(ctx context.Context) (h Hello, err error) {
	return h, c.call(ctx, OpHello, nil, &h)
}
func (c *Client) Status(ctx context.Context) (s Status, err error) {
	return s, c.call(ctx, OpStatus, nil, &s)
}
func (c *Client) Peers(ctx context.Context) (p []netstate.Peer, err error) {
	return p, c.call(ctx, OpPeerList, nil, &p)
}
func (c *Client) Check(ctx context.Context, p netstate.Policy) error {
	return c.call(ctx, OpCheck, p, nil)
}
func (c *Client) Apply(ctx context.Context, a ApplyArgs) (r ApplyResult, err error) {
	return r, c.call(ctx, OpApply, a, &r)
}
func (c *Client) Confirm(ctx context.Context, id string) (s Settled, err error) {
	return s, c.call(ctx, OpConfirm, ChangeArgs{id}, &s)
}
func (c *Client) Rollback(ctx context.Context, id string) (s Settled, err error) {
	return s, c.call(ctx, OpRollback, ChangeArgs{id}, &s)
}
func (c *Client) Reopen(ctx context.Context, group string) error {
	return c.call(ctx, OpReopen, GroupArgs{group}, nil)
}
func (c *Client) PutPeer(ctx context.Context, a PeerArgs) error {
	return c.call(ctx, OpPeerPut, a, nil)
}
func (c *Client) RevokePeer(ctx context.Context, id string) error {
	return c.call(ctx, OpPeerRevoke, PeerIDArgs{id}, nil)
}
func (c *Client) RemovePeer(ctx context.Context, id string) error {
	return c.call(ctx, OpPeerRemove, PeerIDArgs{id}, nil)
}
func (c *Client) SyncPeers(ctx context.Context, p []netstate.Peer) error {
	return c.call(ctx, OpPeerSync, SyncArgs{p}, nil)
}
func (c *Client) Probe(ctx context.Context, profile string) (h Health, err error) {
	return h, c.call(ctx, OpProbe, ProfileArgs{profile}, &h)
}
func (c *Client) CheckAddress(ctx context.Context, profile string) (h Health, err error) {
	return h, c.call(ctx, OpAddress, ProfileArgs{profile}, &h)
}
func (c *Client) PrepareExit(ctx context.Context, id string) (r KeyResult, err error) {
	return r, c.call(ctx, OpExitPrepare, PeerIDArgs{id}, &r)
}
func (c *Client) SaveExit(ctx context.Context, a ExitSaveArgs) (e netstate.Exit, err error) {
	return e, c.call(ctx, OpExitSave, a, &e)
}
func (c *Client) RemoveExit(ctx context.Context, id string) error {
	return c.call(ctx, OpExitRemove, PeerIDArgs{id}, nil)
}
func (c *Client) PutFilter(ctx context.Context, a FilterArgs) (f Filter, err error) {
	return f, c.call(ctx, OpFilterPut, a, &f)
}
func (c *Client) Rules(ctx context.Context) (r RulesResult, err error) {
	return r, c.call(ctx, OpRules, nil, &r)
}
func (c *Client) Repair(ctx context.Context) error    { return c.call(ctx, OpRepair, nil, nil) }
func (c *Client) RemoveAll(ctx context.Context) error { return c.call(ctx, OpRemoveAll, nil, nil) }
