package engine

import (
	"context"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/storage"
)

// There is one connection for the whole computer, and every account that the
// administrator allowed can ask for it. It belongs to the account that asked
// last. As long as that account is signed in, nobody else ends it, replaces it,
// pauses it or takes its protection away: the programs of its owner go on
// running behind it, also while another person sits in front of the screen, and
// they would be in the open without a word.
//
// Nobody is locked out by that. An administrator can always change everything,
// here and with the recovery that works without this service. When the owner has
// signed out, any allowed account may go on, because nobody is left whom the
// connection protects. The same goes after a new start, until the owner is back.
// What an administrator connected belongs to nobody in particular: there is a
// profile of its own for a protection that people must not go below.
//
// If the system does not tell who is signed in, the owner counts as signed in.
// The other way round, one failed question would open a strict connection to
// everybody.

// byAdmin stands for every administrator. No account has such an ID.
const byAdmin = "administrator"

// Who controls the connection, as the app shows it. It names no account.
const (
	controlYou   = "you"
	controlOther = "other"
	controlAdmin = "administrator"
)

func nameOf(who agentapi.Caller) string {
	if who.Root {
		return byAdmin
	}
	return who.UID
}

const (
	ownerKey    = "connection-owner"
	sessionTime = time.Second // the app waits for less than two
)

// control refuses a change of the connection by somebody who has no say in it.
func (e *Engine) control(who agentapi.Caller) *agentapi.Error {
	owner := e.owner()
	if who.Root || owner == "" || owner == byAdmin || owner == who.UID || !e.signedIn(owner) {
		return nil
	}
	return because("CONFLICT", "CONTROLLED_BY_OTHER")
}

func (e *Engine) owner() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.m.owner
}

func (e *Engine) signedIn(uid string) bool {
	if e.o.SignedIn == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(e.ctx, sessionTime)
	defer cancel()
	in, known := e.o.SignedIn(ctx, uid)
	return in || !known
}

// controlFilters refuses to turn off a filter that the connection of somebody
// else works with. To turn one on takes nothing away from anybody, and neither
// does an exception for a name, which is small and ends by itself.
func (e *Engine) controlFilters(who agentapi.Caller, on map[string]bool) *agentapi.Error {
	e.mu.Lock()
	used := e.m.filtering
	e.mu.Unlock()
	for _, stays := range on {
		if used && !stays {
			return e.control(who)
		}
	}
	return nil
}

// controlVerifier refuses another address service while the connection of somebody
// else is judged by the one that is set.
func (e *Engine) controlVerifier(who agentapi.Caller) *agentapi.Error {
	e.mu.Lock()
	mode := e.m.desired
	e.mu.Unlock()
	if mode != ModeDirect && mode != ModeHomeExit {
		return nil
	}
	return e.control(who)
}

// keepOwner writes down whose connection it is when no request did that.
func (e *Engine) keepOwner() {
	e.bg(func() {
		e.writeMu.Lock()
		defer e.writeMu.Unlock()
		owner := e.owner() // a newer request may have changed it
		_ = e.store(func(tx *storage.Tx) error { tx.PutSetting(ownerKey, owner); return nil })
	})
}

// free ends the control over a connection that is not there any more. A request
// that waits for its turn has an owner already. The caller holds mu.
func (e *Engine) free() {
	if e.jobs.next == nil {
		e.m.owner = ""
	}
}
