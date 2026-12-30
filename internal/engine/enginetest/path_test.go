package enginetest

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

// home is a gateway module whose answer can change.
type home struct {
	module
	mu     sync.Mutex
	key    string
	server []byte
	err    *agentapi.Error
	at     string
	asked  int
	// What it says about the exit and the filters of this computer.
	expect  netip.Addr
	filters []string
}

func (g *home) Tunnel(_ context.Context, id, mode string) (agentapi.TunnelSpec, *agentapi.Error) {
	time.Sleep(30 * time.Millisecond) // the gateway is somewhere else
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked++
	if g.err != nil {
		return agentapi.TunnelSpec{}, g.err
	}
	return agentapi.TunnelSpec{PrivateKeyRef: g.key, PublicKey: g.server, Endpoint: g.at, Addresses: []netip.Prefix{netip.MustParsePrefix("10.9.0.2/32")},
		AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, DNS: []netip.Addr{addr("10.9.0.1")}, MTU: 1420, Keepalive: 25 * time.Second,
		ExpectedV4: g.expect, Filters: g.filters}, nil
}

func (g *home) says(at string, err *agentapi.Error) {
	g.mu.Lock()
	g.at, g.err = at, err
	g.mu.Unlock()
}

const house, elsewhere = "203.0.113.80:51820", "203.0.113.81:51820"

// gateway starts the service of a computer that has joined one.
func (w *world) gateway() *home {
	w.t.Helper()
	g := &home{module: module{name: "gateway"}, at: house, server: make([]byte, 32)}
	g.server[0] = 9
	g.key, _ = w.secrets.Put(context.Background(), "gateway-key", slices.Repeat([]byte{7}, 32))
	w.modules, w.tunnels = []agentapi.Module{g}, g
	w.start()
	return g
}

func (w *world) home(change set) (*app, *home) {
	w.t.Helper()
	g := w.gateway()
	a := w.app(ann)
	a.watch(true)
	c := set{"routingMode": "HOME_GATEWAY", "dnsPolicy": "gateway", "gatewayId": "g1"}
	for k, v := range change {
		c[k] = v
	}
	a.addProfile("home", c)
	a.wantOp(a.connect("home"), "ok", "")
	a.until("HOME_ACTIVE")
	return a, g
}

