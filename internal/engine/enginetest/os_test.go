// Package enginetest drives the agent through its real channel on top of a
// pretend operating system. Everything is in test files, so nothing of it can
// end up in the program.
package enginetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

// guard is the pretend firewall.
type guard struct {
	Strict, Hold bool
	Tunnel       string // the only way out, empty when there is none
	Filters      bool   // only stray name lookups are stopped
	Generation   uint64
	LAN          []platform.LANAllow
}

// computer is what survives when the agent dies. With a path it is a file, so
// it also survives a killed process.
type computer struct {
	Guard   *guard
	Boot    bool   // the guard comes back after a restart
	Tunnel  string // address of the other end, empty when there is no interface
	Route   bool
	DNS     []string
	Around  []string        // local addresses that are routed around the tunnel
	Foreign map[string]bool // resources another program put in place of ours
	Edited  map[string]bool // ours, and another program changed something in them
}

// fakeOS implements platform.Adapter. It enforces the order an adapter relies
// on, and it writes down what applications could do at every moment.
type fakeOS struct {
	path string

	mu     sync.Mutex
	c      computer
	flow   []string // what applications could reach, one entry per change
	calls  []string
	plans  map[string]platform.Plan // last plan by step
	dead   map[string]bool          // endpoints that do not answer
	broken map[string]platform.Finding
	caps   map[string]contracts.CapabilitiesItemsItem
	events chan platform.Event
	net    platform.NetworkInfo
	newest uint64
	rx, tx uint64 // bytes through the tunnel
	stuck  bool   // the counters cannot be read
	deaf   bool   // finishes what it began, even when it was asked to stop
	told   func(question string, v verdict)
	opens  func() // runs at the moment applications get a way out

	// before runs ahead of a step. It may wait, fail or end the process.
	before func(ctx context.Context, step string) error
}

func newOS(path string) *fakeOS {
	o := &fakeOS{path: path, c: computer{Foreign: map[string]bool{}, Edited: map[string]bool{}}, plans: map[string]platform.Plan{}, dead: map[string]bool{}, broken: map[string]platform.Finding{},
		events: make(chan platform.Event, 64), net: platform.NetworkInfo{ID: "net-home", Label: "Home", Kind: "wifi", CaptivePortal: new(bool)}, caps: map[string]contracts.CapabilitiesItemsItem{}}
	for _, n := range []string{"wireguard", "dns", "strict-killswitch", "hold-until-verified", "local-filters"} {
		o.caps[n] = contracts.CapabilitiesItemsItem{Name: n, Supported: true, Configured: true}
	}
	if b, err := os.ReadFile(path); path != "" && err == nil {
		if err := json.Unmarshal(b, &o.c); err != nil {
			panic(err)
		}
	}
	o.flow = []string{o.apps()}
	return o
}

// apps says what an application can reach now.
func (o *fakeOS) apps() string {
	g := o.c.Guard
	switch {
	case g == nil || g.Filters:
		if o.c.Route && o.c.Tunnel != "" {
			return "unguarded tunnel"
		}
		return "open"
	case o.dead[g.Tunnel] || g.Hold || g.Tunnel == "" || o.c.Tunnel != g.Tunnel || !o.c.Route:
		return "closed"
	}
	return "tunnel " + g.Tunnel
}

// changed saves the computer. The caller holds mu.
func (o *fakeOS) changed() {
	now := o.apps()
	news := o.flow[len(o.flow)-1] != now
	if news {
		o.flow = append(o.flow, now)
		if o.opens != nil && now != "closed" {
			o.opens()
		}
	}
	if o.path == "" {
		return
	}
	if news {
		appendTo(o.path+".flow", now)
	}
	b, _ := json.Marshal(o.c)
	if err := os.WriteFile(o.path+".new", b, 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(o.path+".new", o.path); err != nil {
		panic(err)
	}
}

func appendTo(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.WriteString(line + "\n")
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		panic(err)
	}
}

func (o *fakeOS) step(ctx context.Context, name string) error {
	o.mu.Lock()
	o.calls = append(o.calls, name)
	if o.path != "" {
		appendTo(o.path+".calls", name)
	}
	f, deaf := o.before, o.deaf
	o.mu.Unlock()
	if f != nil {
		if err := f(ctx, name); err != nil {
			return err
		}
	}
	if deaf {
		return nil
	}
	return ctx.Err()
}

func (o *fakeOS) set(f func(o *fakeOS)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f(o)
	o.changed()
}

