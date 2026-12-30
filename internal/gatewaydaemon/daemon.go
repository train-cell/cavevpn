// Package gatewaydaemon runs the unprivileged half of a gateway: the database,
// the management interface, and the work that has to happen without anybody
// asking, such as ending invitations and recording how changes ended.
package gatewaydaemon

import (
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/api"
	"github.com/train-cell/cavevpn/internal/changes"
	"github.com/train-cell/cavevpn/internal/crash"
	"github.com/train-cell/cavevpn/internal/enrollment"
	"github.com/train-cell/cavevpn/internal/gatewaymetrics"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Options of a daemon.
type Options struct {
	Dir     string // database and channel key
	Filters string // the lists in force, readable
	Version string
	Host    netstate.Host
	Helper  *nethelper.Client
	// Patience is how long the first questions wait for the helper, zero for the usual time.
	Patience time.Duration
	Panel    fs.FS
	Log      *slog.Logger
	Now      func() time.Time
}

// Daemon is one running gateway.
type Daemon struct {
	o       Options
	store   *gatewaystore.Store
	metrics *gatewaymetrics.Recorder
	channel *channel
	api     *api.Server
	wake    chan struct{} // a deadline may have moved

	mu  sync.Mutex
	who enrollment.Identity
}

// idleStep is how often counters are read while nobody looks. It stays below
// the longest gap the recorder accepts.
const idleStep = time.Minute

// New opens everything. It does not need the helper yet: a gateway whose
// network part is broken must still let its owner in.
func New(ctx context.Context, o Options) (*Daemon, error) {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	d := &Daemon{o: o, wake: make(chan struct{}, 1)}
	var err error
	if d.channel, err = openChannel(o.Dir); err != nil {
		return nil, err
	}
	if d.store, err = gatewaystore.Open(ctx, o.Dir, o.Now); err != nil {
		return nil, err
	}
	history, known := false, false
	if err := d.store.Do(ctx, func(t *gatewaystore.Tx) error {
		// Requests of a process that no longer exists will never be answered.
		if err := t.ReleaseUnfinished(); err != nil {
			return err
		}
		i, err := t.Installation()
		if err != nil {
			return err
		}
		if i.Label == "" {
			i.Label = o.Host.Name
			if err := t.SetLabel(i.Label); err != nil {
				return err
			}
		}
		_, err = t.ActivePolicy()
		if known = err == nil; err != nil && !errors.Is(err, gatewaystore.ErrNoPolicy) {
			return err
		}
		h, err := t.Setting("history", "off")
		history = h == "on"
		d.who = enrollment.Identity{GatewayID: i.GatewayID, Label: i.Label, ChannelKey: d.channel.Key}
		return err
	}); err != nil {
		return nil, errors.Join(err, d.store.Close())
	}
	if raw, err := os.ReadFile(d.keyFile()); err == nil {
		d.who.GatewayKey = strings.TrimSpace(string(raw))
	}
	if d.metrics, err = gatewaymetrics.New(o.Dir, history, o.Now); err != nil {
		return nil, errors.Join(err, d.store.Close())
	}
	bus := api.NewBus()
	devices := &enrollment.Service{Store: d.store, Helper: o.Helper, Host: o.Host, Who: d.identity, Log: o.Log, Changed: func() { bus.Publish(api.TopicDevices); d.nudge() }}
	change := &changes.Service{Store: d.store, Helper: o.Helper, Host: o.Host, Changed: func() { bus.Publish(api.TopicChange); bus.Publish(api.TopicPolicy) }}
	d.api = &api.Server{Store: d.store, Devices: devices, Changes: change, Helper: o.Helper, Metrics: d.metrics, Events: bus, Host: o.Host, Version: o.Version, Filters: o.Filters, Panel: o.Panel, Key: d.channel.key, Log: o.Log, Patience: o.Patience}
	d.api.Prepare()
	if known {
		d.api.Begin()
	}
	return d, nil
}

func (d *Daemon) keyFile() string { return filepath.Join(d.o.Dir, "tunnel.pub") }

func (d *Daemon) identity() enrollment.Identity {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.who
}

func (d *Daemon) nudge() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Listeners are the ways in. A nil one is not served.
type Listeners struct {
	Browser []net.Listener // http://localhost
	Desktop []net.Listener // TLS on loopback
	Console net.Listener   // local socket for root
	Self    []net.Listener
	Inside  []net.PacketConn
}

// Run serves until ctx ends.
func (d *Daemon) Run(ctx context.Context, l Listeners) error {
	defer func() {
		if err := errors.Join(d.metrics.Close(), d.store.Close()); err != nil {
			d.o.Log.Error("closing the database", "err", err)
		}
	}()
	type pair struct {
		s *http.Server
		l net.Listener
	}
	var all []pair
	for _, x := range l.Browser {
		all = append(all, pair{d.api.Listen(api.Browser), x})
	}
	for _, x := range l.Desktop {
		all = append(all, pair{d.api.Listen(api.Desktop), tls.NewListener(x, d.channel.config())})
	}
	if l.Console != nil {
		all = append(all, pair{d.api.Listen(api.Console), l.Console})
	}
	for _, x := range l.Self {
		all = append(all, pair{d.api.SelfListen(), x})
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	failed := make(chan error, len(all)+len(l.Inside))
	var wg sync.WaitGroup
	for _, p := range all {
		wg.Go(func() {
			if err := p.s.Serve(p.l); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		})
	}
	for _, c := range l.Inside {
		wg.Go(func() {
			defer crash.Report()
			if err := d.api.ServeInside(run, c); err != nil {
				failed <- err
			}
		})
	}
	for _, work := range []func(context.Context){d.follow, d.clock} {
		wg.Go(func() {
			defer crash.Report()
			work(run)
		})
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-failed:
	}
	stop()
	d.api.Close()
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	for _, p := range all {
		if p.s.Shutdown(end) != nil {
			_ = p.s.Close()
		}
	}
	wg.Wait()
	return err
}

// follow keeps up with the helper. Whenever the connection starts, both sides
// first agree on what is in force.
func (d *Daemon) follow(ctx context.Context) {
	pause, asked := 250*time.Millisecond, false
	for ctx.Err() == nil {
		events, err := d.o.Helper.Watch(ctx)
		if err == nil {
			err = d.agree(ctx)
		}
		if err == nil {
			pause, asked = 250*time.Millisecond, false
			d.api.Events.Publish(api.TopicHealth)
			d.consume(ctx, events)
			d.api.Events.Publish(api.TopicHealth)
			d.metrics.Note(time.Now(), "AGENT_UNREACHABLE")
		} else if ctx.Err() == nil && !asked { // tries for a waiting question come often
			d.o.Log.Warn("the network helper does not answer", "code", nethelper.Code(err), "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
			pause, asked = min(pause*2, 10*time.Second), false
		case <-d.api.Asked():
			asked = true
		}
	}
}

func (d *Daemon) consume(ctx context.Context, events <-chan nethelper.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				return
			}
			switch e.Kind {
			case "settled":
				if e.Settled == nil {
					continue
				}
				if err := d.api.Changes.Settled(ctx, *e.Settled, ""); err != nil {
					d.o.Log.Error("the end of a change was not recorded", "err", err)
				}
				if e.Settled.Outcome == "rolled-back" {
					d.metrics.Note(e.Settled.At, "CHANGE_UNDONE")
				}
			case "policy":
				if err := d.api.Changes.Adopt(ctx); err != nil {
					d.o.Log.Error("the policy in force was not recorded", "err", err)
				}
				d.api.Events.Publish(api.TopicPolicy)
			default:
				d.api.Events.Publish(api.TopicHealth)
			}
		}
	}
}

