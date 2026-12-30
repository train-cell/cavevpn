package engine

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/storage"
)

// answerLimit leaves a little of the two seconds a client waits.
const answerLimit = 1900 * time.Millisecond

// call is one request that passed validation.
type call struct {
	ctx  context.Context
	who  agentapi.Caller
	name string
	key  string
	base int64
	raw  json.RawMessage
}

func (c *call) read(v any) *agentapi.Error {
	if json.Unmarshal(c.raw, v) != nil {
		return refuse("INVALID_REQUEST")
	}
	return nil
}

// reader answers from what is known. mutation prepares a change, and commit
// makes it real.
type (
	reader   func(c *call) (any, *agentapi.Error)
	mutation func(c *call) (*change, *agentapi.Error)
)

// change is an accepted mutation before it happened. Either all of it happens
// or nothing.
type change struct {
	result  any                  // nil answers with the operation or the new revision; a func gets the revision
	bump    bool                 // it changes settings or the requested connection
	db      func(*storage.Tx)    // stored together with the answer
	op      *contracts.Operation // starts with this change
	job     *job                 // for the coordinator, handed over in the same step
	apply   func(m *model)       // after it was stored, under mu
	events  []string             // events without data
	extra   func(send publisher) // events with data
	after   func()               // after everybody was told
	undo    func()               // it could not be stored
	audit   string               // kind for the log
	follows string               // operation of a module that decides how it ends in the log
	always  bool                 // happens even when nothing can be stored
	erases  bool                 // something a person named is deleted with it
	private bool                 // only the account that asked hears of op
}

type publisher func(name string, data any)

// Answers to these commands stay in memory. They change nothing that has to
// survive a restart, and some carry what must never be written: a file with
// addresses, or the password of a gateway administrator.
var memoryOnly = map[string]bool{
	"exits.inspect": true, "exits.deviceKey": true, "health.run": true, "advice.ask": true, "diagnostics.save": true, "speed.cancel": true,
	"updates.check": true, "updates.verify": true,
	"gatewayAdmin.open": true, "gatewayAdmin.close": true, "gatewayAdmin.request": true,
}

// Module commands that change settings, and what the log calls them.
var (
	moduleBumps = map[string]bool{"gateway.enroll": true, "gateway.confirm": true, "gateway.leave": true}
	moduleAudit = map[string]string{"gateway.confirm": "gateway-joined", "gateway.leave": "gateway-left", "updates.install": "update-installed"}
)

// These commands do not touch settings, so they do not wait for each other.
var concurrent = map[string]bool{"exits.inspect": true, "health.run": true, "advice.ask": true, "speed.cancel": true}

// calls remembers which requests run and what was answered lately.
type calls struct {
	mu     sync.Mutex
	open   map[string]*flight
	recent map[string]*flight
	order  []string
	bytes  int
}

type flight struct {
	digest []byte
	done   chan struct{}
	reply  *ipc.Reply
	at     time.Time
}

const (
	keptCalls     = 256
	keptCallBytes = 4 << 20
	keptCallTime  = 10 * time.Minute
)

func (c *calls) init() { c.open, c.recent = map[string]*flight{}, map[string]*flight{} }

func (c *calls) recall(id string, now time.Time) *flight {
	if f := c.recent[id]; f != nil && now.Sub(f.at) <= keptCallTime {
		return f
	}
	return nil
}

func (c *calls) remember(id string, f *flight) {
	if old := c.recent[id]; old != nil {
		c.bytes -= len(old.reply.Result)
	} else {
		c.order = append(c.order, id)
	}
	c.recent[id] = f
	c.bytes += len(f.reply.Result)
	for len(c.order) > keptCalls || c.bytes > keptCallBytes && len(c.order) > 1 {
		c.bytes -= len(c.recent[c.order[0]].reply.Result)
		delete(c.recent, c.order[0])
		c.order = c.order[1:]
	}
}

// Authorize lets root and the people named at installation in.
func (e *Engine) Authorize(c agentapi.Caller) bool { return c.Root || e.users[c.UID] }

