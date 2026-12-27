// Package darwin creates and guards tunnels on macOS.
//
// WireGuard runs inside the agent over a utun link. The guard is a set of PF
// rules in an anchor of our own, below the anchor that the stock ruleset
// already evaluates, so nobody's rules are replaced. Names go through the
// SystemConfiguration store.
//
// This code compiles and its decisions are tested, but it has not been run
// against a real system yet.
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
)

var errAnchor = errors.New("the main ruleset does not evaluate our anchor")

// renderPF writes the guard as PF rules.
//
// Three properties of PF shape the text. A packet that matches a state passes
// without looking at any rule, so nothing here creates one. "user" is ignored
// for every protocol except TCP and UDP, so a rule about a sender always names
// one of the two. And the first "quick" match decides, like in the policy.
func renderPF(g policy.Guard, accounts map[policy.Account]uint32, now time.Time) (string, error) {
	var b strings.Builder
	line := func(name, format string, a ...any) {
		fmt.Fprintf(&b, format+" label \"%s%s\"\n", append(a, labelPrefix, name)...)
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
		line(policy.CounterGuard, "block drop in quick on ! %s %s from any to %s", tunnelLink, inet(a), a)
	}
	return b.String(), nil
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
	if r.Protocol == "" && (len(from) > 0 || r.RemotePort != 0 || r.LocalPort != 0) {
		protocols = []string{"udp", "tcp"}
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
				if r.Accept {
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

// parseToken reads the reference that "pfctl -E" hands out. PF stays on until
// every reference is given back, so somebody else's use is never cut off.
func parseToken(out string) string {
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
