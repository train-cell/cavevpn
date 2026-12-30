package engine

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/storage"
)

// exit is a stored exit with what was found out about it since the start.
type exit struct {
	storage.Exit
	health    string // up | down | unknown
	checkedAt time.Time
	samples   []time.Duration
	ip        string // status of its public address when it was last used
}

// confirmation is an applied change that waits for a person to say it works.
type confirmation struct {
	id       string
	by       string        // the account that made it
	deadline time.Duration // running time
	wall     time.Time
}

// model is everything an answer can be made from without waiting.
type model struct {
	revision   int64
	generation uint64
	prefs      contracts.Preferences     // what everybody shares, without a local model
	own        map[string]ownPreferences // by account
	exits      map[string]*exit
	profiles   map[string]*storage.Profile
	leases     map[string]storage.Lease
	personal   map[string]storage.PersonalRule
	policy     storage.PolicyRevision
	closed     string // the setting of the limit that closed the way back of policy
	ops        map[string]contracts.Operation
	opOrder    []string
	private    map[string]string // whose business an operation is, when it is not everybody's

	f                facts
	desired          string
	activeProfile    string
	activeExit       string
	requestedProfile string
	requestedExit    string
	op               string // the operation the window shows
	pausedUntil      time.Time
	link             target   // of the active connection
	owner            string   // the account that controls what is up or on its way
	workedOn         string   // the network on which a connection was proven last
	gatewayFilters   []string // that the home gateway uses for it, nil when it did not say
	dnsTrouble       string   // why the local resolver could not start
	frozen           bool     // somebody else changed what we set; a person decides
	confirm          *confirmation
	answeredBy       string    // system | local | gateway | tunnel
	filtering        bool      // the lists of this computer decide
	seen             addresses // of the exit seenAt; it leaves memory with the connection
	seenAt           string

	previews   map[string]*preview
	logins     map[string]string // the start of the computer each person was seen in
	measuredAt time.Duration

	network      platform.NetworkInfo
	networkKnown bool
	moves        uint64                 // how often the network changed, or the computer slept
	networks     []platform.NetworkInfo // seen since the start, newest last
	storage      string                 // ok | full | read-only
}

var defaultPreferences = contracts.Preferences{
	Language: "system", Theme: "system", ReducedMotion: "system", CloseToTray: true, AuditLog: true, Notifications: true,
}

// load returns the operations that were cut off when the agent before ended.
func (m *model) load(st storage.AgentState, mono time.Duration, now time.Time, boot string) (cut []contracts.Operation) {
	*m = model{
		prefs: defaultPreferences, exits: map[string]*exit{}, profiles: map[string]*storage.Profile{},
		leases: map[string]storage.Lease{}, personal: map[string]storage.PersonalRule{}, policy: st.LastPolicy,
		ops: map[string]contracts.Operation{}, private: map[string]string{}, desired: ModeOff, answeredBy: "system", storage: "ok",
		f: facts{exitIP: ipNotConfigured}, previews: map[string]*preview{}, logins: map[string]string{},
	}
	_ = json.Unmarshal(st.Settings["logins"], &m.logins)
	_ = json.Unmarshal(st.Settings["revision"], &m.revision)
	_ = json.Unmarshal(st.Settings[ownerKey], &m.owner)
	if raw, ok := st.Settings["preferences"]; ok {
		_ = json.Unmarshal(raw, &m.prefs)
	}
	m.prefs = shared(m.prefs)
	_ = json.Unmarshal(st.Settings["own-preferences"], &m.own)
	for _, x := range st.Exits {
		m.exits[x.ExitID] = &exit{Exit: x, health: unknown, ip: ipNotConfigured}
	}
	for _, p := range st.Profiles {
		m.profiles[p.ProfileID] = &p
	}
	spent := map[string]time.Duration{}
	_ = json.Unmarshal(st.Settings[spentKey], &spent)
	for _, l := range st.Leases {
		if l.Boot != boot {
			// The running time of that start says nothing any more. Go on from
			// what was used up when it was last noted.
			l.Boot, l.Mono, l.Spent = boot, mono, spent[l.ID]
		}
		m.leases[l.ID] = l // the coordinator removes those that ended
	}
	for _, r := range st.Personal {
		m.personal[r.ID] = r
	}
	for _, o := range st.Operations {
		if o.Result == "pending" {
			// The process that did this is gone. What it left on the system is a
			// question for the journal.
			endOp(&o, "error", ReasonInterrupted, now)
			cut = append(cut, o)
		}
		m.putOp(o)
	}
	return cut
}

// leaseLeft is how long a lease still counts. It follows the clock and the
// running time, whichever ends first: a clock that was set back must not make
// an exception last longer. When neither can be trusted the lease is over.
func leaseLeft(l storage.Lease, now time.Time, mono time.Duration) time.Duration {
	if now.Before(l.CreatedAt.Add(-time.Minute)) {
		return 0
	}
	return max(min(l.ExpiresAt.Sub(now), l.ExpiresAt.Sub(l.CreatedAt)-l.Spent-(mono-l.Mono)), 0)
}

