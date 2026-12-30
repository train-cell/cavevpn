package engine

import (
	"slices"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/storage"
)

// What a profile does on the network of now.
const (
	hereByHand  = "HERE_ONLY_BY_HAND"
	hereSignIn  = "HERE_WHEN_YOU_SIGN_IN"
	hereNoWifi  = "HERE_NO_WIFI"
	hereTrusted = "HERE_TRUSTED"
	hereBattery = "HERE_ON_BATTERY"
	hereEnded   = "HERE_ENDED_BY_YOU"
	hereItself  = "HERE_BY_ITSELF"

	herePortalFirst  = "HERE_PORTAL_FIRST"
	herePortalClosed = "HERE_PORTAL_CLOSED"

	hereLanOpen   = "HERE_LAN_OPEN"
	hereLanClosed = "HERE_LAN_CLOSED"
	hereLanNever  = "HERE_LAN_NEVER"
)

// here answers what will happen on this network, before a profile is kept: when
// it connects, what becomes of the devices around, and what it lacks to work at
// all. It asks the same rules that decide later, so both say the same.
func (e *Engine) here(p *storage.Profile) *contracts.ChangePreviewHere {
	n := e.network()
	e.mu.Lock()
	ended := e.jobs.quiet && e.m.f.phase == phaseIdle
	e.mu.Unlock()
	a, known := p.AutoConnect, n.ID != "" && slices.Contains(p.AutoConnect.TrustedNetworkIDs, n.ID)
	out := &contracts.ChangePreviewHere{Notes: []string{}}
	say := func(code string) { out.Notes = append(out.Notes, code) }
	switch {
	case !a.OnUntrustedWifi && a.OnLogin:
		say(hereSignIn)
	case !a.OnUntrustedWifi:
		say(hereByHand)
	case n.Kind != "wifi":
		say(hereNoWifi)
	case !untrusted(n, true)(p):
		say(hereTrusted)
	case a.OnlyOnAcPower && n.OnBattery != nil && *n.OnBattery:
		say(hereBattery)
	case ended:
		say(hereEnded)
	default:
		say(hereItself)
	}
	t := target{profile: p.Profile}
	if e.portal() && t.mode() != ModeFilters {
		if t.strict() {
			say(herePortalClosed)
		} else {
			say(herePortalFirst)
		}
	}
	switch {
	case t.mode() == ModeFilters: // it stops no traffic
	case t.combined(): // and no rule changes that
		say(hereLanNever)
	case p.LanAccess && known:
		say(hereLanOpen)
	default:
		say(hereLanClosed)
	}
	if _, err := e.aim(p, "", false); err != nil {
		out.Missing, _ = err.Params["missing"].([]string)
	}
	return out
}
