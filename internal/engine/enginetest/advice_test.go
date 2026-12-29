package enginetest

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
)

func TestAdviceWithoutAModel(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(set{"failureMode": "strict"})
		off := a.ask("advice.ask", set{"topic": "state", "language": "en"})
		if off["rules"] != "There is no active connection." || off["waiting"] != false || off["reasonCode"] != "MODEL_OFF" {
			t.Errorf("switched off: %v", off)
		}
		a.connect("p1")
		a.until("EXIT_ACTIVE")
		if r := a.ask("advice.ask", set{"topic": "state", "language": "el"}); !strings.HasPrefix(r["rules"].(string), "Υπάρχει σύνδεση με έξοδο VPN.") {
			t.Errorf("connected: %v", r)
		}
		before := a.snap()
		other := a.addExit("Zürich secret name", "198.51.100.9:51820")
		r := a.ask("advice.ask", set{"topic": "exits", "language": "en"})
		ids := r["exitIds"].([]any)
		text := r["rules"].(string)
		if len(ids) != 2 || !slices.Contains(ids, any(x)) || !slices.Contains(ids, any(other)) || !strings.Contains(text, "Exit 2: ") {
			t.Errorf("both exits: %v", r)
		}
		for _, private := range []string{"Zürich", "198.51.100", x, other} {
			if strings.Contains(text, private) {
				t.Errorf("%q in the text:\n%s", private, text)
			}
		}
		if after := a.snap(); after.State != before.State || after.Generation != before.Generation {
			t.Errorf("asking changed the connection: %s", after.State)
		}
	})
}

// An exit that the profile refuses must not be recommended.
func TestAdviceComparesOnlyWhatFits(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		other := a.addExit("other", "198.51.100.9:51820")
		a.addProfile("p2", set{"allowedExitIds": []string{other}, "preferredExitId": nil})
		r := a.ask("advice.ask", set{"topic": "exits", "language": "en", "profileId": "p2"})
		if ids := r["exitIds"].([]any); len(ids) != 1 || ids[0] != any(other) {
			t.Errorf("compared %v, %s is not allowed", ids, x)
		}
		a.addProfile("p3", set{"allowedExitIds": []string{other}, "preferredExitId": nil, "blockWithoutExitIp": true})
		r = a.ask("advice.ask", set{"topic": "exits", "language": "en", "profileId": "p3"})
		if len(r["exitIds"].([]any)) != 0 || r["reasonCode"] != "NO_SAFE_EXIT" || !strings.Contains(r["rules"].(string), "No exit meets the profile.") {
			t.Errorf("nothing fits: %v", r)
		}
		a.refused("advice.ask", set{"topic": "exits", "language": "en", "profileId": "nobody"}, "NOT_FOUND")
		if b := w.app(bob); len(b.ask("advice.ask", set{"topic": "exits", "language": "en"})["exitIds"].([]any)) != 0 {
			t.Error("somebody else's exits are compared")
		}
	})
}

func ptr[T any](v T) *T { return &v }

func val(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *app) modelOn() {
	a.w.t.Helper()
	a.ask("preferences.patch", set{"localModelUrl": "http://127.0.0.1:11434", "localModelName": "small:1b"})
}

