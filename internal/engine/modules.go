package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/storage"
)

// feed is one module with a queue of its own. A module that is slow, or fails
// badly, loses events. It never holds up the connection.
type feed struct {
	m        agentapi.Module
	handlers map[string]agentapi.Handler
	queue    chan func()
	quit     chan struct{}
	done     sync.WaitGroup
	running  atomic.Bool
	broken   atomic.Bool
}

const feedLength = 256

// Add registers the commands of modules before Start. Two owners for one command
// are a mistake in the program, so it does not start.
func (e *Engine) Add(ms ...agentapi.Module) error {
	for _, m := range ms {
		if err := e.addModule(m); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) addModule(m agentapi.Module) error {
	f := &feed{m: m, handlers: m.Handlers(), queue: make(chan func(), feedLength), quit: make(chan struct{})}
	for name := range f.handlers {
		_, declared := e.reg.Commands[name]
		if !declared || e.modules[name] != nil || e.readers[name] != nil || e.mutations[name] != nil {
			return fmt.Errorf("module %s cannot own the command %s", m.Name(), name)
		}
		e.modules[name] = f
	}
	e.feeds = append(e.feeds, f)
	return nil
}

func (f *feed) start(e *Engine) error {
	if err := os.MkdirAll(filepath.Join(e.o.Dir, f.m.Name()), 0o700); err != nil {
		return err
	}
	f.running.Store(true) // events may arrive while it starts
	if err := f.m.Start(e.ctx, host{e, f}); err != nil {
		f.running.Store(false)
		return fmt.Errorf("module %s: %w", f.m.Name(), err)
	}
	f.done.Add(1)
	go func() {
		defer f.done.Done()
		for {
			select {
			case g := <-f.queue:
				f.safely(g)
			case <-f.quit:
				return
			}
		}
	}()
	return nil
}

func (f *feed) stop() {
	if !f.running.Swap(false) {
		return
	}
	close(f.quit)
	f.done.Wait()
	f.safely(func() { _ = f.m.Stop() })
}

func (f *feed) safely(g func()) {
	defer func() {
		if recover() != nil {
			f.broken.Store(true)
		}
	}()
	g()
}

func (f *feed) push(g func()) {
	if f.broken.Load() || !f.running.Load() {
		return
	}
	select {
	case f.queue <- g:
	default: // the module notices the gap in its own numbers, nobody waits
	}
}

func (f *feed) wake() {
	if w, ok := f.m.(agentapi.Waker); ok {
		f.push(w.Wake)
	}
}

func (f *feed) handle(c *call) (v any, err *agentapi.Error) {
	defer func() {
		if recover() != nil {
			v, err = nil, refuse("INTERNAL")
		}
	}()
	return f.handlers[c.name](c.ctx, agentapi.Call{Caller: c.who, Command: c.name, Payload: c.raw})
}

// tell shows an event to the modules that want to see it.
func (e *Engine) tell(from *feed, name string, data any) {
	for _, f := range e.feeds {
		if o, ok := f.m.(agentapi.Observer); ok && f != from {
			f.push(func() { o.Observe(name, data) })
		}
	}
}

func (e *Engine) tellProbe(p agentapi.Probe) {
	for _, f := range e.feeds {
		if o, ok := f.m.(agentapi.Observer); ok {
			f.push(func() { o.ObserveProbe(p) })
		}
	}
}

// host is what one module sees of the engine.
type host struct {
	e *Engine
	f *feed
}

var (
	_ agentapi.Host      = host{}
	_ agentapi.Attention = host{}
)

func (h host) Snapshot() contracts.Snapshot { return h.e.current().snap }

func (h host) Publish(event string, data any) {
	h.e.mu.Lock()
	defer h.e.mu.Unlock()
	h.e.publish(h.f, event, data)
}

func (h host) Preferences() contracts.Preferences {
	h.e.mu.Lock()
	defer h.e.mu.Unlock()
	return h.e.m.prefs
}

func (h host) Now() time.Time      { return h.e.now() }
func (h host) Mono() time.Duration { return h.e.mono() }
func (h host) Recheck()            { h.e.pathInQuestion() }
func (h host) Watched() bool       { return h.e.hub.Watched() }

// DataDir is a directory of the module's own, so two modules cannot collide.
func (h host) DataDir() string { return filepath.Join(h.e.o.Dir, h.f.m.Name()) }

func (h host) Draft(handle, format string, consume bool) ([]byte, *agentapi.Error) {
	return h.e.drafts.file(handle, format, consume, h.e.mono())
}

func (h host) RunOperation(kind string, fn func(ctx context.Context, stage func(string)) *agentapi.Error) (contracts.Operation, *agentapi.Error) {
	e := h.e
	op := e.newOp(kind)
	if err := e.store(func(tx *storage.Tx) error { tx.PutOperation(op); return nil }); err != nil {
		return op, h.e.storageError(err)
	}
	e.mu.Lock()
	e.m.putOp(op)
	e.tellOp(h.f, op)
	e.mu.Unlock()
	e.bg(func() {
		err := func() (err *agentapi.Error) {
			defer func() {
				if recover() != nil {
					err = refuse("INTERNAL")
				}
			}()
			return fn(e.ctx, func(stage string) { e.stage(op.OperationID, stage) })
		}()
		if err != nil {
			e.finish(op.OperationID, "error", err.Code)
			return
		}
		e.finish(op.OperationID, "ok", "")
	})
	return op, nil
}

// newOp prepares an operation. Its generation is reserved now, so the answer to
// the client already names it.
func (e *Engine) newOp(kind string) contracts.Operation {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.jobs.generation++
	return contracts.Operation{OperationID: randomID("op"), Type: kind, Stage: "PREFLIGHT", Generation: int64(e.jobs.generation), StartedAt: stamp(e.now()), Result: "pending"}
}

// editOp changes a running operation. It returns false when it already ended.
func (e *Engine) editOp(id string, f func(*contracts.Operation)) (contracts.Operation, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	o, ok := e.m.ops[id]
	if !ok || o.Result != "pending" {
		return o, false
	}
	before := o
	f(&o)
	if o != before {
		e.m.putOp(o)
		e.tellOp(nil, o)
		e.refresh()
	}
	return o, true
}

func (e *Engine) stage(id, stage string) {
	e.editOp(id, func(o *contracts.Operation) { o.Stage = stage })
}

// prompt shows that the system asks the person for permission.
func (e *Engine) prompt(id string, open bool) {
	e.editOp(id, func(o *contracts.Operation) {
		if open {
			o.ReasonCode = ptr(ReasonPermission)
		} else {
			o.ReasonCode = nil
		}
	})
}

// finish ends an operation once.
func (e *Engine) finish(id, result, reason string) {
	o, ok := e.editOp(id, func(o *contracts.Operation) { endOp(o, result, reason, e.now()) })
	if ok {
		e.bg(func() { e.keepOp(o) })
	}
}

// keepOp stores how an operation ended. That only matters to somebody who asks
// after a restart or reads the log, so a full disk does not change the outcome.
// It waits its turn: the log may be switched off at this moment, and then
// nothing about the operation stays.
func (e *Engine) keepOp(o contracts.Operation) {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	_ = e.store(func(tx *storage.Tx) error { e.putEnd(tx, o); return nil })
}

func (e *Engine) putEnd(tx *storage.Tx, o contracts.Operation) {
	if !e.logs() {
		tx.DropOperation(o.OperationID)
		return
	}
	tx.PutOperation(o)
	tx.Ended(o.OperationID, o.Result, val(o.ReasonCode))
}
