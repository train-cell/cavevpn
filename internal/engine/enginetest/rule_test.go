package enginetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

// A computer that is slow and still joining a network while a rule closes it.
// The guard has to be there within seconds, and the state has to know it.
func TestRuleOnASlowComputer(t *testing.T) {
	cafe := platform.NetworkInfo{ID: "net-cafe", Label: "Cafe", Kind: "wifi"}
	for name, trouble := range map[string]func(w *world, step string, n int) error{
		"the network moves while the guard is set": func(w *world, step string, n int) error {
			if step == "Guard" && n == 1 {
				w.os.move(platform.NetworkInfo{ID: "net-other", Label: "Cafe", Kind: "wifi"})
			}
			return nil
		},
		"the network moves while the guard is checked": func(w *world, step string, n int) error {
			if step == "Verify" && n == 1 {
				w.os.move(platform.NetworkInfo{ID: "net-other", Label: "Cafe", Kind: "wifi"})
			}
			return nil
		},
		"the check of the guard takes long": func(_ *world, step string, n int) error {
			if step == "Verify" && n == 1 {
				time.Sleep(5 * time.Second)
			}
			return nil
		},
		"the guard takes long": func(_ *world, step string, _ int) error {
			if step == "Guard" {
				time.Sleep(8 * time.Second)
			}
			return nil
		},
		"the guard cannot be set at first": func(_ *world, step string, n int) error {
			if step == "Guard" && n < 4 {
				return errors.New("some text")
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, func(w *world) {
				a, x := w.ready(set{"failureMode": "strict"})
				a.known(x)
				a.op(a.ask("connection.disconnect", set{}))
				a.addProfile("p2", set{"failureMode": "strict", "autoConnect": alone(false, true)})
				seen := map[string]int{}
				w.os.hook(func(_ context.Context, step string) error {
					if step == "Prepare" {
						return noWay
					}
					seen[step]++
					return trouble(w, step, seen[step])
				})
				w.os.move(cafe)
				began, closed, told := time.Now(), time.Duration(-1), time.Duration(-1)
				for time.Since(began) < 3*time.Minute && (closed < 0 || told < 0) {
					if closed < 0 && w.os.now() == "closed" {
						closed = time.Since(began)
					}
					if told < 0 && a.snap().State == "BLOCKED" {
						told = time.Since(began)
					}
					time.Sleep(100 * time.Millisecond)
				}
				t.Logf("closed after %v, told after %v, %v", closed, told, seen)
				if closed < 0 || closed > 10*time.Second || told < 0 || told > 15*time.Second {
					t.Errorf("closed after %v, told after %v: %s", closed, told, say(a.snap()))
				}
			})
		})
	}
}
