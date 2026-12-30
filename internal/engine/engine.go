// Package engine owns the state of the connection. One goroutine, the
// coordinator, makes every change to the system. Everything else reads a
// snapshot or hands the coordinator a request.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	mrand "math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/advice"
	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/dns/relay"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/exits"
	"github.com/train-cell/cavevpn/internal/filters"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/ipc/schema"
	"github.com/train-cell/cavevpn/internal/journal"
	"github.com/train-cell/cavevpn/internal/pathsize"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/resolver"
	"github.com/train-cell/cavevpn/internal/speed"
	"github.com/train-cell/cavevpn/internal/storage"
)

// Resolver is the DNS of this computer. resolver.Service implements it.
type Resolver interface {
	Start(ctx context.Context, p resolver.Provider, fresh bool) error
	SetRules(ctx context.Context, lists map[string]*dns.Index, ex []dns.Exception) error
	Check(ctx context.Context) error
	CheckFilter(ctx context.Context) error
	Totals(ctx context.Context) (relay.Totals, bool)
	Reserve() ([]netip.AddrPort, error)
	Running() bool
	Program() resolver.Program
	Changed() <-chan struct{}
	Stop()
}

// Options are the parts the engine works with. Everything that touches the
// system or the network is in here, so a test can stand in for it and the
// engine itself has no switch for tests.
type Options struct {
	Adapter  platform.Adapter
	Secrets  agentapi.SecretStore
	Resolver Resolver
	Lists    fs.FS  // the lists that ship with the program
	Dir      string // private to the service, 0700
	MaxPages int    // limit for the database in pages of 4 KiB, 0 for none
	Version  string
	Platform string // as in capabilities, e.g. linux-x64
	Boot     string // identifies this start of the computer
	Mono     func() time.Duration
	Users    []string // recorded at installation
	// SignedIn reports whether an account has a session on this computer, in front
	// or not. known is false when the system does not say.
	SignedIn func(ctx context.Context, uid string) (in, known bool)
	Managed  *contracts.Profile // of the administrator, nil without one
	Modules  []agentapi.Module
	Tunnels  agentapi.TunnelSource // nil without the gateway module
	Updates  func() []contracts.UpdateStatus

	// Download gets a filter list. Address asks the service the person chose
	// for the public address, and finds it through the name servers of the
	// connection. Lookup finds an exit given by name, through these
	// name servers if there are any, and otherwise through the system. Probe asks a
	// name server inside the tunnel something it has to look up. Handshake
	// times one WireGuard handshake without a tunnel. Complete asks a model on
	// this computer, if the person set one.
	Download  func(ctx context.Context, s filters.Source, etag string, now time.Time) (*filters.List, error)
	Address   func(ctx context.Context, url string, v4 bool, names []netip.Addr) (netip.Addr, error)
	Lookup    func(ctx context.Context, host string, names []netip.Addr) ([]netip.Addr, error)
	Probe     func(ctx context.Context, server netip.Addr) error
	Handshake func(ctx context.Context, s exits.Spec, at netip.AddrPort) (time.Duration, error)
	Complete  func(ctx context.Context, url, model string, question []advice.Message) (string, error)
	// Speed measures the line with the server a person chose.
	Speed func(ctx context.Context, s speed.Server, report func(speed.Progress)) (speed.Numbers, error)
	// PathSize asks an address inside the tunnel how large a packet may be. own are
	// the addresses of this computer in that tunnel.
	PathSize func(ctx context.Context, at netip.Addr, own []netip.Prefix) (pathsize.Result, error)
	// SpeedArchive is where results are kept while history is on. It is made after
	// the engine, so this asks for it.
	SpeedArchive func() SpeedArchive
}

// Engine is the running agent without its socket.
type Engine struct {
	o       Options
	reg     *schema.Registry
	db      *storage.Agent                  // nil when the file is damaged
	record  atomic.Pointer[journal.Journal] // nil when the file is damaged; a recovery starts a new one
	lib     *filters.Library
	hub     *ipc.Hub
	hashKey []byte
	unread  string // reason code, when the database cannot be used
	started time.Time
	users   map[string]bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	readers   map[string]reader
	mutations map[string]mutation
	modules   map[string]*feed // by command
	feeds     []*feed

	// writeMu lets one accepted change happen at a time.
	writeMu sync.Mutex
	// copies lets one copy of the database be made or removed at a time.
	copies  sync.Mutex
	erasing atomic.Bool // eraseCopies is about to begin
	calls   calls
	drafts  drafts
	models  modelUses

	abilities abilities

	// mu guards the model and decides the order of events. Nothing under it
	// waits for a disk, the system or the network.
	mu     sync.Mutex
	m      model
	view   atomic.Pointer[view]
	expiry *time.Timer

	jobs jobs
	co   coordinator

	speed speedTests
	flow  flow
	size  sizeCheck
}