const (
	spentKey  = "leases-spent"
	spentEach = time.Minute
)

// spent is how much of every exception is used up, by the running time. After a
// start of the computer that time begins at zero and the clock may be wrong, so
// this has to be written down while it is known. Nothing is noted for what lasts
// longer than an exception can.
func (m *model) spent(mono time.Duration) map[string]time.Duration {
	out := map[string]time.Duration{}
	for id, l := range m.leases {
		if l.ExpiresAt.Sub(l.CreatedAt) <= maxException*time.Minute && l.Kind != leaseKey {
			out[id] = (l.Spent + mono - l.Mono).Round(time.Second)
		}
	}
	return out
}

const keptOps = 64

func (m *model) putOp(o contracts.Operation) {
	if _, ok := m.ops[o.OperationID]; !ok {
		m.opOrder = append(m.opOrder, o.OperationID)
	}
	m.ops[o.OperationID] = o
	for i := 0; len(m.opOrder) > keptOps && i < len(m.opOrder); {
		id := m.opOrder[i]
		if m.ops[id].Result == "pending" {
			i++
			continue
		}
		delete(m.ops, id)
		delete(m.private, id)
		m.opOrder = slices.Delete(m.opOrder, i, i+1)
	}
}

// view is a finished answer to core.snapshot.
type view struct {
	snap   contracts.Snapshot
	maker  string // who made the change that waits
	owner  string // who controls the connection
	bodies map[relation][]byte
	same   []byte        // without the countdown, to notice real changes
	until  time.Duration // running time at which it changes by itself
}

// relation is what makes the answer for one person different from the others.
type relation struct {
	answers bool // can answer the change that waits
	owns    bool // controls the connection
}

func (v *view) relation(who agentapi.Caller) relation {
	return relation{v.snap.PendingConfirmation != nil && mine(v.maker, who), v.owner != "" && v.owner == nameOf(who)}
}

// of is the answer for one person.
func (v *view) of(who agentapi.Caller) []byte { return v.bodies[v.relation(who)] }

// forPerson is the state as one person may see it. A change that waits is shown
// only to those who can answer it, and the name of an account to nobody.
func (v *view) forPerson(r relation) contracts.Snapshot {
	s := v.snap
	if !r.answers {
		s.PendingConfirmation = nil
	}
	switch {
	case r.owns:
		s.ControlledBy = ptr(controlYou)
	case v.owner == byAdmin:
		s.ControlledBy = ptr(controlAdmin)
	case v.owner != "":
		s.ControlledBy = ptr(controlOther)
	}
	return s
}

func (v *view) encode() {
	v.bodies = map[relation][]byte{}
	for _, answers := range []bool{false, true} {
		for _, owns := range []bool{false, true} {
			if answers && v.snap.PendingConfirmation == nil || owns && v.owner == "" {
				continue // nobody is that
			}
			r := relation{answers, owns}
			v.bodies[r] = encodeSnapshot(v.forPerson(r))
		}
	}
	s := v.snap
	if s.PendingConfirmation != nil {
		c := *s.PendingConfirmation
		c.RemainingSeconds = 0
		s.PendingConfirmation = &c
	}
	v.same = encodeSnapshot(s)
}

const forever = time.Duration(1<<63 - 1)

func (m *model) snapshot(now time.Time, mono time.Duration) (contracts.Snapshot, time.Duration) {
	state, reason := derive(m.f, mono)
	s := contracts.Snapshot{
		SchemaVersion: contracts.SupportedSchemaVersion, Revision: m.revision, Generation: int64(m.generation),
		State: state, Desired: m.desired, ReasonCode: opt(reason),
		ActiveProfileID: opt(m.activeProfile), ActiveExitID: opt(m.activeExit),
		RequestedProfileID: opt(m.requestedProfile), RequestedExitID: opt(m.requestedExit),
		Evidence: []contracts.SnapshotEvidenceItem{}, FiltersActive: []string{},
		ExitIP:      contracts.SnapshotExitIP{Status: orElse(m.f.exitIP, ipNotConfigured)},
		PausedUntil: optStamp(m.pausedUntil),
	}
	until := forever
	if mono < m.f.looking {
		until = m.f.looking
	}
	status := func(c string) string { return m.f.proofs[c].now(mono) }
	s.Checks = contracts.SnapshotChecks{Tunnel: status(CheckTunnel), DNS: status(CheckDNS), EgressV4: status(CheckV4), EgressV6: status(CheckV6), Block: status(CheckBlock)}
	for _, c := range append(slices.Clone(checkOrder), CheckExitIP) {
		p, ok := m.f.proofs[c]
		if !ok {
			continue
		}
		it := contracts.SnapshotEvidenceItem{Check: c, Status: p.now(mono), ReasonCode: opt(p.detail)}
		if !p.wall.IsZero() {
			it.CheckedAt, it.ExpiresAt = ptr(stamp(p.wall)), ptr(stamp(p.wall.Add(p.ttl)))
		}
		if c == CheckExitIP {
			s.ExitIP.CheckedAt = it.CheckedAt
		}
		if p.fresh(mono) {
			until = min(until, p.at+p.ttl)
		}
		s.Evidence = append(s.Evidence, it)
	}
	if o, ok := m.ops[m.op]; ok {
		s.Operation = &o
	}
	if c := m.confirm; c != nil {
		left := max(c.deadline-mono, 0)
		s.PendingConfirmation = &contracts.SnapshotPendingConfirmation{ChangeID: c.id, ExpiresAt: stamp(c.wall), RemainingSeconds: int64((left + time.Second - 1) / time.Second)}
	}
	return s, until
}

