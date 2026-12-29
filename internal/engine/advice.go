package engine

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/train-cell/cavevpn/internal/advice"
	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/exits"
)

const (
	comparedExits = 10               // more in one text help nobody
	modelLimit    = 60 * time.Second // a small model on a slow computer needs most of it
)

// adviceAsk explains the state or compares the exits. The rules answer at once.
// A model answers later, with an event, and only when the person set one.
func (e *Engine) adviceAsk(c *call) (*change, *agentapi.Error) {
	var req contracts.AdviceAskRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	out := contracts.AdviceAskResponse{AdviceID: randomID("advice"), ExitIDs: []string{}}
	f := factsOf(e.current().snap)
	if req.Topic == advice.Exits {
		var err *agentapi.Error
		if f, out.ExitIDs, err = e.compare(c, val(req.ProfileID)); err != nil {
			return nil, err
		}
		if len(f.Exits) == 0 {
			out.ReasonCode = ptr("NO_SAFE_EXIT")
		}
	} else {
		f.Numbers = e.sessionNumbers(c)
	}
	out.Rules = f.Rules(req.Language)
	if out.ReasonCode == nil {
		out.ReasonCode = opt(e.askModel(c.who.UID, out.AdviceID, f, req.Language))
		out.Waiting = out.ReasonCode == nil
	}
	return &change{result: out}, nil
}

// localModel is the program one account has chosen. It belongs to that account
// alone: whoever chooses it gets the facts about the exits of the one who asks,
// and writes the text that person reads.
type localModel struct {
	URL  *string `json:"url"`
	Name *string `json:"name"`
}

// modelUse is what one account has going on with its model.
type modelUse struct {
	asking  atomic.Bool // one question at a time
	setting consent     // ends that question when the setting changes
}

type modelUses struct {
	mu sync.Mutex
	by map[string]*modelUse
}

func (m *modelUses) of(uid string) *modelUse {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.by == nil {
		m.by = map[string]*modelUse{}
	}
	if m.by[uid] == nil {
		m.by[uid] = &modelUse{}
	}
	return m.by[uid]
}

// askModel starts one question, or says why it does not. Nothing of it is
// stored, and nothing the model says is ever read as an instruction.
func (e *Engine) askModel(uid, id string, f advice.Facts, lang string) string {
	use := e.models.of(uid)
	if use.asking.Swap(true) {
		return "BUSY"
	}
	ctx, cancel := context.WithTimeout(e.ctx, modelLimit)
	// Watch first and look at the setting afterwards. The other way round, one
	// that is cleared in between would still send the question.
	stop := use.setting.watch(cancel)
	end := func() { stop(); cancel(); use.asking.Store(false) }
	url, name := e.localModel(uid)
	if url == "" || name == "" {
		end()
		return "MODEL_OFF"
	}
	e.bg(func() {
		out := contracts.AdviceAnsweredEvent{AdviceID: id}
		answer, err := e.o.Complete(ctx, url, name, f.Messages(lang))
		text, ok := f.Accept(answer)
		now, nowName := e.localModel(uid)
		switch {
		case e.ctx.Err() != nil:
			end()
			return
		case now != url || nowName != name:
			out.ReasonCode = ptr("MODEL_OFF") // the one that was asked is not wanted any more
		case errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil:
			out.ReasonCode = ptr("MODEL_TOO_SLOW")
		case err != nil:
			out.ReasonCode = ptr("MODEL_UNREACHABLE")
		case !ok || f.Topic == advice.State && !f.Same(factsOf(e.current().snap)):
			out.ReasonCode = ptr("MODEL_ANSWER_UNUSABLE") // or it explains what is over by now
		default:
			out.Text, out.Model = &text, &name
		}
		end() // whoever sees the answer may ask again at once
		e.mu.Lock()
		e.publish(nil, "advice.answered", personal(func(to string) any {
			if to != uid {
				return nil
			}
			return out
		}))
		e.mu.Unlock()
	})
	return ""
}

