package dns

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"time"
)

// Response policy zones for resolvers that apply the rules themselves, which is
// how the home gateway and the exit server do it. Load the zones in this order,
// because the first zone that knows a name decides:
//
//	malware, phishing, personal, overrides, trackers, ads

// WriteZone writes one category as a response policy zone.
func WriteZone(w io.Writer, x *Index, serial uint32) error {
	bw := bufio.NewWriterSize(w, 64<<10)
	zoneHead(bw, serial)
	x.Each(nil, func(name string, below bool) {
		zoneRule(bw, name, below, ".")
	})
	return bw.Flush()
}

// WriteOverrides writes the zone that makes exceptions work. An exception
// covers some categories and not others, so where another category still blocks
// a name below it, the zone repeats that block.
func WriteOverrides(w io.Writer, p *Policy, serial uint32, now time.Time) error {
	bw := bufio.NewWriterSize(w, 64<<10)
	zoneHead(bw, serial)
	nodes := map[string]bool{}
	for _, e := range p.exceptions {
		if !now.Before(e.src.Until) {
			continue
		}
		nodes[nameOf(e.key)] = true
		if !e.below {
			continue
		}
		for c, x := range p.lists {
			if Exempt(Order[c]) {
				x.Each(e.key, func(name string, _ bool) { nodes[name] = true })
			}
		}
	}
	names := make([]string, 0, len(nodes))
	for n := range nodes {
		names = append(names, n)
	}
	sort.Strings(names)
	emit := func(owner string, v Verdict) {
		switch {
		case v.Blocked:
			fmt.Fprintf(bw, "%s CNAME .\n", owner)
		case v.Exception != nil || nodes[owner]:
			fmt.Fprintf(bw, "%s CNAME rpz-passthru.\n", owner)
		}
	}
	for _, n := range names {
		k := AppendKey(nil, n)
		emit(n, p.Decide(k, now))
		// No rule can have this label, so the decision is the one for every name
		// below n that has no entry of its own.
		emit("*."+n, p.Decide(append(k, sep, 0x02), now))
	}
	return bw.Flush()
}

func zoneHead(w io.Writer, serial uint32) {
	fmt.Fprintf(w, "$TTL 60\n@ SOA localhost. root.localhost. %d 3600 900 86400 60\n@ NS localhost.\n", serial)
}

func zoneRule(w io.Writer, name string, below bool, action string) {
	fmt.Fprintf(w, "%s CNAME %s\n", name, action)
	if below {
		fmt.Fprintf(w, "*.%s CNAME %s\n", name, action)
	}
}