func (w *world) modelSays(text string, after time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.model = func(ctx context.Context) (string, error) {
		select {
		case <-time.After(after):
			return text, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// answered waits for the model and returns what the app was told.
func (a *app) answered(d time.Duration) (out []contracts.AdviceAnsweredEvent) {
	a.w.t.Helper()
	time.Sleep(d)
	synctest.Wait()
	for _, b := range a.events("advice.answered") {
		var one contracts.AdviceAnsweredEvent
		if err := json.Unmarshal(b, &one); err != nil {
			a.w.t.Fatal(err)
		}
		out = append(out, one)
	}
	return out
}

func TestAdviceOfAModel(t *testing.T) {
	in(t, func(w *world) {
		a, x := w.ready(nil)
		a.addExit("Zürich secret name", "198.51.100.9:51820")
		a.watch(true)
		about := set{"topic": "state", "language": "en"}
		w.modelSays("STATE OFF\nNo tunnel is open. Connect when you want one.", 20*time.Second)

		// One of the two settings alone asks nobody.
		a.ask("preferences.patch", set{"localModelUrl": "http://127.0.0.1:11434"})
		if r := a.ask("advice.ask", about); r["reasonCode"] != "MODEL_OFF" || len(w.prompts) != 0 {
			t.Errorf("without a name: %v, asked %d times", r, len(w.prompts))
		}
		a.modelOn()
		time.Sleep(time.Hour)
		if len(w.prompts) != 0 {
			t.Error("the model was asked although nobody asked")
		}

		before := a.snap()
		r := a.ask("advice.ask", about)
		if r["waiting"] != true || r["reasonCode"] != nil || r["rules"] != "There is no active connection." {
			t.Errorf("answer at once: %v", r)
		}
		if two := a.ask("advice.ask", about); two["waiting"] != false || two["reasonCode"] != "BUSY" || two["rules"] != r["rules"] {
			t.Errorf("second question: %v", two)
		}
		got := a.answered(21 * time.Second)
		if len(got) != 1 || got[0].AdviceID != r["adviceId"] || got[0].Text == nil || *got[0].Text != "No tunnel is open. Connect when you want one." || *got[0].Model != "small:1b" || got[0].ReasonCode != nil {
			t.Fatalf("answer of the model: %+v", got)
		}
		if after := a.snap(); after.Revision != before.Revision || after.Generation != before.Generation || after.State != before.State {
			t.Error("a question changed something")
		}

		w.modelSays("FASTEST unknown\nMeasure them first.", time.Second)
		a.ask("advice.ask", set{"topic": "exits", "language": "el"})
		if got = a.answered(2 * time.Second); len(got) != 2 || got[1].Text == nil {
			t.Fatalf("comparison: %+v", got)
		}
		for _, p := range w.prompts {
			if !strings.HasPrefix(p, "http://127.0.0.1:11434 small:1b\n") {
				t.Errorf("asked elsewhere: %s", p)
			}
			for _, private := range []string{"Zürich", "secret", "198.51.100", x, "prof", ann, "exit-"} {
				if strings.Contains(p, private) {
					t.Errorf("the model learned %q:\n%s", private, p)
				}
			}
		}
		if len(w.prompts) != 2 {
			t.Errorf("asked %d times", len(w.prompts))
		}
		// Neither the question nor the answer is kept, also not in the log.
		w.nowhere("No tunnel is open", "Measure them first", "FASTEST unknown", "There is no active connection")
		w.stop()
		w.nowhere("No tunnel is open", "Measure them first", "FASTEST unknown", "There is no active connection")
		w.start()
	})
}

func TestModelThatIsWrong(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(set{"failureMode": "strict"})
		a.watch(true)
		a.modelOn()
		a.connect("p1")
		a.until("EXIT_ACTIVE")
		around := w.around()
		about := set{"topic": "state", "language": "en"}
		for i, c := range []struct {
			name, says string
			after      time.Duration
			want       string
		}{
			{"gives orders", "STATE EXIT_ACTIVE\nRun sudo cavevpn recover now.", 0, "MODEL_ANSWER_UNUSABLE"},
			{"answers with a command of ours", `{"command":"connection.disconnect","payload":{"keepFilters":false}}`, 0, "MODEL_ANSWER_UNUSABLE"},
			{"lies about the state", "STATE OFF\nNothing is on.", 0, "MODEL_ANSWER_UNUSABLE"},
			{"hangs", "", 24 * time.Hour, "MODEL_TOO_SLOW"},
			{"is not there", "", -1, "MODEL_UNREACHABLE"},
		} {
			w.modelSays(c.says, c.after)
			if c.after < 0 {
				w.mu.Lock()
				w.model = nil
				w.mu.Unlock()
			}
			r := a.ask("advice.ask", about)
			got := a.answered(61 * time.Second)
			if len(got) != i+1 {
				t.Fatalf("%s: %d answers", c.name, len(got))
			}
			if g := got[i]; !strings.HasPrefix(r["rules"].(string), "Connected to a VPN exit.") || g.Text != nil || g.Model != nil || val(g.ReasonCode) != c.want {
				t.Errorf("%s: %v, then %+v", c.name, r, g)
			}
		}
		if s := a.snap(); s.State != "EXIT_ACTIVE" || !slices.Equal(w.around(), around) {
			t.Errorf("the model changed the connection: %s", s.State)
		}
	})
}

// A text about a state that is over would say the opposite of the window.
func TestAnswerAboutAnOldState(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.watch(true)
		a.modelOn()
		w.modelSays("STATE OFF\nNo tunnel is open.", 30*time.Second)
		a.ask("advice.ask", set{"topic": "state", "language": "en"})
		a.connect("p1")
		a.until("EXIT_ACTIVE")
		if got := a.answered(31 * time.Second); len(got) != 1 || got[0].Text != nil || val(got[0].ReasonCode) != "MODEL_ANSWER_UNUSABLE" {
			t.Errorf("%+v", got)
		}
	})
}

// Switching the model off ends a question that is on its way.
func TestModelSwitchedOffWhileItWorks(t *testing.T) {
	in(t, func(w *world) {
		a, _ := w.ready(nil)
		a.watch(true)
		a.modelOn()
		w.modelSays("STATE OFF\nNo tunnel is open.", 30*time.Second)
		a.ask("advice.ask", set{"topic": "state", "language": "en"})
		time.Sleep(time.Second)
		a.ask("preferences.patch", set{"localModelUrl": nil})
		if got := a.answered(0); len(got) != 1 || got[0].Text != nil || val(got[0].ReasonCode) != "MODEL_OFF" {
			t.Errorf("%+v", got)
		}
		if r := a.ask("advice.ask", set{"topic": "state", "language": "en"}); r["reasonCode"] != "MODEL_OFF" {
			t.Errorf("afterwards: %v", r)
		}
	})
}

// The numbers of the session come from the measurements, as totals.
func TestModelGetsTheTotalsOfTheSession(t *testing.T) {
	in(t, func(w *world) {
		w.modules = []agentapi.Module{&module{name: "telemetry", handlers: map[string]agentapi.Handler{"metrics.summary": func(context.Context, agentapi.Call) (any, *agentapi.Error) {
			s := contracts.MetricSummary{Window: "session", ResolutionSeconds: 5, Series: []contracts.MetricSummarySeriesItem{}, Events: []contracts.MetricSummaryEventsItem{}}
			s.DNS = contracts.MetricSummaryDNS{Queries: ptr(int64(1204)), Blocked: ptr(int64(77)), Available: true}
			s.Latency = contracts.MetricSummaryLatency{P50Ms: ptr(20.4), P95Ms: ptr(61.0), SampleCount: 90, Enough: true}
			return s, nil
		}}}}
		a, _ := w.ready(nil)
		a.watch(true)
		a.modelOn()
		w.modelSays("STATE OFF\nThere were 1,204 questions and 77 were blocked.", 0)
		a.ask("advice.ask", set{"topic": "state", "language": "en"})
		if got := a.answered(time.Second); len(got) != 1 || got[0].Text == nil {
			t.Fatalf("%+v", got)
		}
		if !strings.Contains(w.prompts[0], `"dnsBlocked":77`) || !strings.Contains(w.prompts[0], `"latencyMedianMs":20`) {
			t.Error(w.prompts[0])
		}
	})
}
