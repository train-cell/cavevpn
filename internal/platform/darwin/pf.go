// Package darwin creates and guards tunnels on macOS.
//
// WireGuard runs inside the agent over a utun link. The guard is a set of PF
// rules in an anchor of our own, below the anchor that the stock ruleset
// already evaluates, so nobody's rules are replaced. Names go through the
// SystemConfiguration store.
//
// It has run on a hosted virtual Mac with macOS 26. What happened there, and what
// is still open, is in docs/adr/0002-macos-path.md.
package darwin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

const (
	// anchor sits below "com.apple/*", which /etc/pf.conf evaluates in
	// alphabetical order. The digits put it before Apple's own entries, so a
	// "quick" rule there cannot decide first.
	anchor = "com.apple/000.cavevpn"
	parent = "com.apple/*"

	// tunnelLink is fixed, so the guard can name it before it exists and a later
	// process recognises it. Ordinary programs take the lowest free number.
	tunnelLink = "utun4300"

	// DNSAccount runs the local resolver.
	DNSAccount = "_cavevpndns"

	labelPrefix = "cavevpn:"

	// joinFragments puts the pieces of a packet together before the rules look at
	// it. A piece has no port, so a rule could neither recognise an answer nor
	// refuse the start of a connection. PF takes no label here, so the beginning
	// is what shows that the line is ours.
	joinPrefix    = "scrub in on " + tunnelLink + " "
	joinFragments = joinPrefix + "inet all fragment reassemble"

	// remembers lets the answers of one connection in, and only on this link. An
	// exit forgets a silent UDP conversation after two or three minutes, so
	// nothing is gained by remembering it for longer here.
	remembers = " keep state (if-bound, udp.multiple 180)"
)

var errAnchor = errors.New("the main ruleset does not evaluate our anchor")

// renderPF writes the guard as PF rules.
//
// Three properties of PF shape the text. A packet that matches a state passes
// without looking at any rule, so nothing creates one except what goes into the
// tunnel, where the answers could not be told apart otherwise. TCP says itself
// whether a packet starts a connection. It gets no state, because one made in
// the middle of a connection, after the rules changed, would lack the window
// scale and stall it. "user" is ignored for every protocol except TCP and UDP,
// so a rule about a sender always names one of the two. And the first "quick"
// match decides, like in the policy.
func renderPF(g policy.Guard, accounts map[policy.Account]uint32, now time.Time) (string, error) {
	var b strings.Builder
	line := func(name, format string, a ...any) {
		fmt.Fprintf(&b, format+" label \"%s%s\"\n", append(a, labelPrefix, name)...)
	}
	if g.AnswersOnly {
		b.WriteString(joinFragments + "\n") // PF wants these before the filter rules
	}
	// Loopback first: "every link except the tunnel" would include it below, and
	// then the computer could not reach itself at its tunnel address.
	for _, first := range []bool{true, false} {
		if !first {
			for _, a := range g.Protect {
				line(policy.CounterGuard, "block drop out quick on ! %s %s from %s to any", tunnelLink, inet(a), a)
			}
		}
		for _, r := range g.Rules {
			if r.Link == policy.LinkInside {
				continue // no link is recognised as one here
			}
			if (r.Link == policy.LinkLoopback) != first || !r.Until.IsZero() && !now.Before(r.Until) {
				continue
			}
			if err := renderRule(line, r, accounts); err != nil {
				return "", err
			}
		}
	}
	if g.Block {
		line(policy.CounterGuard, "block drop out quick all")
	}
	if len(g.Protect) > 0 {
		line("loopback", "pass in quick on lo0 all no state")
	}
	for _, a := range g.Protect {
		line(policy.CounterArrival, "block drop in quick on ! %s %s from any to %s", tunnelLink, inet(a), a)
	}
	if g.AnswersOnly {
		renderArrivals(line, g.Protect)
	}
	return b.String(), nil
}

// renderArrivals writes what DecideArrival says about the tunnel. The answers to
// everything but TCP match a state and never get here. The same goes for virtual
// machines, because translating their addresses always makes one.
func renderArrivals(line func(string, string, ...any), own []netip.Addr) {
	line(policy.CounterArrival, "block drop in quick on %s proto tcp from any to any flags S/SA", tunnelLink)
	for _, a := range own {
		line("answers", "pass in quick on %s %s proto tcp from any to %s no state", tunnelLink, inet(a), a)
	}
	// Without a state for TCP, PF cannot see whether an error is about an open
	// connection. The kernel looks at that before it believes one.
	for _, t := range policy.ErrorsV4 {
		line("errors", "pass in quick on %s inet proto icmp from any to any icmp-type %d no state", tunnelLink, t)
	}
	for _, t := range policy.ErrorsV6 {
		line("errors", "pass in quick on %s inet6 proto icmp6 from any to any icmp6-type %d no state", tunnelLink, t)
	}
	line(policy.CounterArrival, "block drop in quick on %s all", tunnelLink)
}