// Handle answers one request.
func (e *Engine) Handle(ctx context.Context, conn *ipc.Conn, env contracts.Envelope) *ipc.Reply {
	cmd, ok := e.reg.Commands[env.Command]
	if !ok {
		return e.no(because("INVALID_REQUEST", "UNKNOWN_COMMAND"))
	}
	if len(env.Payload) == 0 {
		env.Payload = json.RawMessage("{}")
	}
	if err := cmd.Request.ValidateJSON(env.Payload); err != nil {
		return e.no(invalid(err))
	}
	if env.Command == "core.snapshot" {
		return e.sendSnapshot(conn, env)
	}
	c := &call{ctx: ctx, who: conn.Caller, name: env.Command, key: env.IdempotencyKey, raw: env.Payload}
	return e.serve(c, cmd, env.ExpectedRevision)
}

func (e *Engine) serve(c *call, cmd *schema.Command, base *int64) *ipc.Reply {
	if cmd.Kind == "read" {
		if h := e.readers[c.name]; h != nil {
			return e.answer(h(c))
		}
		h := e.slowReader(c.name)
		if h == nil {
			h = e.module
		}
		c.raw = bytes.Clone(c.raw)
		return e.await(c.ctx, e.fly(func() *ipc.Reply { return e.answer(h(c)) }))
	}
	if c.key == "" || base == nil {
		return e.no(refuseWith("INVALID_REQUEST", map[string]any{"field": "idempotencyKey"}))
	}
	c.base = *base
	digest, err := e.digest(c)
	if err != nil {
		return e.no(refuse("INVALID_REQUEST"))
	}
	id, client := callID(c), c.ctx

	e.calls.mu.Lock()
	f := e.calls.open[id]
	if f == nil {
		f = e.calls.recall(id, e.now())
	}
	if f != nil {
		e.calls.mu.Unlock()
		if !hmac.Equal(f.digest, digest) {
			return e.no(because("CONFLICT", "KEY_REUSED"))
		}
		return e.await(client, f)
	}
	f = &flight{digest: digest, done: make(chan struct{})}
	e.calls.open[id] = f
	e.calls.mu.Unlock()

	// The work goes on when it takes longer than the client may wait, so it
	// needs its own copy.
	c.raw, c.ctx = bytes.Clone(c.raw), e.ctx
	e.bg(func() {
		r := e.once(c, digest)
		clear(c.raw)
		e.calls.mu.Lock()
		f.reply, f.at = r, e.now()
		delete(e.calls.open, id)
		if memoryOnly[c.name] && r.Err == nil {
			e.calls.remember(id, f)
		}
		e.calls.mu.Unlock()
		close(f.done)
	})
	return e.await(client, f)
}

func callID(c *call) string { return c.who.UID + "\x00" + c.key }

func (e *Engine) fly(run func() *ipc.Reply) *flight {
	f := &flight{done: make(chan struct{})}
	e.bg(func() { f.reply = run(); close(f.done) })
	return f
}

// await gives up before the client does. The work goes on, and the same key
// finds its result later.
func (e *Engine) await(client context.Context, f *flight) *ipc.Reply {
	t := time.NewTimer(answerLimit)
	defer t.Stop()
	select {
	case <-f.done:
		return f.reply
	case <-client.Done():
	case <-t.C:
	}
	return e.no(&agentapi.Error{Code: "TIMEOUT", Retryable: true})
}

// digest identifies the content of a request without keeping it. The order of
// the fields does not matter.
func (e *Engine) digest(c *call) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(c.raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, e.hashKey)
	h.Write([]byte(c.name))
	h.Write([]byte{0})
	h.Write(canonical)
	clear(canonical)
	return h.Sum(nil), nil
}

// once runs a request that is not running and was not answered lately.
func (e *Engine) once(c *call, digest []byte) *ipc.Reply {
	if !memoryOnly[c.name] && e.db != nil {
		a, found, err := e.db.Answer(c.ctx, c.who.UID, c.key)
		switch {
		case err != nil:
			return e.no(refuse("INTERNAL"))
		case found && !hmac.Equal(a.Digest, digest):
			return e.no(because("CONFLICT", "KEY_REUSED"))
		case found && len(a.Body) == 0:
			return e.no(because("CONFLICT", "OUTCOME_UNKNOWN"))
		case found:
			return &ipc.Reply{Revision: e.revision(), Result: a.Body}
		}
	}
	h := e.mutations[c.name]
	if h == nil {
		return e.moduleChange(c, digest)
	}
	if !concurrent[c.name] {
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		if r := e.sameRequest(c); r != nil {
			return r
		}
	}
	if r := e.stale(c); r != nil {
		return r
	}
	ch, err := h(c)
	if err != nil {
		return e.no(err)
	}
	return e.commit(c, ch, digest)
}

func (e *Engine) stale(c *call) *ipc.Reply {
	if rev := e.revision(); c.base != rev {
		return e.no(refuseWith("STALE_REVISION", map[string]any{"revision": rev}))
	}
	return nil
}

func (e *Engine) revision() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.revision
}

type (
	newRevision struct {
		Revision int64 `json:"revision"`
	}
	started struct {
		OperationID string              `json:"operationId"`
		Operation   contracts.Operation `json:"operation"`
	}
)

// commit stores a change together with its answer, applies it, and then tells
// everybody. A change that cannot be stored did not happen.
func (e *Engine) commit(c *call, ch *change, digest []byte) *ipc.Reply {
	e.mu.Lock()
	rev, audit := e.m.revision, e.m.prefs.AuditLog
	e.mu.Unlock()
	if ch.bump {
		rev++
	}
	result := ch.result
	if ch.op != nil {
		ch.op.Revision = &rev
		if result == nil {
			result = started{ch.op.OperationID, *ch.op}
		}
	}
	if result == nil {
		result = newRevision{rev}
	}
	if f, ok := result.(func(int64) any); ok {
		result = f(rev)
	}
	body, err := json.Marshal(result)
	if err != nil {
		return e.no(refuse("INTERNAL"))
	}
	reply := &ipc.Reply{Revision: rev, Result: body}
	ev := storage.Event{At: e.now(), Kind: ch.audit, Role: role(c.who), Result: "ok", Revision: rev}
	if ch.op != nil {
		ev.Op, ev.Result = ch.op.OperationID, ch.op.Result
	} else if ch.follows != "" {
		ev.Op = ch.follows
		ev.Result, ev.Reason = e.endOf(ch.follows)
	}
	if keep := !memoryOnly[c.name]; keep || ch.bump || ch.db != nil || ch.op != nil {
		err := e.store(func(tx *storage.Tx) error {
			if ch.db != nil {
				ch.db(tx)
			}
			if ch.bump {
				tx.PutSetting("revision", rev)
			}
			if ch.op != nil {
				tx.PutOperation(*ch.op)
			}
			if keep {
				tx.PutAnswer(storage.Answer{UID: c.who.UID, Key: c.key, Command: c.name, Digest: digest, Revision: rev, Body: body, CreatedAt: e.now()})
			}
			if ch.audit != "" && audit {
				tx.Audit(ev)
			}
			return nil
		})
		if err != nil && !ch.always {
			if ch.undo != nil {
				ch.undo()
			}
			return e.no(e.storageError(err))
		}
		if err != nil { // only memory can remember it now
			e.calls.mu.Lock()
			e.calls.remember(callID(c), &flight{digest: digest, done: over, reply: reply, at: e.now()})
			e.calls.mu.Unlock()
		}
	}

	e.mu.Lock()
	e.m.revision = rev
	if ch.op != nil {
		if ch.private {
			e.m.private[ch.op.OperationID] = c.who.UID
		}
		e.m.putOp(*ch.op)
		e.tellOp(nil, *ch.op)
	}
	if ch.apply != nil {
		ch.apply(&e.m)
	}
	if ch.job != nil {
		e.submit(ch.job)
	}
	e.refresh()
	for _, name := range ch.events {
		e.publish(nil, name, nil)
	}
	if ch.extra != nil {
		ch.extra(func(name string, data any) { e.publish(nil, name, data) })
	}
	e.mu.Unlock()
	if ch.after != nil {
		ch.after()
	}
	if ch.erases {
		e.tidyPolicy()
		e.erased()
	}
	return reply
}

var over = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func role(c agentapi.Caller) string {
	if c.Root {
		return "administrator"
	}
	return "user"
}

var errNoDatabase = errors.New("the database cannot be used")

// store writes to the database and keeps its health in the model.
func (e *Engine) store(f func(*storage.Tx) error) error {
	if e.db == nil {
		return errNoDatabase
	}
	// A write that began is finished, also when the agent stops meanwhile. Cut off
	// in the middle, SQLite gives the connection back only after Close returned,
	// and its extra file stays behind.
	err := e.db.Update(context.WithoutCancel(e.ctx), f)
	now := "ok"
	switch {
	case errors.Is(err, storage.ErrStorageFull):
		now = "full"
	case errors.Is(err, storage.ErrReadOnly):
		now = "read-only"
	case err != nil:
		return err
	}
	e.mu.Lock()
	e.m.storage = now
	e.mu.Unlock()
	return err
}

