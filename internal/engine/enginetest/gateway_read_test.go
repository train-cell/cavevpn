package enginetest

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// The panel of a gateway keeps a question open at the gateway, and a gateway
// that went away answers nothing at all. Neither may hold up the person who
// presses Connect or Disconnect in the same window.
func TestAGatewayThatHangsHoldsUpNobody(t *testing.T) {
	for cmd, q := range map[string]set{
		"gatewayAdmin.read":    {"sessionId": "adm-1", "path": "/v1/events/next"},
		"gatewayAdmin.request": {"sessionId": "adm-1", "method": "POST", "path": "/v1/profiles/home/check", "idempotencyKey": "one-wish-1"},
	} {
		t.Run(cmd, func(t *testing.T) {
			in(t, func(w *world) {
				ended := false
				m := &module{name: "gateway", handlers: map[string]agentapi.Handler{cmd: func(ctx context.Context, _ agentapi.Call) (any, *agentapi.Error) {
					select {
					case <-time.After(time.Hour):
					case <-ctx.Done():
					}
					ended = true
					return nil, agentapi.Fail("TIMEOUT")
				}}}
				w.modules = append(w.modules, m)
				a, _ := w.ready(nil)
				rev := a.snap().Revision
				key := ""
				if cmd == "gatewayAdmin.request" {
					key = "administrator-1"
				}
				asked, late := time.Now(), make(chan time.Duration, 1)
				go func() { // the same line, as in the app
					f := a.send(cmd, q, key, &rev)
					if f.Error == nil || f.Error.ReasonCode != "TIMEOUT" || !f.Error.Retryable {
						t.Errorf("%+v", f)
					}
					late <- time.Since(asked)
				}()
				synctest.Wait()
				quick := func(what string, do func() map[string]any) map[string]any {
					t.Helper()
					began := time.Now()
					out := do()
					if took := time.Since(began); took != 0 {
						t.Errorf("%s waited %v for the gateway", what, took)
					}
					return out
				}
				on := quick("Connect", func() map[string]any { return a.ask("connection.connect", set{"profileId": "p1"}) })
				select {
				case <-late:
					t.Fatal("the question was over before Connect, so this proves nothing")
				default:
				}
				a.wantOp(a.op(on), "ok", "")
				a.until("EXIT_ACTIVE")
				off := quick("Disconnect", func() map[string]any { return a.ask("connection.disconnect", set{}) })
				a.wantOp(a.op(off), "ok", "")
				if d := <-late; d > 2*time.Second {
					t.Errorf("the window waited %v", d)
				}
				if ended {
					t.Error("the question ended by itself")
				}
			})
		})
	}
}