// Open reads what is stored. It changes nothing on the system.
func Open(o Options) (*Engine, error) {
	reg, err := schema.Load()
	if err != nil {
		return nil, err
	}
	e := &Engine{o: o, reg: reg, hub: ipc.NewHub(), started: time.Now(), users: map[string]bool{}, modules: map[string]*feed{}}
	for _, u := range o.Users {
		e.users[u] = true
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.calls.init()
	e.jobs.init()
	e.co.init(e)

	switch jn, err := journal.Open(filepath.Join(o.Dir, JournalFile), journal.Options{}); {
	case err == nil:
		e.record.Store(jn)
	case errors.Is(err, journal.ErrCorrupt): // it goes on without one, and says so
	default:
		return nil, err
	}
	if err := e.load(); err != nil {
		return nil, errors.Join(err, e.closeFiles())
	}
	e.register()
	if err := e.Add(o.Modules...); err != nil {
		return nil, errors.Join(err, e.closeFiles())
	}
	e.mu.Lock()
	e.m.f.phase = phaseRecovering
	e.refresh()
	e.mu.Unlock()
	return e, nil
}

// Files in Options.Dir.
const (
	JournalFile  = rescue.JournalFile
	DatabaseFile = "agent.db"
	BackupFile   = "agent.db.backup"
)

// load fills the model. A damaged database is left where it is, and the agent
// goes on without it: a person still has to be able to get the network back.
func (e *Engine) load() error {
	db, err := storage.OpenAgent(filepath.Join(e.o.Dir, DatabaseFile), storage.AgentOptions{MaxPages: e.o.MaxPages})
	var st storage.AgentState
	if err == nil {
		st, err = db.Load(e.ctx)
	}
	switch {
	case err == nil:
		e.db = db
	case errors.Is(err, storage.ErrCorruptDB), errors.Is(err, storage.ErrNewerSchema), errors.Is(err, storage.ErrMigration):
		if db != nil {
			db.Close()
		}
		e.unread = ReasonDatabase
		if errors.Is(err, storage.ErrMigration) {
			e.unread = ReasonDatabaseOld
		}
	default:
		return err
	}
	if e.db != nil && st.InstallationID == "" {
		st.InstallationID, st.HashKey = randomID("in"), randomKey()
		if err := e.db.Update(e.ctx, func(tx *storage.Tx) error {
			tx.CreateInstallation(st.InstallationID, st.HashKey, time.Now())
			return nil
		}); err != nil {
			return err
		}
	}
	if len(st.HashKey) == 0 {
		st.HashKey = randomKey()
	}
	if e.o.Managed != nil {
		st.Profiles = append(st.Profiles, storage.Profile{Profile: *e.o.Managed}) // the first of the list, and never stored
	}
	e.hashKey = st.HashKey
	recs := map[string]filters.Record{}
	for c, raw := range st.Filters {
		var r filters.Record
		if json.Unmarshal(raw, &r) == nil {
			recs[c] = r
		}
	}
	dir := filepath.Join(e.o.Dir, "lists")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if e.lib, err = filters.Open(dir, e.o.Lists, recs); err != nil {
		return err
	}
	if len(recs) == 0 && e.db != nil {
		// Which categories are on when somebody first turns filters on.
		first := e.lib.Defaults()
		if err := e.db.Update(e.ctx, func(tx *storage.Tx) error {
			for c, r := range first {
				tx.PutFilter(c, r)
			}
			return nil
		}); err != nil {
			return err
		}
		for c, r := range first {
			e.lib.SetRecord(c, r)
		}
	}
	cut := e.m.load(st, e.mono(), e.now(), e.o.Boot)
	if e.db == nil {
		e.m.storage = "read-only"
	} else {
		e.cutOff(cut)
	}
	return nil
}

// Start runs the modules and the coordinator, which first finds out what an
// earlier run left behind.
func (e *Engine) Start() error {
	for _, f := range e.feeds {
		if err := f.start(e); err != nil {
			return err
		}
	}
	e.bg(e.run)
	return nil
}

// Close stops the agent and leaves the system as it is: a strict guard has to
// outlive the process, and the next start continues from the journal.
func (e *Engine) Close() error {
	e.cancel()
	e.wg.Wait()
	for _, f := range slices.Backward(e.feeds) {
		f.stop()
	}
	e.mu.Lock()
	if e.expiry != nil {
		e.expiry.Stop()
	}
	e.mu.Unlock()
	e.o.Resolver.Stop()
	return e.closeFiles()
}

func (e *Engine) closeFiles() error {
	var errs []error
	if e.jn() != nil {
		errs = append(errs, e.jn().Close())
	}
	if e.db != nil {
		errs = append(errs, e.db.Close())
	}
	return errors.Join(errs...)
}

// Hub is what a server needs to deliver events.
func (e *Engine) Hub() *ipc.Hub { return e.hub }

func (e *Engine) jn() *journal.Journal { return e.record.Load() }

func (e *Engine) now() time.Time      { return time.Now() }
func (e *Engine) mono() time.Duration { return e.o.Mono() }

// bg runs work that must be over before Close returns.
func (e *Engine) bg(f func()) {
	e.wg.Add(1)
	go func() { defer e.wg.Done(); defer crash.Report(); f() }()
}

func randomKey() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}

func randomID(prefix string) string { return prefix + "-" + hex.EncodeToString(randomKey()[:9]) }

// jitter spreads retries, so that not everybody comes back at the same time.
func jitter() float64 { return mrand.Float64() }

func ptr[T any](v T) *T { return &v }

// opt is nil for an empty string, which JSON shows as null.
func opt(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func val(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func orElse(s, other string) string {
	if s == "" {
		return other
	}
	return s
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func optStamp(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	return ptr(stamp(t))
}

func refuse(code string) *agentapi.Error { return agentapi.Fail(code) }

func refuseWith(code string, params map[string]any) *agentapi.Error {
	return &agentapi.Error{Code: code, Params: params}
}

func because(code, reason string) *agentapi.Error {
	return refuseWith(code, map[string]any{"reason": reason})
}
