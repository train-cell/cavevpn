package enginetest

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// everyList gives the categories that ship without a list one of their own.
func (a *app) everyList() {
	a.w.t.Helper()
	for category, source := range map[string]string{"malware": "hagezi-tif-medium", "phishing": "hagezi-fake"} {
		a.w.serve(category, category+".example")
		a.wantOp(a.op(a.ask("filters.update", set{"category": category, "sourceId": source})), "ok", "")
		a.ask("filters.setCategory", set{"category": category, "enabled": true})
	}
}

// combined is a computer with everything that combined protection asks for.
func (w *world) combined() *app {
	w.t.Helper()
	a, x := w.ready(nil)
	a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
	a.known(x)
	a.everyList()
	a.addProfile("all", set{"preset": "combined", "failureMode": "strict", "dnsPolicy": "local-filter"})
	a.wantOp(a.connect("all"), "ok", "")
	if s := a.until("EXIT_ACTIVE"); len(s.Missing) != 0 || len(s.FiltersActive) != 4 {
		w.t.Fatalf("missing %v, active %v", s.Missing, s.FiltersActive)
	}
	return a
}

func (a *app) lacks(state string, missing ...string) {
	a.w.t.Helper()
	if s := a.until(state); !slices.Equal(s.Missing, missing) {
		a.w.t.Errorf("%s names %q instead of %q", state, s.Missing, missing)
	}
}

// A new computer has lists for ads and trackers only. Whoever asks for all of
// the protection is told everything that is missing, and nothing begins.
func TestCombinedProtectionNamesWhatIsMissing(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.addProfile("all", set{"preset": "combined", "failureMode": "strict", "dnsPolicy": "local-filter"})
		refused := func(next string, missing ...any) {
			t.Helper()
			e := a.refused("connection.connect", set{"profileId": "all"}, "PROFILE_UNSUPPORTED")
			if got := e.SafeParams["missing"].([]any); !slices.Equal(got, missing) || val(e.NextAction) != next {
				t.Errorf("missing %v, next %q", got, val(e.NextAction))
			}
			if w.os.now() != "open" {
				t.Errorf("applications reach %q", w.os.now())
			}
		}
		refused("resolver.setUpstream", "dns-provider", "exit-ip-verifier", "filter-malware", "filter-phishing")
		a.ask("resolver.setUpstream", set{"resolverId": "quad9-secured"})
		a.known(x)
		a.op(a.ask("connection.disconnect", set{}))
		refused("filters.setCategory", "filter-malware", "filter-phishing")
		a.everyList()
		a.ask("filters.setCategory", set{"category": "ads", "enabled": false})
		refused("filters.setCategory", "filter-ads")
		a.ask("filters.setCategory", set{"category": "ads", "enabled": true})
		a.wantOp(a.connect("all"), "ok", "")
		a.lacks("EXIT_ACTIVE")
	})
}

// A filter that is turned off while everything is connected takes the promise
// back, and not the connection.
func TestCombinedProtectionThatLosesAFilter(t *testing.T) {
	in(t, func(w *world) {
		a := w.combined()
		flow := w.os.now()
		a.ask("filters.setCategory", set{"category": "trackers", "enabled": false})
		if s := say(a.snap()); s != "DEGRADED FILTERS_INCOMPLETE" { // now, and not at the next check
			t.Errorf("it says %s", s)
		}
		a.lacks("DEGRADED FILTERS_INCOMPLETE", "filter-trackers")
		time.Sleep(time.Hour)
		a.lacks("DEGRADED FILTERS_INCOMPLETE", "filter-trackers")
		if w.os.now() != flow {
			t.Errorf("applications reach %q instead of %q", w.os.now(), flow)
		}
		a.ask("filters.setCategory", set{"category": "trackers", "enabled": true})
		a.lacks("EXIT_ACTIVE")

		// The other profiles never promised every filter.
		a.addProfile("p2", set{"failureMode": "strict", "dnsPolicy": "local-filter"})
		a.ask("filters.setCategory", set{"category": "trackers", "enabled": false})
		a.wantOp(a.connect("p2"), "ok", "")
		a.lacks("EXIT_ACTIVE")
	})
}

// A list is damaged while the service is away. The connection comes back,
// because the rest of it protects, and it names the list.
func TestCombinedProtectionWithADamagedList(t *testing.T) {
	in(t, func(w *world) {
		w.combined()
		w.stop()
		damaged, err := filepath.Glob(filepath.Join(w.dir, "lists", "list-phishing-*"))
		if err != nil || len(damaged) != 1 {
			t.Fatalf("%v %v", damaged, err)
		}
		if err := os.WriteFile(damaged[0], []byte("nothing"), 0o600); err != nil {
			t.Fatal(err)
		}
		w.start()
		w.app(ann).lacks("DEGRADED FILTERS_INCOMPLETE", "filter-phishing")
	})
}

// Whoever goes on without a confirmed address reads that this is missing too.
func TestCombinedProtectionWithoutAnAddress(t *testing.T) {
	in(t, func(w *world) {
		a := w.combined()
		a.op(a.ask("connection.disconnect", set{}))
		w.says("", errSilent)
		a.wantOp(a.op(a.ask("connection.connect", set{"profileId": "all", "allowUnverifiedExitIp": true})), "ok", "")
		a.lacks("DEGRADED EXIT_IP_UNCONFIRMED", "confirmed-address")
		a.ask("filters.setCategory", set{"category": "ads", "enabled": false})
		a.lacks("DEGRADED EXIT_IP_UNCONFIRMED", "confirmed-address", "filter-ads")
	})
}

// At home the gateway filters. This computer believes what it says, and does not
// take silence for a yes.
func TestCombinedProtectionThroughTheGateway(t *testing.T) {
	in(t, func(w *world) {
		g := w.gateway()
		a := w.app(ann)
		a.watch(true)
		a.ask("preferences.patch", set{"exitIpVerifierUrl": service})
		g.mu.Lock()
		g.expect = addr(ofExit)
		g.mu.Unlock()
		a.addProfile("all", set{"routingMode": "GATEWAY_EXIT", "dnsPolicy": "gateway", "gatewayId": "g1", "preset": "combined", "failureMode": "strict"})
		a.wantOp(a.connect("all"), "ok", "")
		a.lacks("DEGRADED FILTERS_NOT_KNOWN", "gateway-filters")
		for _, c := range []struct {
			state   string
			filters []string
			missing []string
		}{
			{"EXIT_ACTIVE", []string{"ads", "trackers", "phishing", "malware"}, nil},
			{"DEGRADED FILTERS_INCOMPLETE", []string{"malware", "ads", "trackers"}, []string{"filter-phishing"}},
			{"DEGRADED FILTERS_INCOMPLETE", []string{}, []string{"filter-malware", "filter-phishing", "filter-trackers", "filter-ads"}},
		} {
			g.mu.Lock()
			g.filters = c.filters
			g.mu.Unlock()
			g.host.(agentapi.Rechecker).Recheck()
			a.lacks(c.state, c.missing...)
		}
	})
}
