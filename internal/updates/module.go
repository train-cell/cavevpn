// Package updates looks for new versions and installs them when the person
// wants that.
//
// Trust comes from one Ed25519 key that is part of the build. The server, the
// network and the files on this disk are not trusted. A build without the key
// has no updates at all.
//
// A new version is unpacked next to the old one, tried, and taken into use by
// moving a link. It then has to prove itself. If it does not, or if anything
// stops in the middle, the old version is still there and goes on.
package updates

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// Set for a release with
//
//	-ldflags "-X github.com/train-cell/cavevpn/internal/updates.PublicKey=..."
//
// They stay empty until the project has a signing key.
var (
	PublicKey string // base64 of the 32 bytes
	Source    string // https address of the folder with the manifests
)

var channels = []string{"app", "service", "atlas", "filters"}

// ManifestFormat is the import format of a manifest file the person picked.
const ManifestFormat = "update-manifest"

// Options describe this installation.
type Options struct {
	Parts map[string]Part
	// PublicKey and Source default to the values of the build.
	PublicKey, Source string

	allowed func(netip.Addr) bool // for tests with a server on this computer
	client  *http.Client
	step    func(string)
}

// Module answers updates.*.
type Module struct {
	options Options
	key     ed25519.PublicKey
	client  *http.Client
	host    agentapi.Host
	cancel  context.CancelFunc
	ctx     context.Context
	work    sync.WaitGroup
	kick    chan struct{}
	// turn is held by the one job that may run.
	turn chan struct{}

	mu       sync.Mutex
	notes    *notes
	versions map[string]string // what is in use, after an install without a restart
	busy     map[string]string // state of a running job
	offers   map[string]*Manifest
	signed   map[string]*bool
}

var (
	_ agentapi.Module   = (*Module)(nil)
	_ agentapi.Observer = (*Module)(nil)
)

// New prepares the module. It neither reads nor calls anything before Start.
func New(o Options) *Module {
	if o.PublicKey == "" {
		o.PublicKey = PublicKey
	}
	if o.Source == "" {
		o.Source = Source
	}
	m := &Module{
		options: o, client: o.client, kick: make(chan struct{}, 1), turn: make(chan struct{}, 1),
		versions: map[string]string{}, busy: map[string]string{}, offers: map[string]*Manifest{},
		signed: map[string]*bool{},
	}
	if key, err := base64.StdEncoding.DecodeString(o.PublicKey); err == nil && len(key) == ed25519.PublicKeySize {
		m.key = key
	}
	if m.client == nil {
		allowed := o.allowed
		if allowed == nil {
			allowed = public
		}
		m.client = newClient(allowed)
	}
	return m
}

// step marks a place where tests stop the program.
func (m *Module) step(name string) {
	if m.options.step != nil {
		m.options.step(name)
	}
}

// Name implements agentapi.Module.
func (m *Module) Name() string { return "updates" }

// Start implements agentapi.Module. It judges a version on trial and watches
// for new ones if the person asked for that.
func (m *Module) Start(ctx context.Context, host agentapi.Host) error {
	m.host = host
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.mu.Lock()
	m.notes = readNotes(host.DataDir())
	for _, channel := range channels {
		part, r := m.options.Parts[channel], m.notes.part(channel)
		m.versions[channel] = part.Version
		if r.Manifest != nil {
			// The disk is not trusted either, and time has passed.
			if m.accept(channel, r.Manifest) != "" {
				r.Manifest = nil
			}
		}
		if part.Root != "" && r.Trial == nil {
			waiting := ""
			if offer := m.offers[channel]; offer != nil {
				waiting = offer.Version
			}
			part.tidy(part.used(), r.Previous, waiting)
		}
	}
	m.mu.Unlock()
	for _, channel := range channels {
		m.judge(channel)
	}
	m.work.Go(m.watch)
	return nil
}

// Stop implements agentapi.Module.
func (m *Module) Stop() error {
	if m.cancel != nil {
		m.cancel()
		m.work.Wait()
	}
	return nil
}

