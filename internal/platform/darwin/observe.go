package darwin

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/platform/local"
)

const (
	keyFile = "network-key"

	// settle groups the burst of messages that one change produces.
	settle = 150 * time.Millisecond

	// slowCheck looks at what macOS does not announce to a program like this:
	// a resume, another person at the screen, changed firewall rules and an exit
	// that went silent.
	slowCheck = 15 * time.Second

	// A router that has not told its hardware address yet is asked for it again
	// every second, and after this many times with the slow check. macOS sends
	// no message when the address arrives.
	askRouter = time.Second
	askTimes  = 10

	pmset    = "/usr/bin/pmset"
	ipconfig = "/usr/sbin/ipconfig"
	arp      = "/usr/sbin/arp"
	ndp      = "/usr/sbin/ndp"
)

type observer struct {
	a       *Adapter
	out     chan platform.Event
	done    <-chan struct{}
	key     []byte
	network string // signature of the last network reported
	waiting bool   // there is a router, and it is not known yet who it is
	asks    int    // how often it is still asked every second
	card    string // the Wi-Fi card in use, empty without one
	portal  string // what macOS said last about a sign-in page there
	looks   int    // how often that is still looked at
	battery *bool
	wake    int64
	user    uint32
	lost    bool
	lastRx  uint64
	lastTx  uint64
	silent  int
}

// Observe streams system changes until ctx ends. There is no suspend event:
// macOS tells it only to programs that join its power management.
func (a *Adapter) Observe(ctx context.Context) (<-chan platform.Event, error) {
	_ = a.reserve(ctx) // without it the anchor comes with the first guard
	key, err := local.NetworkKey(filepath.Join(a.dir, keyFile))
	if err != nil {
		return nil, fail(err)
	}
	routes, err := a.sys.routeChanges(ctx)
	if err != nil {
		return nil, fail(err)
	}
	power := a.sys.powerChanges(ctx)
	o := &observer{a: a, out: make(chan platform.Event, 16), done: ctx.Done(), key: key,
		asks: askTimes, looks: portalLooks, wake: a.sys.wakeTime(), user: a.sys.consoleUser(), battery: a.battery(ctx)}
	o.reportNetwork(ctx, true)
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
			case _, ok := <-routes:
				if !ok {
					routes = nil
					continue
				}
				o.checkTunnel(ctx) // a lost tunnel is reported at once
				o.asks, o.looks = askTimes, portalLooks
				later.Reset(settle)
			case _, ok := <-power:
				if !ok {
					power = nil
					continue
				}
				if b := a.battery(ctx); (b == nil) != (o.battery == nil) || b != nil && *b != *o.battery {
					o.battery = b
					o.send(ctx, platform.EventPowerChanged)
				}
			case <-later.C:
				o.reportNetwork(ctx, false)
				if o.waiting && o.asks > 0 {
					o.asks--
					later.Reset(askRouter)
				}
			case <-tick.C:
				o.slow(ctx)
				o.checkPortal(ctx)
				if o.waiting {
					o.reportNetwork(ctx, false)
				}
			}
		}
	}()
	return o.out, nil
}

func (o *observer) send(ctx context.Context, k platform.EventKind) {
	select {
	case o.out <- platform.Event{Kind: k, Network: o.info(ctx), At: time.Now()}:
	case <-o.done:
	}
}

func (o *observer) slow(ctx context.Context) {
	if w := o.a.sys.wakeTime(); w != o.wake {
		o.wake = w
		o.send(ctx, platform.EventResume)
	}
	if u := o.a.sys.consoleUser(); u != o.user {
		o.user = u
		o.send(ctx, platform.EventUserSwitched)
	}
	if o.a.repairGuard(ctx, false) {
		o.send(ctx, platform.EventGuardTampered)
	}
	o.checkTunnel(ctx)
	o.checkSilence(ctx)
}