func (o *fakeOS) hook(f func(ctx context.Context, step string) error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.before = f
}

func (o *fakeOS) flows() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.flow)
}

func (o *fakeOS) now() string { f := o.flows(); return f[len(f)-1] }

func (o *fakeOS) count(step string) (n int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, c := range o.calls {
		if c == step {
			n++
		}
	}
	return n
}

func (o *fakeOS) emit(k platform.EventKind) {
	o.mu.Lock()
	ev := platform.Event{Kind: k, Network: o.net, At: time.Now()}
	o.mu.Unlock()
	o.events <- ev
}

func (o *fakeOS) move(n platform.NetworkInfo) {
	o.set(func(o *fakeOS) { o.net = n })
	o.emit(platform.EventNetworkChanged)
}

func (o *fakeOS) Capabilities(ctx context.Context) contracts.Capabilities {
	o.mu.Lock()
	f := o.before
	o.mu.Unlock()
	if f != nil { // a question and no step, so it is not counted among them
		_ = f(ctx, "Capabilities")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	c := contracts.Capabilities{SchemaVersion: 1, Platform: "linux-x64", Items: []contracts.CapabilitiesItemsItem{}}
	for _, n := range slices.Sorted(maps.Keys(o.caps)) {
		c.Items = append(c.Items, o.caps[n])
	}
	return c
}

var kinds = map[string]string{"guard": "firewall", "boot": "file", "tunnel": "interface", "route": "route", "dns": "dns"}

func (o *fakeOS) there(id string) bool {
	switch id {
	case "guard":
		return o.c.Guard != nil
	case "boot":
		return o.c.Boot
	case "tunnel":
		return o.c.Tunnel != ""
	case "route":
		return o.c.Route
	}
	return len(o.c.DNS) > 0
}

func (o *fakeOS) Inspect(ctx context.Context, rs []platform.Resource) ([]platform.ResourceState, error) {
	if err := o.step(ctx, "Inspect"); err != nil {
		return nil, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	known := map[string]bool{}
	out := []platform.ResourceState{}
	for _, r := range rs {
		known[r.ID] = true
		out = append(out, platform.ResourceState{Resource: r, State: o.stateOf(r.ID)})
	}
	for _, id := range slices.Sorted(maps.Keys(kinds)) {
		if !known[id] && o.there(id) {
			out = append(out, platform.ResourceState{Resource: platform.Resource{ID: id, Kind: kinds[id]}, State: o.stateOf(id)})
		}
	}
	return out, nil
}

func (o *fakeOS) stateOf(id string) string {
	switch {
	case o.c.Foreign[id], o.c.Edited[id]:
		return "changed-by-other"
	case o.there(id):
		return "owned"
	}
	return "missing"
}

// put makes one change the way an adapter has to: write it down, do it, check
// it, write that down.
func (o *fakeOS) put(ctx context.Context, step, id string, rec platform.Recorder, do func()) error {
	r := platform.Resource{ID: id, Kind: kinds[id]}
	if err := rec.Intend(r); err != nil {
		return &agentapi.Error{Code: "STORAGE_FULL", Cause: err}
	}
	for _, at := range []string{":intended", ":applied"} {
		if err := o.step(ctx, step+"/"+id+at); err != nil {
			return err
		}
		if at == ":intended" {
			o.set(func(*fakeOS) { do() })
		}
	}
	return rec.Observed(r)
}

// cannotPromise is certain that the next start would not be closed. A system that
// has not answered may be able to. The caller holds mu.
func (o *fakeOS) cannotPromise() bool { return o.cannot("strict-killswitch") }

func (o *fakeOS) cannot(name string) bool {
	it := o.caps[name]
	return !it.Supported && (it.ReasonCode == nil || *it.ReasonCode != "SYSTEM_SILENT")
}

func (o *fakeOS) Prepare(ctx context.Context, p platform.Plan, _ platform.Recorder) error {
	if err := o.step(ctx, "Prepare"); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.plans["Prepare"] = p
	if err := policy.CheckPlan(p, time.Now()); err != nil { // like every real adapter
		return err
	}
	if p.Strict && o.cannotPromise() {
		return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"cavevpn-guard.service"}}}
	}
	if p.Hold && !o.caps["hold-until-verified"].Supported {
		return &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"missing": []string{"hold-until-verified"}}}
	}
	return nil
}