func (e *Engine) localModel(uid string) (url, name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	own := e.m.ownModels[uid]
	return val(own.URL), val(own.Name)
}

// prefsOf are the preferences as one account sees them.
func (m *model) prefsOf(uid string) contracts.Preferences {
	p, own := m.prefs, m.ownModels[uid]
	p.LocalModelURL, p.LocalModelName = own.URL, own.Name
	return p
}

// sessionNumbers are totals of this session, as the measurements page shows
// them. Without that module there are none.
func (e *Engine) sessionNumbers(c *call) (out []advice.Number) {
	const from = "metrics.summary"
	if e.modules[from] == nil {
		return nil
	}
	v, err := e.module(&call{ctx: c.ctx, who: c.who, name: from, raw: json.RawMessage(`{"window":"session"}`)})
	s, ok := v.(contracts.MetricSummary)
	if err != nil || !ok {
		return nil
	}
	if s.Latency.Enough && s.Latency.P50Ms != nil && s.Latency.P95Ms != nil {
		out = append(out, advice.Number{Name: "latencyMedianMs", Value: int64(math.Round(*s.Latency.P50Ms))}, advice.Number{Name: "latencySlowestTwentiethMs", Value: int64(math.Round(*s.Latency.P95Ms))})
	}
	if s.DNS.Available && s.DNS.Queries != nil && s.DNS.Blocked != nil {
		out = append(out, advice.Number{Name: "dnsQuestions", Value: *s.DNS.Queries}, advice.Number{Name: "dnsBlocked", Value: *s.DNS.Blocked})
	}
	return out
}

func factsOf(s contracts.Snapshot) advice.Facts {
	f := advice.Facts{Topic: advice.State, State: s.State, Reason: val(s.ReasonCode)}
	for _, x := range s.Evidence {
		f.Checks = append(f.Checks, advice.Check{Name: x.Check, Status: x.Status, Reason: val(x.ReasonCode)})
	}
	return f
}

// compare lists the exits that a profile accepts. The ones that it does not
// accept are never compared, or a text could recommend them.
func (e *Engine) compare(c *call, profile string) (f advice.Facts, ids []string, err *agentapi.Error) {
	f.Topic, ids = advice.Exits, []string{}
	var need exits.Need
	if profile != "" {
		p, err := e.ownProfile(c, profile)
		if err != nil {
			return f, ids, err
		}
		if p.RoutingMode != ModeDirect {
			return f, ids, because("INVALID_REQUEST", "ROUTE_HAS_NO_EXIT")
		}
		need = needOf(p)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	options := slices.DeleteFunc(e.m.options(e.now()), func(o exits.Option) bool { return !mine(e.m.exits[o.ID].Owner, c.who) })
	fit := slices.DeleteFunc(slices.Clone(options), func(o exits.Option) bool { return len(need.Fits(o)) > 0 })
	if len(fit) == 0 {
		_, f.Missing = need.Choose(options)
		return f, ids, nil
	}
	places := exits.Rank(fit)
	place := func(o exits.Option) int {
		switch p := places[o.ID]; {
		case p.Position > 0:
			return p.Position
		case o.Down:
			return 1 << 20
		}
		return 1 << 10
	}
	slices.SortStableFunc(fit, func(a, b exits.Option) int { return place(a) - place(b) })
	f.More = max(len(fit)-comparedExits, 0)
	for _, o := range fit[:len(fit)-f.More] {
		x := e.showExit(e.m.exits[o.ID], places, nil)
		one := advice.Exit{Rank: places[o.ID].Reason, V4: slices.Contains(o.Families, "ipv4"), V6: slices.Contains(o.Families, "ipv6"), IP: x.ExitIPStatus, InUse: o.InUse}
		if d, ok := exits.Median(o.Samples); ok {
			one.Ms = max(d.Milliseconds(), 1)
		}
		f.Exits, ids = append(f.Exits, one), append(ids, o.ID)
	}
	return f, ids, nil
}