// judge ends the trial of a version that runs in this process.
func (m *Module) judge(channel string) {
	part := m.options.Parts[channel]
	m.mu.Lock()
	r := m.notes.part(channel)
	waiting := r.Trial != nil && part.Root != "" && part.used() == r.Trial.To
	if waiting && part.Version != r.Trial.To {
		// The link says new and the program says old. Judging the old one
		// would prove nothing about the new one.
		goBack(m.notes, r, part, Interrupted) //nolint:errcheck // the old version runs either way
		waiting = false
	} else if r.Trial != nil && !waiting {
		r.Trial, r.Reason = nil, Interrupted
		m.notes.save() //nolint:errcheck // written again with the next change
	}
	m.mu.Unlock()
	if !waiting {
		return
	}
	m.work.Go(func() {
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
		defer cancel()
		// Everything around this module is still starting. A version is good
		// once it has been fine for a while, not at its first breath.
		fine := 0
		for fine < 5 {
			select {
			case <-ctx.Done():
				if m.ctx.Err() != nil {
					return // The agent stops. That is not the version's fault.
				}
				m.mu.Lock()
				back := goBack(m.notes, r, part, HealthFailed)
				m.mu.Unlock()
				if back == nil && part.Activate != nil {
					part.Activate(m.ctx) //nolint:errcheck // the old version is in place either way
				}
				m.publish(channel)
				return
			case <-time.After(2 * time.Second):
			}
			if part.Healthy == nil || part.Healthy(ctx) == nil {
				fine++
			} else {
				fine = 0
			}
		}
		m.commit(channel, part)
		m.publish(channel)
	})
}

// Observe implements agentapi.Observer.
func (m *Module) Observe(event string, _ any) {
	if event == "preferences.changed" {
		select {
		case m.kick <- struct{}{}:
		default:
		}
	}
}

// ObserveProbe implements agentapi.Observer.
func (m *Module) ObserveProbe(agentapi.Probe) {}

// watch checks once a day while the person wants that. It downloads nothing
// but manifests and installs nothing.
func (m *Module) watch() {
	for {
		var due <-chan time.Time
		if m.blocked("") == "" {
			// Not right after the start, and not at the same time everywhere.
			pause := 15*time.Minute + rand.N(30*time.Minute)
			if last, ok := m.lastCheck(); ok {
				pause = max(pause, 24*time.Hour-m.host.Now().Sub(last)+rand.N(2*time.Hour))
			}
			due = time.After(min(pause, 26*time.Hour))
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.kick:
		case <-due:
			for _, channel := range channels {
				if m.blocked(channel) == "" {
					m.check(m.ctx, channel)
				}
			}
		}
	}
}

func (m *Module) lastCheck() (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var last time.Time
	for _, r := range m.notes.parts {
		if t, err := time.Parse(time.RFC3339, r.Checked); err == nil && t.After(last) {
			last = t
		}
	}
	return last, !last.IsZero()
}

// blocked says why nothing may be asked of the source, for a channel or in
// general.
func (m *Module) blocked(channel string) string {
	switch {
	case m.key == nil || m.options.Source == "":
		return KeyMissing
	case channel != "" && m.options.Parts[channel].Root == "":
		return NotManagedHere
	case channel != "" && !released(m.options.Parts[channel].Version):
		return VersionUnknown
	case !m.host.Preferences().UpdateChecks:
		return ConsentRequired
	}
	return ""
}

// accept judges a manifest and offers its version. The caller holds the lock.
func (m *Module) accept(channel string, file []byte) string {
	r := m.notes.part(channel)
	delete(m.offers, channel)
	manifest, reason := open(file, m.key)
	if manifest != nil {
		reason = manifest.fits(channel, m.versions[channel], r.Highest, contracts.SupportedSchemaVersion, m.host.Now())
	}
	good := manifest != nil
	m.signed[channel] = nil
	if good || reason == BadSignature {
		m.signed[channel] = &good
	}
	if reason != "" {
		return reason
	}
	r.Highest, r.Manifest = manifest.Version, nil
	if manifest.Version != m.versions[channel] && manifest.Version != r.Failed {
		r.Manifest = file
		m.offers[channel] = manifest
	}
	return ""
}

// check asks the source for the newest manifest of one channel.
func (m *Module) check(ctx context.Context, channel string) {
	if !m.begin(ctx, channel, "checking") {
		return
	}
	defer m.end(channel)
	file, err := m.fetchManifest(ctx, channel)
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.notes.part(channel)
	before := *r
	if err != nil {
		r.Reason = Unreachable
	} else {
		reason := m.accept(channel, file)
		if reason == "" && r.Failed != "" && r.Failed == r.Highest {
			reason = before.Reason
		}
		r.Reason, r.Checked = reason, stamp(m.host.Now())
	}
	m.notes.save() //nolint:errcheck // a lost note costs one more check
}

// prepare downloads and tries a version without using it. It gets the manifest
// that was checked, because the offer can change while this runs.
func (m *Module) prepare(ctx context.Context, channel string, manifest *Manifest, progress func(string)) string {
	reason := m.stage(ctx, m.options.Parts[channel], manifest, progress)
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.notes.part(channel)
	r.Reason = reason
	if reason == Unsafe || reason == CheckFailed {
		// The same file would fail the same way tomorrow. A damaged download
		// may arrive whole the next time.
		r.Failed = manifest.Version
		if m.withdraw(channel, manifest) {
			r.Manifest = nil
		}
	}
	m.notes.save() //nolint:errcheck // a lost note costs one more check
	return reason
}