func (o *fakeOS) Guard(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	step := "Guard"
	if p.Hold {
		step = "Hold"
	}
	if err := o.step(ctx, step); err != nil {
		return err
	}
	if err := policy.CheckPlan(p, time.Now()); err != nil {
		return err
	}
	o.mu.Lock()
	o.plans[step] = p
	if p.Strict && o.cannotPromise() || p.Hold && o.cannot("hold-until-verified") {
		o.mu.Unlock()
		return &agentapi.Error{Code: "PROFILE_UNSUPPORTED"}
	}
	if p.Generation < o.newest {
		o.mu.Unlock()
		return fmt.Errorf("a plan of generation %d after one of %d", p.Generation, o.newest)
	}
	o.newest = p.Generation
	o.mu.Unlock()
	g := &guard{Strict: p.Strict, Hold: p.Hold, Generation: p.Generation, LAN: p.LAN, Filters: p.Tunnel == nil && len(p.DNS.Servers) > 0}
	if p.Tunnel != nil {
		g.Tunnel = p.Tunnel.Endpoint.String()
	}
	if err := o.put(ctx, step, "guard", rec, func() { o.c.Guard = g }); err != nil {
		return err
	}
	if p.Strict && !o.has("boot") {
		return o.put(ctx, step, "boot", rec, func() { o.c.Boot = true })
	}
	if !p.Strict && o.has("boot") { // the promise ends with the first plan that does not ask for it
		o.set(func(o *fakeOS) { o.c.Boot = false })
		return rec.Released("boot")
	}
	return nil
}

func (o *fakeOS) has(id string) bool { o.mu.Lock(); defer o.mu.Unlock(); return o.there(id) }

func (o *fakeOS) Activate(ctx context.Context, p platform.Plan, rec platform.Recorder) error {
	if err := o.step(ctx, "Activate"); err != nil {
		return err
	}
	if !o.has("guard") {
		return errors.New("routes before the guard")
	}
	if p.Tunnel != nil {
		if err := o.put(ctx, "Activate", "tunnel", rec, func() { o.c.Tunnel = p.Tunnel.Endpoint.String() }); err != nil {
			return err
		}
		if err := o.put(ctx, "Activate", "route", rec, func() {
			o.c.Route, o.c.Around = true, nil
			for _, l := range p.LAN {
				o.c.Around = append(o.c.Around, l.Prefix.String())
			}
		}); err != nil {
			return err
		}
	} else {
		for _, id := range []string{"route", "tunnel"} {
			o.set(func(o *fakeOS) { o.remove(id) })
			if err := rec.Released(id); err != nil {
				return err
			}
		}
	}
	return o.put(ctx, "Activate", "dns", rec, func() {
		o.c.DNS = nil
		for _, s := range p.DNS.Servers {
			o.c.DNS = append(o.c.DNS, s.String())
		}
	})
}

func (o *fakeOS) Verify(ctx context.Context, p platform.Plan) (platform.Verification, error) {
	until, limited := ctx.Deadline()
	brief := limited && time.Until(until) <= 3*time.Second // only the guard is looked at
	err := o.step(ctx, "Verify")
	if ctx.Err() != nil {
		return platform.Verification{}, ctx.Err() // whoever was not done in time says nothing
	}
	o.mu.Lock()
	o.plans["Verify"] = p
	o.mu.Unlock()
	v := o.verify(p)
	for name, f := range map[string]platform.Finding{"block": v.Block, "tunnel": v.Tunnel, "route": v.Route, "system": v.DNS, "egressV4": v.EgressV4} {
		if o.told != nil && (!brief || name == "block") {
			o.told(name, aboutFinding(f))
		}
	}
	return v, err
}

