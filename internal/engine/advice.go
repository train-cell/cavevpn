package engine

import (
	"slices"

	"github.com/train-cell/cavevpn/internal/advice"
	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/exits"
)

const comparedExits = 10 // more in one text help nobody

// adviceAsk explains the state or compares the exits. The rules answer at once.
func (e *Engine) adviceAsk(c *call) (*change, *agentapi.Error) {
	var req contracts.AdviceAskRequest
	if err := c.read(&req); err != nil {
		return nil, err
	}
	out := contracts.AdviceAskResponse{AdviceID: randomID("advice"), ExitIDs: []string{}, ReasonCode: ptr("MODEL_OFF")}
	f := factsOf(e.current().snap)
	if req.Topic == advice.Exits {
		var err *agentapi.Error
		if f, out.ExitIDs, err = e.compare(c, val(req.ProfileID)); err != nil {
			return nil, err
		}
		if len(f.Exits) == 0 {
			out.ReasonCode = ptr("NO_SAFE_EXIT")
		}
	}
	out.Rules = f.Rules(req.Language)
	return &change{result: out}, nil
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
