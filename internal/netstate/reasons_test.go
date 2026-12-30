package netstate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// rulesets are all the kinds of rules that this package writes.
func rulesets() map[string]string {
	v := testView()
	one := testView()
	one.Host.LANIface = one.Host.WANIface
	shared := testView()
	shared.Host.Dedicated = false
	server := testView()
	server.Host.Role, server.Host.LANIface = RoleExit, ""
	server.Policy = DefaultPolicy(RoleExit, nil)
	return map[string]string{"gateway": v.Main(), "one card": one.Main(), "shared": shared.Main(), "exit": server.Main(), "namespace": v.Namespace(v.Exits["ex-1"])}
}

// Whoever reads the rules finds a name and a reason at every refusal, and each
// of them is held by a test of the rules and by one that sends packets.
func TestEveryRefusalHasANameAReasonAndATest(t *testing.T) {
	verdict := regexp.MustCompile(`(^|\s)(drop|reject|goto refuse)(\s|$)`)
	seen := map[string]bool{}
	for kind, rules := range rulesets() {
		in := ""
		for _, l := range strings.Split(rules, "\n") {
			l = strings.TrimSpace(l)
			if name, ok := strings.CutPrefix(l, "chain "); ok {
				in = strings.TrimSuffix(name, " {")
			}
			if in == "refuse" || strings.HasPrefix(l, "type ") || !verdict.MatchString(l) {
				continue
			}
			found := false
			for _, r := range Reasons {
				if strings.Contains(l, "counter name "+r.Name+" ") && strings.HasSuffix(l, ` comment "`+r.Why+`"`) {
					found, seen[r.Name] = true, true
				}
			}
			if !found {
				t.Errorf("%s, chain %s refuses without a name and a reason: %s", kind, in, l)
			}
		}
	}
	tests := ""
	own, _ := filepath.Glob("*_test.go")
	for _, f := range append(own, "../../tools/lab-gateway/run.py") {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		tests += string(b)
	}
	for _, r := range Reasons {
		if !seen[r.Name] {
			t.Errorf("no rule refuses as %s", r.Name)
		}
		if len(r.Why) == 0 || len(r.Why) > 100 || strings.ContainsAny(r.Why, "\"\n") {
			t.Errorf("%s: nft takes no such comment: %q", r.Name, r.Why)
		}
		rules, packets := false, false
		for _, name := range r.Tests {
			switch {
			case strings.Contains(tests, "\nfunc "+name+"(t *testing.T)"):
				rules = true
			case regexp.MustCompile(`(?m)^@test\(.*\)\ndef ` + name + `\(`).MatchString(tests):
				packets = true
			default:
				t.Errorf("%s: there is no test %s", r.Name, name)
			}
		}
		if !rules || !packets {
			t.Errorf("%s needs a test of the rules and one with packets", r.Name)
		}
	}
}

func TestOnlyTheTunnelSpeaksForDevices(t *testing.T) {
	v := testView()
	r := v.Main()
	in := chain(t, r, "mark_in")
	for _, side := range []string{"ip saddr 10.83.100.0/24", "ip daddr 10.83.100.0/24", "ip6 saddr fd83:100::/64", "ip6 daddr fd83:100::/64"} {
		if !strings.Contains(in, `iifname != { "lo", "`+TunnelLink+`", "cavevpnr4" } `+side+" counter name drop_spoofed drop") {
			t.Errorf("another card may use %s:\n%s", side, in)
		}
	}
	device := chain(t, r, "mark_device")
	for _, own := range []string{"ip saddr != 10.83.100.0/24", "ip6 saddr != fd83:100::/64"} {
		if i := strings.Index(device, own+" counter name drop_spoofed drop"); i < 0 || i > strings.Index(device, "meta mark set") {
			t.Errorf("a device may use an address that is none of a device:\n%s", device)
		}
	}
}

func TestDevicesNeverReachEachOther(t *testing.T) {
	out := chain(t, testView().Main(), "device_out")
	stop, on := strings.Index(out, `oifname "`+TunnelLink+`" counter name drop_neighbour goto refuse`), strings.Index(out, "vmap")
	if stop < 0 || on < stop {
		t.Errorf("a path comes before the refusal:\n%s", out)
	}
}

func TestNamesGoThroughTheFilter(t *testing.T) {
	r := testView().Main()
	for _, name := range []string{"leave_1", "leave_2"} {
		leave := chain(t, r, name)
		stop := strings.Index(leave, "th dport { 53, 853 } counter name drop_dns goto refuse")
		// The last rule that lets anything through is the way out.
		if out := strings.LastIndex(leave, " accept"); stop < 0 || out < stop {
			t.Errorf("%s: another name service can be asked:\n%s", name, leave)
		}
	}
}
