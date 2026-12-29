package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/contracts"
)

func TestReadManaged(t *testing.T) {
	const good = `{"displayName":"Office","routingMode":"DIRECT","dnsPolicy":"local-filter","failureMode":"strict","blockWithoutExitIp":true}`
	p, err := ReadManaged(strings.NewReader(good))
	if err != nil || p.DisplayName != "Office" || p.Managed == nil || !*p.Managed || p.LanAccess || p.Preset != "none" || !*p.BlockWithoutExitIP || len(p.AllowedExitIDs) != 0 || p.PreferredExitID != nil {
		t.Fatalf("%+v, %v", p, err)
	}
	change := func(old, new string) string { return strings.Replace(good, old, new, 1) }
	for name, c := range map[string]struct{ file, field, rule string }{
		"no JSON":            {"displayName: Office", "", ""},
		"nothing":            {"", "", ""},
		"more than one":      {good + good, "", ""},
		"a list":             {"[" + good + "]", "", ""},
		"far too long":       {change("Office", strings.Repeat("a", maxManaged)), "", ""},
		"no name":            {change("Office", " "), "displayName", ""},
		"no failure mode":    {change(`"failureMode":"strict",`, ""), "failureMode", ""},
		"unknown value":      {change("strict", "stritc"), "failureMode", ""},
		"wrong type":         {change("true", `"true"`), "blockWithoutExitIp", ""},
		"null":               {change("true", "null"), "blockWithoutExitIp", ""},
		"other letters":      {change("}", `,"FailureMode":"manual"}`), "FailureMode", ""},
		"an exit":            {change("}", `,"allowedExitIds":["exit-1"]}`), "allowedExitIds", ""},
		"a gateway":          {change("DIRECT", "HOME_GATEWAY"), "routingMode", ""},
		"strict without VPN": {change("DIRECT", "LOCAL_FILTER"), "failureMode", "STRICT_NEEDS_TUNNEL"},
		"combined with LAN":  {change("}", `,"preset":"combined","lanAccess":true}`), "lanAccess", "COMBINED_HAS_NO_LAN"},
	} {
		p, err := ReadManaged(strings.NewReader(c.file))
		var wrong *ManagedError
		if p != nil || !errors.As(err, &wrong) || wrong.Field != c.field || wrong.Rule != c.rule {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
}

// What nobody confirmed is not returned to when it protects less than what was
// there before, in any of the settings that an administrator can set a limit for.
func TestLessThan(t *testing.T) {
	yes := true
	base := contracts.Profile{RoutingMode: ModeDirect, DNSPolicy: "tunnel", FailureMode: "manual"}
	with := func(change func(p *contracts.Profile)) target {
		p := base
		change(&p)
		return target{profile: p}
	}
	home := func(ids ...string) func(p *contracts.Profile) {
		return func(p *contracts.Profile) { p.LanAccess, p.AutoConnect.TrustedNetworkIDs = true, ids }
	}
	for name, c := range map[string]struct{ less, more target }{
		"strict":              {with(func(*contracts.Profile) {}), with(func(p *contracts.Profile) { p.FailureMode = "strict" })},
		"a confirmed address": {with(func(*contracts.Profile) {}), with(func(p *contracts.Profile) { p.BlockWithoutExitIP = &yes })},
		"combined":            {with(func(*contracts.Profile) {}), with(func(p *contracts.Profile) { p.Preset = "combined" })},
		"names filtered here": {with(func(*contracts.Profile) {}), with(func(p *contracts.Profile) { p.DNSPolicy = "local-filter" })},
		"an exit, not home":   {with(func(p *contracts.Profile) { p.RoutingMode = ModeHome }), with(func(*contracts.Profile) {})},
		"a VPN":               {with(func(p *contracts.Profile) { p.RoutingMode = profileFilters }), with(func(*contracts.Profile) {})},
		"no local network":    {with(home("one")), with(func(*contracts.Profile) {})},
		"one trusted network": {with(home("one", "two")), with(home("one"))},
	} {
		if !lessThan(c.less, c.more) || lessThan(c.more, c.less) || lessThan(c.more, c.more) {
			t.Errorf("%s: %v, the other way %v", name, lessThan(c.less, c.more), lessThan(c.more, c.less))
		}
	}
}
