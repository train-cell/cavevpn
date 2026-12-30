package nethelper

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"

	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/netstate"
)

const (
	maxRequest  = 32 << 20 // a long filter list
	maxInFlight = 16       // per connection
	maxCallers  = 32
)

// Server offers an Engine on a Unix socket.
type Server struct {
	Engine    *Engine
	DaemonUID int
	Log       *slog.Logger
	// Caller tells who is on the other end. Replaced only in tests.
	Caller func(net.Conn) (uid int, err error)
}

// Serve answers until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
	if s.Caller == nil {
		s.Caller = CallerUID
	}
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	seats := make(chan struct{}, maxCallers)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		uid, err := s.Caller(c)
		// The kernel answers this question, the caller cannot lie about it.
		if err != nil || uid != 0 && uid != s.DaemonUID {
			s.Log.Warn("a program without permission called", "uid", uid)
			_ = c.Close()
			continue
		}
		select {
		case seats <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-seats; wg.Done() }()
			defer crash.Report()
			s.talk(ctx, c, uid == 0)
		}()
	}
}

func (s *Server) talk(ctx context.Context, c net.Conn, root bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	var out sync.Mutex
	send := func(r response) {
		b, err := json.Marshal(r)
		if err != nil {
			b, _ = json.Marshal(response{ID: r.ID, Code: "INTERNAL"})
		}
		out.Lock()
		defer out.Unlock()
		if _, err := c.Write(append(b, '\n')); err != nil {
			cancel()
		}
	}
	watching := false
	room := make(chan struct{}, maxInFlight)
	var wg sync.WaitGroup
	defer wg.Wait()
	in := bufio.NewReaderSize(c, 64<<10)
	for {
		line, err := readLine(in)
		if err != nil {
			return
		}
		var q request
		if json.Unmarshal(line, &q) != nil || q.ID == 0 {
			return // not our protocol
		}
		if q.Version != Version {
			send(response{ID: q.ID, Code: "SCHEMA_UNSUPPORTED"})
			return
		}
		if rootOnly[q.Op] && !root {
			s.Log.Warn("the daemon asked for an action only the console may use", "op", q.Op)
			send(response{ID: q.ID, Code: "PERMISSION_DENIED"})
			continue
		}
		if q.Op == OpWatch && watching {
			send(response{ID: q.ID, Result: json.RawMessage("{}")})
			continue // every event is sent already, and once is enough
		}
		if q.Op == OpWatch {
			watching = true
			events, end := s.Engine.Watch()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer end()
				defer crash.Report()
				for {
					select {
					case <-ctx.Done():
						return
					case ev := <-events:
						send(response{Event: &ev})
					}
				}
			}()
			send(response{ID: q.ID, Result: json.RawMessage("{}")})
			continue
		}
		room <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-room; wg.Done() }()
			defer crash.Report()
			result, err := s.handle(ctx, q)
			r := response{ID: q.ID}
			if err == nil {
				r.Result, err = json.Marshal(result)
			}
			if err != nil {
				r.Result, r.Code, r.Detail = nil, Code(err), Detail(err)
				s.Log.Warn("request refused", "op", q.Op, "code", r.Code, "detail", r.Detail, "cause", cause(err))
			}
			send(r)
		}()
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, more, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(line)+len(part) > maxRequest {
			return nil, errors.New("request too large")
		}
		line = append(line, part...)
		if !more {
			return line, nil
		}
	}
}

// strict refuses fields it does not know, so a typing error is not silently
// ignored in something that changes a firewall.
func strict[T any](raw json.RawMessage) (T, error) {
	var v T
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, &Error{Code: "INVALID_REQUEST", Detail: "format", Cause: err}
	}
	if _, err := d.Token(); err != io.EOF {
		return v, fail("INVALID_REQUEST", "format")
	}
	return v, nil
}

type empty struct{}

func with[T any](q request, f func(T) (any, error)) (any, error) {
	a, err := strict[T](q.Args)
	if err != nil {
		return nil, err
	}
	return f(a)
}

func (s *Server) handle(ctx context.Context, q request) (any, error) {
	e := s.Engine
	done := func(err error) (any, error) { return empty{}, err }
	switch q.Op {
	case OpHello:
		return e.Hello()
	case OpStatus:
		return e.Status(ctx)
	case OpPeerList:
		return e.Peers(), nil
	case OpRules:
		return e.Rules(), nil
	case OpRepair:
		return done(e.Repair(ctx))
	case OpCheck:
		return with(q, func(p netstate.Policy) (any, error) { return done(e.Check(ctx, p)) })
	case OpApply:
		return with(q, func(a ApplyArgs) (any, error) { return e.Apply(ctx, a) })
	case OpConfirm:
		return with(q, func(a ChangeArgs) (any, error) { return e.Confirm(ctx, a.ChangeID) })
	case OpRollback:
		return with(q, func(a ChangeArgs) (any, error) { return e.Rollback(ctx, a.ChangeID) })
	case OpReopen:
		return with(q, func(a GroupArgs) (any, error) { return done(e.Reopen(ctx, a.GroupID)) })
	case OpPeerPut:
		return with(q, func(a PeerArgs) (any, error) { return done(e.PutPeer(ctx, a)) })
	case OpPeerRevoke:
		return with(q, func(a PeerIDArgs) (any, error) { return done(e.RevokePeer(ctx, a.ID)) })
	case OpPeerRemove:
		return with(q, func(a PeerIDArgs) (any, error) { return done(e.RemovePeer(ctx, a.ID)) })
	case OpPeerSync:
		return with(q, func(a SyncArgs) (any, error) { return done(e.SyncPeers(ctx, a.Peers)) })
	case OpProbe:
		return with(q, func(a ProfileArgs) (any, error) { return e.Probe(ctx, a.ProfileID) })
	case OpAddress:
		return with(q, func(a ProfileArgs) (any, error) { return e.CheckAddress(ctx, a.ProfileID) })
	case OpExitPrepare:
		return with(q, func(a PeerIDArgs) (any, error) { return e.PrepareExit(a.ID) })
	case OpExitSave:
		return with(q, func(a ExitSaveArgs) (any, error) { return e.SaveExit(a) })
	case OpExitRemove:
		return with(q, func(a PeerIDArgs) (any, error) { return done(e.RemoveExit(a.ID)) })
	case OpFilterPut:
		return with(q, func(a FilterArgs) (any, error) { return e.PutFilter(ctx, a) })
	}
	return nil, fail("NOT_IMPLEMENTED", "")
}
