package netstate

import (
	"regexp"
	"slices"
)

// Reason belongs to one name under which the built-in rules refuse packets. The
// name is a counter, so the owner sees it with its number. Tests are the ones
// that hold the rules to it: functions of this package, and scenarios of
// tools/lab-gateway/run.py that send such packets.
type Reason struct {
	Name, Why string
	Tests     []string
}

// Reasons are in the order in which a packet meets them. No setting switches one
// off. Local access that the owner opened comes before "drop_private" and
// nothing else, and it opens one service of one machine.
var Reasons = []Reason{
	{"drop_spoofed", "nobody but a device uses the address of a device, and a device uses no other", []string{"TestOnlyTheTunnelSpeaksForDevices", "boundaries"}},
	{"drop_neighbour", "devices do not reach each other", []string{"TestDevicesNeverReachEachOther", "boundaries"}},
	{"drop_closed", "a path without proof passes nothing and is not replaced", []string{"TestAClosedPathAnswersNobodyOutside", "exit_fails"}},
	{"drop_private", "a device reaches nothing at home that the owner did not open", []string{"TestOneCardIsTheHouseAndTheInternet", "local_access"}},
	{"drop_dns", "names go through the filter of the path or not at all", []string{"TestNamesGoThroughTheFilter", "names"}},
	{"drop_input", "the gateway itself answers only what it is there for", []string{"TestWireGuardPortFacesTheRightWay", "boundaries"}},
	{"drop_other", "what no rule allows does not pass", []string{"TestMainRulesSeparateProfiles", "boundaries"}},
}

// Counters exist in every ruleset. They count refused packets, which are mostly
// ordinary background noise and never "attacks".
var Counters = func() (names []string) {
	for _, r := range Reasons {
		names = append(names, r.Name)
	}
	return names
}()

var refusal = regexp.MustCompile(`counter name (\w+) (drop|goto refuse)$`)

// explained puts the reason into a rule that refuses something, so that
// somebody who reads the rules with nft finds it there.
func explained(rule string) string {
	m := refusal.FindStringSubmatch(rule)
	if m == nil {
		return rule
	}
	i := slices.IndexFunc(Reasons, func(r Reason) bool { return r.Name == m[1] })
	return rule + ` comment "` + Reasons[i].Why + `"`
}