// withdraw ends an offer, unless another one has taken its place. The caller
// holds the lock.
func (m *Module) withdraw(channel string, offer *Manifest) bool {
	if m.offers[channel] != offer {
		return false
	}
	delete(m.offers, channel)
	return true
}

func (m *Module) begin(ctx context.Context, channel, state string) bool {
	select {
	case m.turn <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	m.mu.Lock()
	m.busy[channel] = state
	m.mu.Unlock()
	m.publish(channel)
	return true
}

func (m *Module) end(channel string) {
	m.mu.Lock()
	delete(m.busy, channel)
	m.mu.Unlock()
	<-m.turn
	m.publish(channel)
}

func (m *Module) publish(channel string) { m.host.Publish("updates.changed", m.status(channel)) }

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func text(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Statuses describes every channel, for service.status.
func (m *Module) Statuses() []contracts.UpdateStatus {
	out := make([]contracts.UpdateStatus, 0, len(channels))
	for _, c := range channels {
		out = append(out, m.status(c))
	}
	return out
}

func (m *Module) status(channel string) contracts.UpdateStatus {
	part, blocked := m.options.Parts[channel], m.blocked(channel)
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.notes.part(channel)
	out := contracts.UpdateStatus{
		Channel: channel, CurrentVersion: m.versions[channel], State: "idle",
		SignatureOk: m.signed[channel], ReasonCode: text(r.Reason), SourceURL: text(m.options.Source),
		LastCheckedAt: text(r.Checked), RequiresDisconnect: part.Interrupts,
	}
	if out.CurrentVersion == "" {
		out.CurrentVersion = "unknown"
	}
	offer := m.offers[channel]
	if offer != nil {
		out.AvailableVersion = &offer.Version
	}
	switch busy := m.busy[channel]; {
	case r.Trial != nil:
		out.State = "installing"
	case busy != "":
		out.State = busy
	case blocked != "":
		out.State, out.ReasonCode = "disabled", &blocked
	case offer != nil && part.ready(offer):
		out.State = "ready"
	case offer != nil:
		out.State = "available"
	case r.Reason == HealthFailed || r.Reason == Interrupted:
		out.State = "rolled-back"
	case r.Reason != "" && r.Reason != Unreachable:
		out.State = "rejected"
	}
	return out
}

// Handlers implements agentapi.Module.
func (m *Module) Handlers() map[string]agentapi.Handler {
	return map[string]agentapi.Handler{
		"updates.check":   m.handleCheck,
		"updates.verify":  m.handleVerify,
		"updates.install": m.handleInstall,
	}
}

// soon runs a job in the background and answers with its result if it is
// quick. Otherwise the answer shows it running and an event brings the end.
func (m *Module) soon(channel string, job func()) contracts.UpdateStatus {
	done := make(chan struct{})
	m.work.Go(func() {
		defer close(done)
		job()
	})
	select {
	case <-done:
	case <-time.After(1200 * time.Millisecond):
	case <-m.ctx.Done():
	}
	return m.status(channel)
}

func (m *Module) running(channel string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.busy[channel] != ""
}

func (m *Module) handleCheck(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q contracts.UpdatesCheckRequest
	if json.Unmarshal(c.Payload, &q) != nil || !isChannel(q.Channel) {
		return nil, agentapi.Fail("INVALID_REQUEST")
	}
	if m.blocked(q.Channel) != "" || m.running(q.Channel) {
		return m.status(q.Channel), nil
	}
	return m.soon(q.Channel, func() { m.check(m.ctx, q.Channel) }), nil
}

func (m *Module) handleVerify(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q contracts.UpdatesVerifyRequest
	if json.Unmarshal(c.Payload, &q) != nil || !isChannel(q.Channel) {
		return nil, agentapi.Fail("INVALID_REQUEST")
	}
	if q.PackageHandle != nil && *q.PackageHandle != "" {
		// A file the person picked. Checking it needs no network and so no
		// consent for one.
		if m.key == nil {
			return nil, rejected(KeyMissing)
		}
		file, fail := m.host.Draft(*q.PackageHandle, ManifestFormat, true)
		if fail != nil {
			return nil, fail
		}
		m.mu.Lock()
		reason := m.accept(q.Channel, file)
		m.notes.part(q.Channel).Reason = reason
		m.notes.save() //nolint:errcheck // a lost note costs one more check
		m.mu.Unlock()
		if reason != "" {
			return nil, rejected(reason)
		}
		return m.status(q.Channel), nil
	}
	if reason := m.blocked(q.Channel); reason != "" {
		return nil, rejected(reason)
	}
	if s := m.status(q.Channel); s.State != "available" {
		return s, nil
	}
	return m.soon(q.Channel, func() {
		if m.begin(m.ctx, q.Channel, "verifying") {
			defer m.end(q.Channel)
			if offer, reason := m.offer(q.Channel); reason != "" {
				m.mu.Lock()
				m.notes.part(q.Channel).Reason = reason
				m.mu.Unlock()
			} else if offer != nil {
				m.prepare(m.ctx, q.Channel, offer, func(string) {})
			}
		}
	}), nil
}

func (m *Module) handleInstall(_ context.Context, c agentapi.Call) (any, *agentapi.Error) {
	var q contracts.UpdatesInstallRequest
	if json.Unmarshal(c.Payload, &q) != nil || !isChannel(q.Channel) {
		return nil, agentapi.Fail("INVALID_REQUEST")
	}
	if reason := m.blocked(q.Channel); reason != "" {
		return nil, rejected(reason)
	}
	part := m.options.Parts[q.Channel]
	m.mu.Lock()
	offer, trying := m.offers[q.Channel], m.notes.part(q.Channel).Trial != nil
	m.mu.Unlock()
	switch {
	case trying:
		return nil, agentapi.Fail("BUSY")
	case offer == nil || offer.Version != q.Version:
		// Only what was offered and checked, never a version by name.
		return nil, agentapi.Fail("NOT_FOUND")
	case part.used() != m.version(q.Channel):
		// Without the running version in its folder there is no way back.
		return nil, rejected(NotManagedHere)
	case m.interrupts(part, q.AllowDisconnect):
		return nil, waitForPerson()
	}
	op, fail := m.host.RunOperation("update-install", func(ctx context.Context, stage func(string)) *agentapi.Error {
		return m.install(ctx, q.Channel, q.Version, q.AllowDisconnect, stage)
	})
	if fail != nil {
		return nil, fail
	}
	return contracts.UpdatesInstallResponse{OperationID: op.OperationID, Operation: op}, nil
}

func (m *Module) version(channel string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versions[channel]
}

// interrupts is true when installing would end a connection nobody agreed to
// end.
func (m *Module) interrupts(part Part, agreed bool) bool {
	return part.Interrupts && !agreed && m.host.Snapshot().State != "OFF"
}

func (m *Module) install(ctx context.Context, channel, version string, agreed bool, stage func(string)) *agentapi.Error {
	part := m.options.Parts[channel]
	part.Version = m.version(channel)
	if !m.begin(ctx, channel, "installing") {
		return agentapi.Fail("INTERNAL")
	}
	defer m.end(channel)
	offer, reason := m.offer(channel)
	if reason != "" {
		return rejected(reason)
	}
	if offer == nil || offer.Version != version {
		return agentapi.Fail("NOT_FOUND")
	}
	m.step("chosen")
	if reason := m.prepare(ctx, channel, offer, stage); reason != "" {
		return rejected(reason)
	}
	// A download takes time, and the person may have connected meanwhile.
	if m.interrupts(part, agreed) {
		return waitForPerson()
	}
	stage("COMMITTING")
	reason = m.activate(ctx, channel, part, offer.Version)
	m.mu.Lock()
	m.withdraw(channel, offer)
	m.mu.Unlock()
	if reason != "" {
		return rejected(reason)
	}
	return nil
}

// offer returns what is on offer, checked again: it may have expired while it
// waited. Without an offer it returns nil and no reason.
func (m *Module) offer(channel string) (*Manifest, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	offer := m.offers[channel]
	if offer == nil {
		return nil, ""
	}
	return offer, offer.fits(channel, m.versions[channel], m.notes.part(channel).Highest,
		contracts.SupportedSchemaVersion, m.host.Now())
}

func isChannel(name string) bool {
	for _, c := range channels {
		if c == name {
			return true
		}
	}
	return false
}

func rejected(reason string) *agentapi.Error {
	if reason == NoSpace {
		return agentapi.Fail("STORAGE_FULL")
	}
	return &agentapi.Error{
		Code: "UPDATE_REJECTED", Params: map[string]any{"reason": reason}, Retryable: reason == Unreachable,
	}
}

func waitForPerson() *agentapi.Error {
	return &agentapi.Error{
		Code: "BUSY", Params: map[string]any{"reason": Active}, Retryable: true, NextAction: "choose-time",
	}
}