// refresh rebuilds the snapshot and tells everybody when something a person
// can see is different. The caller holds mu.
func (e *Engine) refresh() {
	mono := e.mono()
	missing, lacks := e.lacking()
	e.m.f.lacks = lacks
	s, until := e.m.snapshot(e.now(), mono)
	s.Missing = missing
	if e.m.filtering && slices.Contains([]string{StateLocalFilters, StateExit, StateHome, StateDegraded}, s.State) {
		for _, c := range dns.Order {
			if e.filterOn(c) || c == dns.Personal && len(e.m.personal) > 0 && e.lib.Record(c).Enabled {
				s.FiltersActive = append(s.FiltersActive, c)
			}
		}
	}
	v := &view{snap: s, until: until, owner: e.m.owner}
	if s.PendingConfirmation != nil {
		v.maker = e.m.confirm.by
	}
	v.encode()
	old := e.view.Swap(v)
	if e.expiry != nil {
		e.expiry.Stop()
	}
	if until != forever && e.ctx.Err() == nil {
		e.expiry = time.AfterFunc(until-mono, func() { e.update(func(*model) {}) })
	}
	if old != nil && old.owner == v.owner && string(old.same) == string(v.same) {
		return
	}
	e.hub.Publish(ipc.Event{Name: "connection.state", Revision: s.Revision, Generation: s.Generation, OperationID: e.m.op, For: v.of, Snapshot: true, Terminal: true})
	e.tell(nil, "connection.state", s)
}

func encodeSnapshot(s contracts.Snapshot) []byte {
	b, _ := json.Marshal(s) // plain data, cannot fail
	return ipc.SnapshotBody(b)
}

// current returns a snapshot that is true at this moment.
func (e *Engine) current() *view {
	v := e.view.Load()
	if v.snap.PendingConfirmation == nil && e.mono() < v.until {
		return v
	}
	e.update(func(*model) {})
	return e.view.Load()
}

// update changes the model and publishes the result as one step.
func (e *Engine) update(f func(m *model)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(&e.m)
	e.refresh()
}

// personal makes the data of an event for one account, or nil when the event is
// not for that account.
type personal func(uid string) any

// only is an event for some of the people. The modules hear it as well: they
// are part of the service and belong to nobody.
type only struct {
	to   func(agentapi.Caller) bool
	data any
}

// tellOp says how far an operation is. A connection belongs to the computer, so
// everybody hears of it. A measurement that one account asked for is nobody
// else's business. The caller holds mu.
func (e *Engine) tellOp(from *feed, o contracts.Operation) {
	uid, private := e.m.private[o.OperationID]
	if !private {
		e.publish(from, "operation.progress", o)
		return
	}
	e.publish(from, "operation.progress", only{func(who agentapi.Caller) bool { return who.UID == uid }, o})
}

// others reports whether an operation is private and belongs to somebody else.
// The caller holds mu.
func (m *model) others(id string, who agentapi.Caller) bool {
	uid, private := m.private[id]
	return private && uid != who.UID
}

// publish sends an event. The caller holds mu, which keeps events in order.
// from is the module that sent it, which does not need to hear it again.
func (e *Engine) publish(from *feed, name string, data any) {
	ev, ok := e.reg.Events[name]
	if !ok {
		return
	}
	if own, ok := data.(personal); ok {
		e.hub.Publish(ipc.Event{Name: name, Revision: e.m.revision, Generation: int64(e.m.generation), Terminal: ev.Terminal, For: func(who agentapi.Caller) []byte {
			d := own(who.UID)
			if d == nil {
				return nil
			}
			b, _ := json.Marshal(d)
			return b
		}})
		e.tell(from, name, nil) // that it happened; a module is nobody's account
		return
	}
	var to func(agentapi.Caller) bool
	if some, ok := data.(only); ok {
		to, data = some.to, some.data
	}
	if data == nil {
		data = struct{}{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	op := ""
	if o, ok := data.(contracts.Operation); ok {
		op = o.OperationID
	}
	out := ipc.Event{Name: name, Revision: e.m.revision, Generation: int64(e.m.generation), OperationID: op, Data: b, Terminal: ev.Terminal, Latest: name == "metrics.tick"}
	if to != nil {
		out.For = func(who agentapi.Caller) []byte {
			if to(who) {
				return b
			}
			return nil
		}
	}
	e.hub.Publish(out)
	e.tell(from, name, data)
}
