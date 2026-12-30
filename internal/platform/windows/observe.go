package windows

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

const (
	keyFile = "network-key"
	settle  = 150 * time.Millisecond

	// slowCheck looks at what Windows does not announce: filters that another
	// program removed, and an exit that went silent.
	slowCheck = 20 * time.Second

	// A router that has not told its hardware address yet is asked for it again
	// every second, and after this many times with the slow check. Windows
	// announces links, addresses and routes, but no neighbours.
	askRouter = time.Second
	askTimes  = 10
)

type observer struct {
	a       *Adapter
	out     chan platform.Event
	done    <-chan struct{}
	key     []byte
	network string // signature of the last network reported
	waiting bool   // there is a router, and it is not known yet who it is
	asks    int    // how often it is still asked every second
	portal  string // what Windows said last about a sign-in page
	battery *bool
	lost    bool
	lastRx  uint64
	lastTx  uint64
	silent  int
}

// Observe streams system changes until ctx ends. Sleep, resume and the change
// of the person at the screen come from the service, see RunService.
func (a *Adapter) Observe(ctx context.Context) (<-chan platform.Event, error) {
	key, err := local.NetworkKey(filepath.Join(a.dir, keyFile))
	if err != nil {
		return nil, fail(err)
	}
	changes, err := a.sys.watch(ctx)
	if err != nil {
		return nil, fail(err)
	}
	o := &observer{a: a, out: make(chan platform.Event, 16), done: ctx.Done(), key: key, asks: askTimes, battery: a.sys.battery()}
	o.reportNetwork(true)
	go func() {
		defer close(o.out)
		later := time.NewTimer(askRouter)
		if !o.waiting {
			later.Stop()
		}
		tick := time.NewTicker(slowCheck)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case c, ok := <-changes:
				if !ok {
					changes = nil
					continue
				}
				switch c {
				case changeNetwork:
					o.checkTunnel() // a lost tunnel is reported at once
					o.asks = askTimes
					later.Reset(settle)
				case changeSuspend:
					o.send(platform.EventSuspend)
				case changeResume:
					o.send(platform.EventResume)
				case changeUser:
					o.send(platform.EventUserSwitched)
				case changePower:
					o.checkPower()
				}
			case <-later.C:
				o.reportNetwork(false)
				if o.waiting && o.asks > 0 {
					o.asks--
					later.Reset(askRouter)
				}
			case <-tick.C:
				if a.repairGuard(false) {
					o.send(platform.EventGuardTampered)
				}
				o.checkTunnel()
				o.checkSilence()
				o.checkPortal()
				if o.waiting {
					o.reportNetwork(false)
				}
			}
		}
	}()
	return o.out, nil
}

func (o *observer) send(k platform.EventKind) {
	select {
	case o.out <- platform.Event{Kind: k, Network: o.info(), At: time.Now()}:
	case <-o.done:
	}
}

func (o *observer) checkPower() {
	if b := o.a.sys.battery(); (b == nil) != (o.battery == nil) || b != nil && *b != *o.battery {
		o.battery = b
		o.send(platform.EventPowerChanged)
	}
}

func (o *observer) checkTunnel() {
	lost := o.a.running() != nil && !o.a.sys.linkExists()
	if lost && !o.lost {
		o.send(platform.EventTunnelLost)
	}
	o.lost = lost
}

// checkSilence notices an exit that stopped answering: traffic that only goes
// one way for two checks.
func (o *observer) checkSilence() {
	w := o.a.running()
	if w == nil {
		o.lastRx, o.lastTx, o.silent = 0, 0, 0
		return
	}
	s, err := w.stats()
	if err != nil {
		return
	}
	sentOnly := s.tx > o.lastTx && s.rx == o.lastRx && o.lastTx != 0
	o.lastRx, o.lastTx = s.rx, s.tx
	if !sentOnly {
		o.silent = 0
		return
	}
	if o.silent++; o.silent == 2 {
		o.send(platform.EventTunnelLost)
	}
}

func (o *observer) reportNetwork(first bool) {
	n := o.info()
	sig := n.ID + n.Kind + boolText(n.CaptivePortal)
	o.portal = boolText(n.CaptivePortal)
	o.waiting = false
	for _, v6 := range []bool{false, true} {
		if u, err := o.a.sys.uplink(v6); err == nil {
			sig += fmt.Sprint(" ", u.index, u.mtu, u.gateway)
			o.waiting = o.waiting || n.ID == "" && u.gateway.IsValid() && !u.gateway.IsUnspecified()
		}
	}
	for _, l := range o.a.sys.nets() {
		sig += fmt.Sprint(" ", l.Prefix)
	}
	if !first && sig == o.network {
		return
	}
	o.network = sig
	select {
	case o.out <- platform.Event{Kind: platform.EventNetworkChanged, Network: n, At: time.Now()}:
	case <-o.done:
	}
}

func (o *observer) info() platform.NetworkInfo {
	n := platform.NetworkInfo{Kind: "other", OnBattery: o.battery}
	u, err := o.a.sys.uplink(false)
	if err != nil {
		if u, err = o.a.sys.uplink(true); err != nil {
			return n
		}
	}
	var router string
	n.Kind, n.Label, router, n.Secured = o.a.sys.network(u)
	n.ID = local.NetworkID(o.key, n.Kind, n.Label, router)
	n.CaptivePortal = o.a.sys.portal(u)
	return n
}

// checkPortal notices a page that Windows found, and that somebody signed in
// there. Neither comes with a change of the network.
func (o *observer) checkPortal() {
	u, err := o.a.sys.uplink(false)
	if err != nil {
		if u, err = o.a.sys.uplink(true); err != nil {
			return
		}
	}
	if boolText(o.a.sys.portal(u)) != o.portal {
		o.reportNetwork(false)
	}
}

func boolText(b *bool) string {
	switch {
	case b == nil:
		return "?"
	case *b:
		return "yes"
	}
	return "no"
}
