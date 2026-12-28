package dns

import (
	"strings"
	"time"
)

// Categories in the order they are checked. The first ones can never be
// switched off by an exception for the last two.
const (
	Malware  = "malware"
	Phishing = "phishing"
	Personal = "personal"
	Trackers = "trackers"
	Ads      = "ads"
)

// Order lists all categories from the most to the least important one.
var Order = [...]string{Malware, Phishing, Personal, Trackers, Ads}

// Exempt reports whether an exception may cover the category.
func Exempt(category string) bool { return category == Trackers || category == Ads }

// Names of the built-in check. The first resolves only if the resolver behind
// the relay answers, the second must be blocked.
const (
	CheckAllowed = "allowed.check.cavevpn.invalid"
	CheckBlocked = "blocked.check.cavevpn.invalid"
	// CheckCategory is the category of the built-in blocked name. It is never
	// counted and never shown.
	CheckCategory = "check"
)

// Exception lets one name through for a while.
type Exception struct {
	ID     string
	Domain string // normalized
	Below  bool
	// Categories the exception covers: trackers, ads or both.
	Categories []string
	// Until ends the exception. It is over as soon as either the wall clock or
	// the running time says so: setting the clock back does not prolong it, and
	// neither does a night in standby, which running time may not count.
	Until time.Time
}

func (e *Exception) over(now time.Time) bool {
	return !now.Before(e.Until) || !now.Round(0).Before(e.Until.Round(0))
}

type exception struct {
	key   []byte
	below bool
	cats  [len(Order)]bool
	src   *Exception
}

// Policy is one immutable set of rules. A change makes a new Policy that shares
// the lists that stayed the same.
type Policy struct {
	lists      [len(Order)]*Index
	exceptions []exception
	check      []byte
}

// NewPolicy combines the lists that are switched on with the exceptions.
func NewPolicy(lists map[string]*Index, exceptions []Exception) *Policy {
	p := &Policy{check: AppendKey(nil, CheckBlocked)}
	for i, c := range Order {
		p.lists[i] = lists[c]
	}
	for i := range exceptions {
		e := exception{key: AppendKey(nil, exceptions[i].Domain), below: exceptions[i].Below, src: &exceptions[i]}
		for _, name := range exceptions[i].Categories {
			for c, o := range Order {
				e.cats[c] = e.cats[c] || o == name && Exempt(name)
			}
		}
		p.exceptions = append(p.exceptions, e)
	}
	return p
}

// Verdict is the decision for one name.
type Verdict struct {
	Blocked  bool
	Category string // of the rule that matched, also when it was let through
	list     *Index
	rule     int
	// Exception let the name through.
	Exception *Exception
	// Powerless is an active exception that could not help, because a category
	// blocks the name that no exception covers.
	Powerless *Exception
}

// Rule names the rule that matched.
func (v Verdict) Rule() (name string, below, ok bool) {
	if v.Category == CheckCategory {
		return CheckBlocked, false, true
	}
	if v.list == nil {
		return "", false, false
	}
	name, below = v.list.Rule(v.rule)
	return name, below, true
}

// Decide checks a name a program asked for.
func (p *Policy) Decide(key []byte, now time.Time) Verdict { return p.decide(key, nil, now) }

// DecideRedirect checks a name that an answer points to. An exception for the
// name that was asked also covers where it leads, because otherwise it would
// not open the page the person wanted.
func (p *Policy) DecideRedirect(target, asked []byte, now time.Time) Verdict {
	return p.decide(target, asked, now)
}

func (p *Policy) decide(key, asked []byte, now time.Time) Verdict {
	if string(key) == string(p.check) {
		return Verdict{Blocked: true, Category: CheckCategory}
	}
	var first Verdict
	for c, x := range p.lists {
		i, ok := x.Match(key)
		if !ok {
			continue
		}
		v := Verdict{Blocked: true, Category: Order[c], list: x, rule: i}
		for e := range p.exceptions {
			ex := &p.exceptions[e]
			if !ex.covers(key) && (asked == nil || !ex.covers(asked)) || ex.src.over(now) {
				continue
			}
			if ex.cats[c] {
				v.Blocked, v.Exception = false, ex.src
				break
			}
			v.Powerless = ex.src
		}
		if v.Blocked {
			return v
		}
		if first.Category == "" {
			first = v
		}
	}
	return first
}

func (e *exception) covers(key []byte) bool {
	if e.below {
		return under(key, e.key)
	}
	return string(key) == string(e.key)
}

// Has reports whether a category is active.
func (p *Policy) Has(category string) bool {
	for i, c := range Order {
		if c == category {
			return p.lists[i].Len() > 0
		}
	}
	return false
}

// Covers reports whether a rule or exception for domain applies to name. Both
// are normalized.
func Covers(domain string, below bool, name string) bool {
	return name == domain || below && strings.HasSuffix(name, "."+domain)
}
