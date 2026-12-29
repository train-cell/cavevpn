package enginetest

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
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
		AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, DNS: []netip.Addr{addr("10.9.0.1")}, MTU: 1420, Keepalive: 25 * time.Second}, nil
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
	t.Run("refused otherwise", func(t *testing.T) {
		in(t, func(w *world) {
			a, g := w.home(nil)
			g.says(house, other)
			g.host.(agentapi.Rechecker).Recheck()
			a.until("OFF GATEWAY_OTHER_ROUTE")
			if w.os.has("tunnel") || w.os.has("guard") || w.os.now() != "open" {
				t.Errorf("something is left: %+v", w.os.c)
			}
			s := a.states()
			if i := slices.Index(s, "CHECKING GATEWAY_PATH_CHECK"); i < 0 || slices.Contains(s[i:], "HOME_ACTIVE") {
				t.Errorf("states %v", s)
			}
		})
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