func TestGatewayMovesThisComputer(t *testing.T) {
	other := &agentapi.Error{Code: "PROFILE_UNSUPPORTED", Params: map[string]any{"reason": "GATEWAY_OTHER_ROUTE"}}
	t.Run("same answer", func(t *testing.T) {
		in(t, func(w *world) {
			a, g := w.home(set{"failureMode": "strict"})
			asked := g.asked
			g.host.(agentapi.Rechecker).Recheck()
			// It is in question from this moment on, not from the next check.
			if s := say(a.snap()); s != "CHECKING GATEWAY_PATH_CHECK" {
				t.Errorf("it still says %s", s)
			}
			a.until("HOME_ACTIVE")
			if g.asked != asked+1 || slices.Contains(w.os.flows(), "open") && w.os.now() != "tunnel "+house {
				t.Errorf("asked %d times, flow %v", g.asked-asked, w.os.flows())
			}
		})
	})
	t.Run("refused in strict mode", func(t *testing.T) {
		in(t, func(w *world) {
			a, g := w.home(set{"failureMode": "strict"})
			from := len(w.os.flows())
			g.says(house, other)
			g.host.(agentapi.Rechecker).Recheck()
			a.until("BLOCKED GATEWAY_OTHER_ROUTE")
			if w.os.has("tunnel") || !w.os.has("guard") || w.os.now() != "closed" {
				t.Errorf("tunnel %v, guard %v, flow %s", w.os.has("tunnel"), w.os.has("guard"), w.os.now())
			}
			time.Sleep(20 * time.Minute) // nobody tries again and again
			a.until("BLOCKED GATEWAY_OTHER_ROUTE")
			if f := w.os.flows()[from:]; !slices.Equal(f, []string{"closed"}) {
				t.Errorf("flow %v", f)
			}
			// The owner takes it back.
			g.says(house, nil)
			g.host.(agentapi.Rechecker).Recheck()
			a.until("HOME_ACTIVE")
		})
	})
	// The tunnel still worked, and nobody disconnected. So a profile that is not
	// strict stops as well, and the person decides what comes next.
	t.Run("refused in manual mode", func(t *testing.T) {
		for missing, want := range map[string]string{
			"":                    "BLOCKED GATEWAY_OTHER_ROUTE",
			"hold-until-verified": "BLOCKED GATEWAY_OTHER_ROUTE",
			// The guard lets them into the tunnel and nowhere else, and there is none.
			"hold-until-verified strict-killswitch": "DEGRADED GATEWAY_OTHER_ROUTE",
		} {
			in(t, func(w *world) {
				for _, n := range strings.Fields(missing) {
					w.os.caps[n] = contracts.CapabilitiesItemsItem{Name: n}
				}
				a, g := w.home(nil)
				from := len(w.os.flows())
				g.says(house, other)
				g.host.(agentapi.Rechecker).Recheck()
				time.Sleep(time.Second)
				for range 2 {
					s := say(a.snap())
					if s != want || w.os.now() != "closed" {
						t.Errorf("without %q: it says %s instead of %s, and applications reach %q", missing, s, want, w.os.now())
					}
					time.Sleep(20 * time.Minute)
				}
				if s := a.states(); slices.Contains(s[slices.Index(s, "CHECKING GATEWAY_PATH_CHECK"):], "HOME_ACTIVE") {
					t.Errorf("states %v", s)
				}
				g.says(house, nil)
				g.host.(agentapi.Rechecker).Recheck()
				a.until("HOME_ACTIVE")
				if f := w.os.flows()[from:]; slices.Contains(f, "open") {
					t.Errorf("applications reached %q", f)
				}
				g.says(house, other)
				g.host.(agentapi.Rechecker).Recheck()
				a.until(want)
				a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
				if a.until("OFF"); w.os.now() != "open" || w.os.has("guard") || w.os.has("tunnel") {
					t.Errorf("something is left: %+v", w.os.c)
				}
			})
		}
	})
	// Nothing is wrong with the way, only the question got no answer. It is asked
	// again without anybody doing something.
	t.Run("no answer for a while in manual mode", func(t *testing.T) {
		for reason, e := range map[string]*agentapi.Error{
			"TIMEOUT":             {Code: "TIMEOUT", Retryable: true},
			"SECRET_STORE_LOCKED": {Code: "SECRET_STORE_LOCKED", Retryable: true},
		} {
			in(t, func(w *world) {
				a, g := w.home(nil)
				from := len(w.os.flows())
				g.says(house, e)
				g.host.(agentapi.Rechecker).Recheck()
				time.Sleep(10 * time.Minute)
				if s := say(a.snap()); s != "BLOCKED "+reason || w.os.now() != "closed" {
					t.Errorf("it says %s, and applications reach %q", s, w.os.now())
				}
				g.says(house, nil)
				a.within(3*time.Minute, "HOME_ACTIVE")
				if f := w.os.flows()[from:]; slices.Contains(f, "open") {
					t.Errorf("applications reached %q", f)
				}
			})
		}
	})
	t.Run("another way", func(t *testing.T) {
		in(t, func(w *world) {
			a, g := w.home(set{"failureMode": "strict"})
			g.says(elsewhere, nil)
			g.host.(agentapi.Rechecker).Recheck()
			a.until("HOME_ACTIVE")
			if w.os.now() != "tunnel "+elsewhere {
				t.Errorf("traffic takes %s", w.os.now())
			}
		})
	})
	t.Run("no answer for a while", func(t *testing.T) {
		in(t, func(w *world) {
			a, g := w.home(set{"failureMode": "strict"})
			g.says(house, &agentapi.Error{Code: "TIMEOUT", Retryable: true})
			g.host.(agentapi.Rechecker).Recheck()
			time.Sleep(5 * time.Second)
			if s := say(a.snap()); s != "CHECKING GATEWAY_PATH_CHECK" {
				t.Errorf("it says %s", s)
			}
			g.says(house, nil)
			a.until("HOME_ACTIVE")
			g.says(house, &agentapi.Error{Code: "TIMEOUT", Retryable: true})
			g.host.(agentapi.Rechecker).Recheck()
			a.until("BLOCKED TIMEOUT")
			if w.os.now() != "closed" {
				t.Errorf("traffic takes %s", w.os.now())
			}
		})
	})
	t.Run("a change on the way to the connection", func(t *testing.T) {
		in(t, func(w *world) {
			a, g := w.home(set{"failureMode": "strict"})
			a.wantOp(a.op(a.ask("connection.disconnect", set{})), "ok", "")
			w.os.hook(func(_ context.Context, step string) error {
				if step == "Verify" && g.err == nil {
					g.says(house, other)
					g.host.(agentapi.Rechecker).Recheck()
				}
				return nil
			})
			a.ask("connection.connect", set{"profileId": "home"})
			a.until("BLOCKED GATEWAY_OTHER_ROUTE")
			synctest.Wait()
			s := a.states()
			if slices.Contains(s[slices.Index(s, "OFF")+1:][3:], "HOME_ACTIVE") {
				t.Errorf("states %v", s)
			}
		})
	})
}