func (o *fakeOS) verify(p platform.Plan) platform.Verification {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	f := func(ok bool, reason string) platform.Finding {
		if ok {
			return platform.Finding{Status: "pass", CheckedAt: now}
		}
		return platform.Finding{Status: "fail", ReasonCode: reason, CheckedAt: now}
	}
	at := ""
	if p.Tunnel != nil {
		at = p.Tunnel.Endpoint.String()
	}
	g := o.c.Guard
	works, silent := o.c.Tunnel != "" && o.c.Tunnel == at && !o.dead[at], "NO_HANDSHAKE"
	switch o.c.Tunnel {
	case at:
	case "":
		silent = "TUNNEL_DOWN"
	default:
		silent = "TUNNEL_CHANGED"
	}
	v := platform.Verification{
		Block:  f(g != nil && g.Tunnel == at && g.Hold == p.Hold, "GUARD_MISSING"),
		Tunnel: f(works, silent), Route: f(o.c.Route, "ROUTE_OUTSIDE_TUNNEL"),
		DNS: f(len(o.c.DNS) > 0, "DNS_NOT_MANAGED"), EgressV4: f(works, silent),
		EgressV6: platform.Finding{Status: "unsupported", ReasonCode: "FAMILY_BLOCKED", CheckedAt: now},
	}
	for name, into := range map[string]*platform.Finding{"block": &v.Block, "tunnel": &v.Tunnel, "route": &v.Route, "dns": &v.DNS, "egressV4": &v.EgressV4, "egressV6": &v.EgressV6} {
		if b, ok := o.broken[name]; ok {
			*into = b
		}
	}
	if _, ok := o.broken["egressV6"]; !ok && v.Block.Status != "pass" {
		// No exit here carries IPv6, so nothing but the guard holds it back.
		v.EgressV6.Status, v.EgressV6.ReasonCode = v.Block.Status, v.Block.ReasonCode
	}
	return v
}

func (o *fakeOS) Observe(ctx context.Context) (<-chan platform.Event, error) {
	out := make(chan platform.Event)
	o.mu.Lock()
	o.calls = append(o.calls, "Observe")
	first := platform.Event{Kind: platform.EventNetworkChanged, Network: o.net, At: time.Now()}
	o.mu.Unlock()
	go func() {
		defer close(out)
		ev := first
		for {
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
			select {
			case ev = <-o.events:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// startAgain leaves what a restart of the computer leaves: files, and a guard
// that was made to last. That one lets nothing through at first.
func (o *fakeOS) startAgain() {
	o.c.Tunnel, o.c.Route = "", false
	if !o.c.Boot {
		o.c.Guard = nil
	} else if o.c.Guard != nil {
		o.c.Guard.Hold = true
	}
}

// remove is the reverse of put. Routes and names go first, the guard last.
var removal = []string{"dns", "route", "tunnel", "boot", "guard"}

func (o *fakeOS) remove(id string) {
	switch id {
	case "guard":
		o.c.Guard = nil
	case "boot":
		o.c.Boot = false
	case "tunnel":
		o.c.Tunnel = ""
	case "route":
		o.c.Route = false
	case "dns":
		o.c.DNS = nil
	}
	delete(o.c.Foreign, id)
	delete(o.c.Edited, id)
}

func (o *fakeOS) Restore(ctx context.Context, rs []platform.Resource, override bool, rec platform.Recorder) ([]platform.ResourceState, error) {
	if err := o.step(ctx, "Restore"); err != nil {
		return nil, err
	}
	var out []platform.ResourceState
	for _, id := range removal {
		i := slices.IndexFunc(rs, func(r platform.Resource) bool { return r.ID == id })
		if i < 0 {
			continue
		}
		if err := o.step(ctx, "Restore/"+id); err != nil {
			return out, err
		}
		o.mu.Lock()
		foreign := o.c.Foreign[id] || o.c.Edited[id]
		o.mu.Unlock()
		if foreign && !override {
			out = append(out, platform.ResourceState{Resource: rs[i], State: "changed-by-other"})
			continue
		}
		o.set(func(o *fakeOS) { o.remove(id) })
		if err := rec.Released(id); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (o *fakeOS) RemoveOwned(ctx context.Context) error {
	if err := o.step(ctx, "RemoveOwned"); err != nil {
		return err
	}
	var left []string
	o.set(func(o *fakeOS) {
		for _, id := range removal {
			if o.c.Foreign[id] {
				left = append(left, id)
			} else {
				o.remove(id)
			}
		}
	})
	if len(left) > 0 {
		return &agentapi.Error{Code: "RESTORE_CONFLICT", Params: map[string]any{"resources": left}}
	}
	return nil
}

func (o *fakeOS) ReadCounters(ctx context.Context) (agentapi.Counters, error) {
	o.mu.Lock()
	stuck := o.stuck
	o.mu.Unlock()
	if stuck {
		<-ctx.Done()
		return agentapi.Counters{}, ctx.Err()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	up := o.c.Tunnel != ""
	rx, tx := o.rx, o.tx
	return agentapi.Counters{InterfaceUp: &up, SessionID: "one", RxBytes: &rx, TxBytes: &tx}, nil
}

var _ platform.Adapter = (*fakeOS)(nil)

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }
