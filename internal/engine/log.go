package engine

import (
	"context"
	"strconv"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/storage"
)

// The log says what was changed, when, and how that ended. A change that is
// accepted has a line at once. Its result follows when the operation is over,
// and once more when the change is taken back.

const (
	resultPending   = "pending"
	resultTakenBack = "taken-back"

	roleService = "service" // nobody asked; the agent did it by itself

	logPage    = 50
	logPageMax = 200
)

// logs reports whether the person wants a log.
func (e *Engine) logs() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.prefs.AuditLog
}

// endOf is how an operation that already started stands now.
func (e *Engine) endOf(op string) (result, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	o, ok := e.m.ops[op]
	if !ok {
		return resultPending, ""
	}
	return o.Result, val(o.ReasonCode)
}

func (e *Engine) auditList(c *call) (any, *agentapi.Error) {
	var req contracts.AuditListRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	before, limit := int64(0), logPage
	if req.Cursor != nil {
		n, err := strconv.ParseInt(*req.Cursor, 10, 64)
		if err != nil || n < 1 {
			return nil, refuseWith("INVALID_REQUEST", map[string]any{"field": "cursor"})
		}
		before = n
	}
	if req.Limit != nil {
		limit = int(min(*req.Limit, logPageMax))
	}
	if e.db == nil {
		return nil, e.storageError(errNoDatabase)
	}
	list, more, err := e.db.Events(c.ctx, before, limit, e.now())
	if err != nil {
		return nil, e.storageError(err)
	}
	out := contracts.AuditListResponse{Items: []contracts.AuditListResponseItemsItem{}}
	for _, ev := range list {
		out.Items = append(out.Items, contracts.AuditListResponseItemsItem{At: stamp(ev.At), Kind: ev.Kind, Role: ev.Role, Result: ev.Result, ReasonCode: opt(ev.Reason), Revision: ev.Revision})
	}
	if more {
		out.NextCursor = ptr(strconv.FormatInt(list[len(list)-1].ID, 10))
	}
	return out, nil
}

// ClearAudit empties the log and everything else that tells what was done and
// when, also in the journal file of the database and in its copies.
func (e *Engine) ClearAudit(ctx context.Context) error {
	if err := e.store(func(tx *storage.Tx) error { tx.ForgetRecord(); return nil }); err != nil {
		return err
	}
	defer e.erased() // a copy from an earlier version may still have it
	return e.db.Scrub(ctx)
}

// cutOff ends on disk what the agent before this one could not finish.
func (e *Engine) cutOff(were []contracts.Operation) {
	_ = e.store(func(tx *storage.Tx) error {
		for _, o := range were {
			e.putEnd(tx, o)
		}
		tx.CutOff(ReasonInterrupted)
		return nil
	})
}