func renderRule(line func(string, string, ...any), r policy.Rule, accounts map[policy.Account]uint32) error {
	action, label := "pass out quick", r.Name
	if !r.Accept {
		action, label = "block drop out quick", r.Counter
	}
	on := ""
	switch r.Link {
	case policy.LinkLoopback:
		on = " on lo0"
	case policy.LinkTunnel:
		on = " on " + tunnelLink
	case policy.LinkOutside:
		// The rules of the two other links must not match here by accident.
		on = " on ! " + tunnelLink
	default:
		return errors.New("a rule for a link that has no meaning here") // it would match every one
	}

	from := r.From
	if r.Transport {
		from = []policy.Account{policy.AccountAgent} // WireGuard runs inside the agent
	}
	users := []string{""}
	if len(from) > 0 {
		users = nil
		for _, a := range from {
			uid, ok := accounts[a]
			if !ok {
				if !r.Accept {
					return errors.New("a rule that blocks names an unknown account")
				}
				continue
			}
			users = append(users, fmt.Sprintf(" user %d", uid))
		}
	}

	protocols := []string{r.Protocol}
	switch {
	case r.Protocol != "":
	case len(from) > 0 || r.RemotePort != 0 || r.LocalPort != 0:
		protocols = []string{"udp", "tcp"}
	case r.Accept && r.Link == policy.LinkTunnel:
		protocols = []string{"tcp", ""} // the second one is for everything else
	}
	remotes := []netip.Prefix{{}}
	if len(r.Remote) > 0 {
		remotes = r.Remote
	}
	if len(r.ICMPTypes) > 0 && len(r.Remote) == 0 {
		// PF cannot compare the hop limit. These destinations never leave the
		// local link, which gives the same result.
		remotes = []netip.Prefix{netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff02::/16")}
	}
	for _, u := range users {
		for _, p := range protocols {
			for _, to := range remotes {
				s := action + on
				switch {
				case to.IsValid():
					s += " " + inet(to.Addr())
				case r.Family == policy.FamilyV4:
					s += " inet"
				case r.Family == policy.FamilyV6:
					s += " inet6"
				}
				if p != "" {
					s += " proto " + strings.Replace(p, "icmpv6", "icmp6", 1)
				}
				s += " from any"
				if r.LocalPort != 0 {
					s += " port " + strconv.Itoa(int(r.LocalPort))
				}
				if to.IsValid() {
					s += " to " + to.String()
				} else {
					s += " to any"
				}
				if r.RemotePort != 0 {
					s += " port " + strconv.Itoa(int(r.RemotePort))
				}
				s += u
				if len(r.ICMPTypes) > 0 {
					for _, t := range r.ICMPTypes {
						line(label, "%s icmp6-type %d no state", s, t)
					}
					continue
				}
				switch {
				case r.Accept && r.Link == policy.LinkTunnel && p != "tcp":
					s += remembers
				case r.Accept:
					s += " no state"
				}
				line(label, "%s", s)
			}
		}
	}
	return nil
}

func inet(a netip.Addr) string {
	if a.Is4() {
		return "inet"
	}
	return "inet6"
}

// mainEvaluates checks that the main ruleset really reaches our anchor. A guard
// in an anchor nobody evaluates would look fine and block nothing.
func mainEvaluates(rules string) error {
	for _, l := range strings.Split(rules, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "anchor ") && strings.Contains(l, `"`+parent+`"`) {
			f := strings.Fields(l)
			// Anything after the name except "all" narrows what the anchor sees.
			if len(f) == 2 || len(f) == 3 && f[2] == "all" {
				return nil
			}
			return errAnchor
		}
		// A quick rule before the anchor can decide first.
		if strings.Contains(l, " quick") {
			return errAnchor
		}
	}
	return errAnchor
}

var skipsLoopback = regexp.MustCompile(`(?m)^lo0\b.*\(skip\)`)

// parseLabels adds up the packet counters of "pfctl -s labels": label,
// evaluations, packets, and more numbers after that.
func parseLabels(out string) map[string]uint64 {
	sum := map[string]uint64{}
	for _, l := range strings.Split(out, "\n") {
		i := strings.LastIndex(l, labelPrefix)
		if i < 0 {
			continue
		}
		f := strings.Fields(l[i+len(labelPrefix):])
		if len(f) < 3 {
			continue
		}
		if n, err := strconv.ParseUint(f[2], 10, 64); err == nil {
			sum[f[0]] += n
		}
	}
	return sum
}

// parseToken reads the reference that "pfctl -E" hands out, or the number alone,
// as earlier versions kept it. PF stays on until every reference is given back,
// so somebody else's use is never cut off.
func parseToken(out string) string {
	if out = strings.TrimSpace(out); isNumber(out) {
		return out
	}
	for _, l := range strings.Split(out, "\n") {
		if name, value, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(name) == "Token" {
			if t := strings.TrimSpace(value); isNumber(t) {
				return t
			}
		}
	}
	return ""
}

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

// rulesDigest compares two listings of our anchor.
func rulesDigest(listing string) string {
	h := sha256.New()
	for _, l := range strings.Split(listing, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			fmt.Fprintln(h, l)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// nextExpiry is when the first exception of the plan ends.
func nextExpiry(p platform.Plan, now time.Time) time.Time {
	var next time.Time
	for _, l := range p.LAN {
		if l.ExpiresAt != nil && l.ExpiresAt.After(now) && (next.IsZero() || l.ExpiresAt.Before(next)) {
			next = *l.ExpiresAt
		}
	}
	return next
}