func (o *observer) checkTunnel(ctx context.Context) {
	card := o.a.uplinkUp()
	lost := o.a.running() != nil && (!card || !o.a.sys.linkExists(tunnelLink))
	if lost && !o.lost {
		o.send(ctx, platform.EventTunnelLost)
	}
	o.lost = lost
	if lost && !card {
		o.a.followUplink(ctx) // perhaps another card reaches the exit
	}
}

// uplinkUp reports whether the card is there over which the tunnel sends. Without it
// nothing leaves, so nothing is missing an answer either, and the engine would call
// the connection alive for as long as nobody checks it.
func (a *Adapter) uplinkUp() bool {
	a.stateMu.Lock()
	card, up := a.card, a.tunnel != nil
	a.stateMu.Unlock()
	return !up || card == 0 || a.sys.cardUp(card)
}

// checkSilence notices an exit that stopped answering: traffic that only goes
// one way for two checks.
func (o *observer) checkSilence(ctx context.Context) {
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
		o.send(ctx, platform.EventTunnelLost)
	}
}

func (o *observer) reportNetwork(ctx context.Context, first bool) {
	n := o.info(ctx)
	sig := n.ID + n.Kind + o.portal
	o.waiting = false
	for _, to := range []netip.Addr{netip.IPv4Unspecified(), netip.IPv6Unspecified()} {
		if u, err := o.a.uplinkFor(ctx, to); err == nil {
			sig += fmt.Sprint(" ", u.index, u.mtu, u.gateway)
			o.waiting = o.waiting || n.ID == "" && u.gateway.IsValid()
		}
	}
	for _, l := range o.a.sys.nets() {
		sig += fmt.Sprint(" ", l)
	}
	if !first && sig == o.network {
		return
	}
	o.network = sig
	o.a.followUplink(ctx)
	select {
	case o.out <- platform.Event{Kind: platform.EventNetworkChanged, Network: n, At: time.Now()}:
	case <-o.done:
	}
}

// followUplink moves the running tunnel to the card that now reaches the exit.
func (a *Adapter) followUplink(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := a.running()
	if w == nil {
		return
	}
	s, err := w.stats()
	if err != nil || !s.endpoint.IsValid() {
		return
	}
	if u, err := a.uplinkFor(ctx, s.endpoint.Addr()); err == nil && w.moveTo(u.index) == nil {
		a.setRunning(w, u.index)
	}
}

func (a *Adapter) battery(ctx context.Context) *bool {
	out, err := a.sys.run(ctx, "", pmset, "-g", "batt")
	if err != nil {
		return nil
	}
	return onBattery(out)
}

func (o *observer) info(ctx context.Context) platform.NetworkInfo {
	n := platform.NetworkInfo{Kind: "other", OnBattery: o.battery}
	o.card, o.portal = "", "?"
	u, err := o.a.uplinkFor(ctx, netip.IPv4Unspecified())
	if err != nil {
		if u, err = o.a.uplinkFor(ctx, netip.IPv6Unspecified()); err != nil {
			return n
		}
	}
	if out, err := o.a.sys.run(ctx, "", ifconfig, "-v", u.name); err == nil {
		n.Kind = linkKind(out)
	}
	if n.Kind == "wifi" {
		// macOS hides the network name from services, so Label stays empty.
		if out, err := o.a.sys.run(ctx, "", ipconfig, "getsummary", u.name); err == nil {
			n.Secured = wifiSecured(out)
		}
		n.CaptivePortal = o.a.captive(ctx, u.name)
		o.card, o.portal = u.name, boolText(n.CaptivePortal)
	}
	mac := ""
	if u.gateway.IsValid() {
		tool, args := arp, []string{"-n", u.gateway.String()}
		if u.gateway.Is6() {
			tool = ndp
		}
		if out, err := o.a.sys.run(ctx, "", tool, args...); err == nil {
			mac = parseNeighbor(out)
		}
	}
	n.ID = local.NetworkID(o.key, n.Kind, "", mac)
	return n
}