func (e *Engine) storageError(err error) *agentapi.Error {
	switch {
	case errors.Is(err, storage.ErrStorageFull):
		return &agentapi.Error{Code: "STORAGE_FULL", Retryable: true, Cause: err}
	case errors.Is(err, errNoDatabase):
		return &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": e.unread}, NextAction: "recovery.inspect", Cause: err}
	case errors.Is(err, storage.ErrReadOnly):
		return &agentapi.Error{Code: "INTERNAL", Params: map[string]any{"reason": "STORAGE_READ_ONLY"}, Cause: err}
	}
	return &agentapi.Error{Code: "INTERNAL", Cause: err}
}

func invalid(err error) *agentapi.Error {
	a := refuse("INVALID_REQUEST")
	var v *schema.Violation
	if errors.As(err, &v) {
		a.Params = map[string]any{"field": v.Path, "rule": v.Rule}
	}
	return a
}

func (e *Engine) no(err *agentapi.Error) *ipc.Reply {
	return &ipc.Reply{Revision: e.revision(), Err: &contracts.ApiError{
		SchemaVersion: contracts.SupportedSchemaVersion, ReasonCode: err.Code, SafeParams: err.Params, Retryable: err.Retryable, NextAction: opt(err.NextAction),
	}}
}

func (e *Engine) answer(v any, err *agentapi.Error) *ipc.Reply {
	if err != nil {
		return e.no(err)
	}
	b, merr := json.Marshal(v)
	if merr != nil {
		return e.no(refuse("INTERNAL"))
	}
	return &ipc.Reply{Revision: e.revision(), Result: b}
}

// sendSnapshot answers core.snapshot. The subscription, the answer and the next
// event are ordered by the same lock, so nothing falls between them.
func (e *Engine) sendSnapshot(conn *ipc.Conn, env contracts.Envelope) *ipc.Reply {
	var req contracts.CoreSnapshotRequest
	_ = json.Unmarshal(env.Payload, &req)
	v := e.current()
	if req.Subscribe == nil || !*req.Subscribe {
		conn.SendSnapshot(env.RequestID, v.snap.Revision, v.of(conn.Caller))
		return nil
	}
	e.mu.Lock()
	v = e.view.Load()
	watched := e.hub.Watched()
	fresh := e.hub.Subscribe(conn, req.Visible == nil || *req.Visible)
	conn.SendSnapshot(env.RequestID, v.snap.Revision, v.of(conn.Caller))
	woke := !watched && e.hub.Watched()
	e.mu.Unlock()
	if woke {
		for _, f := range e.feeds {
			f.wake()
		}
		e.jobs.poke() // checks are due sooner while somebody looks
	}
	if fresh {
		e.arrived(conn.Caller.UID)
	}
	return nil
}

// module hands a request to the module that owns the command.
func (e *Engine) module(c *call) (any, *agentapi.Error) {
	f := e.modules[c.name]
	if f == nil {
		return nil, refuse("NOT_IMPLEMENTED")
	}
	return f.handle(c)
}

// moduleChange runs a changing command of a module. A note before it starts
// makes sure that a crash in the middle is not answered by doing it twice.
func (e *Engine) moduleChange(c *call, digest []byte) *ipc.Reply {
	if e.modules[c.name] == nil {
		return e.no(refuse("NOT_IMPLEMENTED"))
	}
	if r := e.stale(c); r != nil {
		return r
	}
	keep := !memoryOnly[c.name]
	if keep {
		if err := e.store(func(tx *storage.Tx) error {
			tx.PutAnswer(storage.Answer{UID: c.who.UID, Key: c.key, Command: c.name, Digest: digest, CreatedAt: e.now()})
			return nil
		}); err != nil {
			return e.no(e.storageError(err))
		}
	}
	v, aerr := e.module(c)
	if aerr != nil {
		if keep {
			_ = e.store(func(tx *storage.Tx) error { tx.DropAnswer(c.who.UID, c.key); return nil })
		}
		return e.no(aerr)
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	ch := &change{result: v, bump: moduleBumps[c.name], always: true, audit: moduleAudit[c.name]}
	if u, ok := v.(contracts.UpdatesInstallResponse); ok {
		ch.follows = u.OperationID
	}
	return e.commit(c, ch, digest)
}
