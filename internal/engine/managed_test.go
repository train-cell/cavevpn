package engine

import (
	"errors"
	"strings"
	"testing"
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