func (d *Daemon) agree(ctx context.Context) error {
	hello, err := d.o.Helper.Hello(ctx)
	if err != nil {
		return err
	}
	d.mu.Lock()
	changed := d.who.GatewayKey != hello.PublicKey
	d.who.GatewayKey = hello.PublicKey
	d.mu.Unlock()
	if changed {
		if err := nethelper.WriteFile(d.keyFile(), []byte(hello.PublicKey+"\n"), 0o600); err != nil {
			return err
		}
		d.api.Events.Publish(api.TopicIdentity)
	}
	if err := d.api.Changes.Adopt(ctx); err != nil {
		return err
	}
	d.api.Begin()
	d.api.Events.Publish(api.TopicPolicy)
	return d.api.Devices.Reconcile(ctx, hello.Revoked)
}

// clock does what is due: ending invitations, cleaning up and reading the
// counters. It sleeps in between.
func (d *Daemon) clock(ctx context.Context) {
	bus := d.api.Events
	expiry := time.NewTimer(time.Hour)
	defer expiry.Stop()
	hourly := time.NewTicker(time.Hour)
	defer hourly.Stop()
	sample := time.NewTimer(0)
	defer sample.Stop()
	plan := func() {
		wait := time.Hour
		if err := d.store.Do(ctx, func(t *gatewaystore.Tx) error {
			at, ok, err := t.NextExpiry()
			if ok {
				wait = max(0, at.Sub(t.Now()))
			}
			return err
		}); err != nil && ctx.Err() == nil {
			d.o.Log.Error("the next deadline is unknown", "err", err)
			wait = time.Minute
		}
		expiry.Reset(wait)
	}
	plan()
	watched := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
			plan()
		case <-expiry.C:
			if err := d.api.Devices.Expire(ctx); err != nil && ctx.Err() == nil {
				d.o.Log.Warn("an invitation did not end in the kernel yet", "code", nethelper.Code(err))
			}
			plan()
		case <-hourly.C:
			if err := d.store.Do(ctx, func(t *gatewaystore.Tx) error { return t.Clean() }); err != nil && ctx.Err() == nil {
				d.o.Log.Error("cleaning up", "err", err)
			}
		case <-bus.Arrived():
			sample.Reset(0) // whoever opens the panel sees numbers of now
		case <-sample.C:
			step := idleStep
			if now := bus.Watched(); now || watched {
				watched, step = now, gatewaymetrics.Step
			}
			d.sample(ctx)
			sample.Reset(step)
		}
	}
}

func (d *Daemon) sample(ctx context.Context) {
	st, err := d.o.Helper.Status(ctx)
	if err != nil {
		return // follow notices and says so
	}
	if err := d.metrics.Add(st); err != nil {
		d.o.Log.Error("a sample was not stored", "err", err)
	}
	if st.Pending != nil {
		return
	}
	// An event can be lost when this program was busy. The end of a change
	// must not be.
	open := false
	if err := d.store.Do(ctx, func(t *gatewaystore.Tx) error {
		o, err := t.CurrentOperation()
		open = err == nil && o.Stage == gatewaystore.Waiting
		if errors.Is(err, gatewaystore.ErrNotFound) {
			return nil
		}
		return err
	}); err == nil && open {
		if err := d.api.Changes.Adopt(ctx); err != nil {
			d.o.Log.Error("the end of a change was not recorded", "err", err)
		}
	}
}
