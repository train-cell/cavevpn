//go:build linux

package resolver

import (
	"errors"
	"fmt"
	mrand "math/rand"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
)

// zoneResolver is Unbound applying the rules itself, the way the home gateway
// does it.
func zoneResolver(t testing.TB, p *provider, pol *dns.Policy, lists map[string]*dns.Index, now time.Time) (netip.AddrPort, func()) {
	t.Helper()
	dir := t.TempDir()
	at, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Dir: dir, Listen: []netip.AddrPort{at}, Provider: p.Provider, CABundle: p.ca}
	add := func(name string, write func(f *os.File) error) {
		file := filepath.Join(dir, name+".zone")
		f, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(write(f), f.Close()); err != nil {
			t.Fatal(err)
		}
		c.Zones = append(c.Zones, Zone{Name: name + ".rpz.cavevpn", File: file})
	}
	for _, cat := range dns.Order {
		if cat == dns.Trackers {
			add("overrides", func(f *os.File) error { return dns.WriteOverrides(f, pol, 1, now) })
		}
		if x := lists[cat]; x.Len() > 0 {
			add(cat, func(f *os.File) error { return dns.WriteZone(f, x, 1) })
		}
	}
	conf, err := c.render([]string{p.anchor})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "unbound.conf")
	if err := os.WriteFile(file, []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("unbound", "-d", "-c", file)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	for range 3000 {
		if r, err := dns.Exchange(short(t, 100*time.Millisecond), "udp", at, dns.CheckAllowed, 1); err == nil && r.RCode == 0 {
			return at, stop
		}
		time.Sleep(3 * time.Millisecond)
	}
	stop()
	t.Fatal("Unbound with zones did not start")
	return at, nil
}

func TestRelayDecidesLikePolicyZones(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, nil)
	ctx := short(t, 100*time.Second)
	if err := s.Start(ctx, p.Provider, false); err != nil {
		t.Fatal(err)
	}
	r := mrand.New(mrand.NewSource(11))
	labels := []string{"a", "b", "a-b", "xn--hxajbheg2az3al"}
	name := func(depth int) string {
		var l []string
		for i := 1 + r.Intn(depth); i > 0; i-- {
			l = append(l, labels[r.Intn(len(labels))])
		}
		return strings.Join(l, ".") + ".many.lab"
	}
	blocked := func(at netip.AddrPort, n string) bool {
		a, err := dns.Exchange(ctx, "udp", at, n, dnsmessage.TypeA)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if a.RCode != dnsmessage.RCodeSuccess && a.RCode != dnsmessage.RCodeNameError {
			t.Fatalf("%s: %v %v", n, a.RCode, a.Extended)
		}
		return a.RCode == dnsmessage.RCodeNameError
	}
	compared, hits, allowed := 0, 0, 0
	for round := 0; round < 25; round++ {
		lists := map[string]*dns.Index{}
		var text []string
		for _, c := range dns.Order {
			var b dns.Builder
			for i := r.Intn(4); i > 0; i-- {
				n, below := name(3), r.Intn(2) == 0
				b.Add(n, below)
				text = append(text, fmt.Sprint(c, " ", n, " ", below))
			}
			if r.Intn(3) == 0 {
				b.Add("tracker.lab", true)
				text = append(text, c+" tracker.lab true")
			}
			lists[c] = b.Build()
		}
		now := time.Now()
		var ex []dns.Exception
		for i := r.Intn(4); i > 0; i-- {
			e := dns.Exception{Domain: name(3), Below: r.Intn(2) == 0, Categories: [][]string{{dns.Ads}, {dns.Trackers}, {dns.Ads, dns.Trackers}}[r.Intn(3)], Until: now.Add(time.Hour)}
			if r.Intn(5) == 0 {
				e.Until = now.Add(-time.Second) // over
			}
			ex = append(ex, e)
			text = append(text, fmt.Sprintf("except %s %v %v over=%v", e.Domain, e.Below, e.Categories, e.Until.Before(now)))
		}
		if err := s.SetRules(ctx, lists, ex); err != nil {
			t.Fatal(err)
		}
		at, stop := zoneResolver(t, p, dns.NewPolicy(lists, ex), lists, now)
		for i := 0; i < 150; i++ {
			n := name(5)
			switch i {
			case 0:
				n = "cname.site.lab"
			case 1:
				n = "x.dname.lab"
			case 2:
				n = "www.site.lab"
			}
			if r.Intn(3) == 0 {
				n = strings.ToUpper(n)
			}
			zones, relay := blocked(at, n), blocked(s.Addrs()[0], n)
			compared++
			if relay {
				hits++
			} else {
				allowed++
			}
			if zones != relay {
				t.Errorf("round %d: %s: zones block=%v, relay block=%v, with\n  %s", round, n, zones, relay, strings.Join(text, "\n  "))
				break
			}
		}
		stop()
	}
	t.Logf("%d decisions compared, %d blocked, %d allowed", compared, hits, allowed)
	if hits < 500 || allowed < 500 {
		t.Error("the comparison was one-sided")
	}
}

// The one intended difference: an HTTPS record can send a browser to a blocked
// name. Policy zones look at CNAME and DNAME only, the relay also at this.
func TestOnlyTheRelayChecksServiceRecords(t *testing.T) {
	p := startProvider(t, "dns.provider.test")
	s := service(t, p, nil)
	ctx := short(t, 30*time.Second)
	lists := map[string]*dns.Index{dns.Ads: rules("*.tracker.lab")}
	ex := []dns.Exception{{Domain: "cname.site.lab", Categories: []string{dns.Ads}, Until: time.Now().Add(time.Hour)}}
	if err := errors.Join(s.SetRules(ctx, lists, ex), s.Start(ctx, p.Provider, false)); err != nil {
		t.Fatal(err)
	}
	at, stop := zoneResolver(t, p, dns.NewPolicy(lists, ex), lists, time.Now())
	defer stop()
	for _, tc := range []struct {
		name         string
		typ          dnsmessage.Type
		zones, relay dnsmessage.RCode
	}{
		{"svc.site.lab", 65, dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError},
		{"x.tracker.lab", 65, dnsmessage.RCodeNameError, dnsmessage.RCodeNameError},
		{"x.dname.lab", 1, dnsmessage.RCodeNameError, dnsmessage.RCodeNameError},
		// An exception for a name also covers where it leads, in both.
		{"cname.site.lab", 1, dnsmessage.RCodeSuccess, dnsmessage.RCodeSuccess},
	} {
		z, err := dns.Exchange(ctx, "udp", at, tc.name, tc.typ)
		if err != nil {
			t.Fatal(err)
		}
		if r := lookup(t, s, tc.name, tc.typ); z.RCode != tc.zones || r.RCode != tc.relay {
			t.Errorf("%s: zones %v, relay %v", tc.name, z.RCode, r.RCode)
		}
	}
}
