package dns

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func index(t testing.TB, rules ...string) *Index {
	t.Helper()
	var b Builder
	for _, r := range rules {
		name, below := strings.CutPrefix(r, "*.")
		if !b.Add(name, below) {
			t.Fatal("full")
		}
	}
	return b.Build()
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		" Example.COM. ":     "example.com",
		"a_b.example.com":    "a_b.example.com",
		"παράδειγμα.example": "xn--hxajbheg2az3al.example",
		"ΠΑΡΆΔΕΙΓΜΑ.example": "xn--hxajbheg2az3al.example",
		"bücher.example":     "xn--bcher-kva.example",
	} {
		if got, err := Normalize(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".", "com", "a..b.com", "-a.com", "a-.com", "a b.com", "http://a.com", "a.com/x", "1.2.3.4", "::1",
		strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 130) + "com", "a.com\n0.0.0.0 b.com", "*.a.com", "a\x00b.com"} {
		if got, err := Normalize(in); err == nil {
			t.Errorf("%.30q was accepted as %q", in, got)
		}
	}
}

func TestMatch(t *testing.T) {
	x := index(t, "*.ads.example", "exact.example", "*.deep.sub.shop.example", "example-x.test", "*.xn--bcher-kva.example")
	for name, want := range map[string]string{
		"ads.example": "ads.example", "a.b.ads.example": "ads.example", "ADS.Example.": "ads.example",
		"badads.example": "", "ads.example.com": "", "example": "",
		"exact.example": "exact.example", "a.exact.example": "",
		"shop.example": "", "sub.shop.example": "", "deep.sub.shop.example": "deep.sub.shop.example", "x.deep.sub.shop.example": "deep.sub.shop.example",
		"example.test": "", "example-x.test": "example-x.test", "a.xn--bcher-kva.example": "xn--bcher-kva.example",
		"": "", ".": "", "ads\x01example": "",
	} {
		i, ok := x.Match(AppendKey(nil, name))
		got := ""
		if ok {
			got, _ = x.Rule(i)
		}
		if got != want {
			t.Errorf("%q matched %q, want %q", name, got, want)
		}
	}
	var none *Index
	if _, ok := none.Match([]byte("com")); ok || none.Len() != 0 {
		t.Error("a missing list matched")
	}
}

// The index must decide like the obvious slow way, for many random rule sets.
func TestIndexAgreesWithPlainComparison(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	labels := []string{"a", "b", "ab", "a-b", "x1", "_t"}
	name := func(max int) string {
		n := 1 + r.Intn(max)
		p := make([]string, n)
		for i := range p {
			p[i] = labels[r.Intn(len(labels))]
		}
		return strings.Join(p, ".") + ".test"
	}
	for round := 0; round < 400; round++ {
		type rule struct {
			name  string
			below bool
		}
		var rules []rule
		var b Builder
		for i := r.Intn(25); i >= 0; i-- {
			x := rule{name(4), r.Intn(2) == 0}
			rules = append(rules, x)
			b.Add(x.name, x.below)
		}
		x := b.Build()
		y, err := OpenIndex(append([]byte(nil), x.Bytes()...))
		if err != nil {
			t.Fatal(err)
		}
		for q := 0; q < 200; q++ {
			n := name(6)
			want := false
			for _, u := range rules {
				want = want || Covers(u.name, u.below, n)
			}
			if i, got := y.Match(AppendKey(nil, n)); got != want {
				t.Fatalf("%q with %v: got %v (rule %d), want %v", n, rules, got, i, want)
			} else if got {
				if rn, below := y.Rule(i); !Covers(rn, below, n) {
					t.Fatalf("%q was explained with %q", n, rn)
				}
			}
		}
		parent := name(2)
		seen := map[string]bool{}
		y.Each(AppendKey(nil, parent), func(n string, _ bool) { seen[n] = true })
		y.Each(nil, func(n string, _ bool) {
			if Covers(parent, true, n) != seen[n] {
				t.Fatalf("listing below %q: %q listed=%v", parent, n, seen[n])
			}
		})
	}
}

func TestDamagedIndexIsRefused(t *testing.T) {
	good := index(t, "*.a.example", "b.example").Bytes()
	for i := range good {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0x41
		if _, err := OpenIndex(bad); !errors.Is(err, ErrIndex) {
			t.Fatalf("byte %d changed and nobody noticed", i)
		}
	}
	for n := range good {
		if _, err := OpenIndex(good[:n]); !errors.Is(err, ErrIndex) {
			t.Fatalf("cut at %d and nobody noticed", n)
		}
	}
}

func parse(t testing.TB, o ParseOptions, text string) (*Index, ParseStats, error) {
	t.Helper()
	var b Builder
	st, err := Parse(strings.NewReader(text), o, &b)
	return b.Build(), st, err
}

func names(x *Index) (out []string) {
	x.Each(nil, func(n string, below bool) {
		if below {
			n = "*." + n
		}
		out = append(out, n)
	})
	return out
}

func TestParseFormats(t *testing.T) {
	x, st, err := parse(t, ParseOptions{Below: true}, "# title\n! also a comment\r\n\r\nAds.Example.\n*.track.example # why\nsub.ads.example\nbücher.example\nlast.example")
	if err != nil || st.Rules != 5 || st.Skipped != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if got := names(x); !reflect.DeepEqual(got, []string{"*.ads.example", "*.last.example", "*.track.example", "*.xn--bcher-kva.example"}) {
		t.Fatalf("got %v", got)
	}
	x, st, err = parse(t, ParseOptions{Format: Hosts}, "127.0.0.1 localhost\n::1 ip6-localhost ip6-loopback\n0.0.0.0 a.example b.example\n0.0.0.0\ttab.example # note\n0.0.0.0 0.0.0.0\n")
	if err != nil || st.Rules != 3 || st.Skipped != 0 || !reflect.DeepEqual(names(x), []string{"a.example", "b.example", "tab.example"}) {
		t.Fatalf("%v %+v %v", names(x), st, err)
	}
}

func TestParseRefusesWhatIsNotAList(t *testing.T) {
	page := strings.Repeat("<html><body>Welcome to the hotel network</body></html>\n", 20)
	good := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "n%d.example\n", i)
		}
		return b.String()
	}
	for _, tc := range []struct {
		name, text string
		o          ParseOptions
		err        error
	}{
		{"empty", "", ParseOptions{}, ErrListEmpty},
		{"only comments", "# nothing\n", ParseOptions{}, ErrListEmpty},
		{"login page", page, ParseOptions{}, ErrListBroken},
		{"login page after a list", good(50) + page, ParseOptions{}, ErrListBroken},
		{"wrong format", good(50), ParseOptions{Format: Hosts}, ErrListBroken},
		{"too many", good(50), ParseOptions{MaxRules: 49}, ErrListTooLarge},
	} {
		if _, _, err := parse(t, tc.o, tc.text); !errors.Is(err, tc.err) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.err)
		}
	}
	// Many lists say how long they are, which shows a cut off download.
	if _, st, err := parse(t, ParseOptions{}, "# Version: 2026.1228.1\n# Number of entries: 1,000\n"+good(990)); err != nil || st.Version != "2026.1228.1" {
		t.Errorf("complete list: %+v %v", st, err)
	}
	if _, _, err := parse(t, ParseOptions{}, "# Number of entries: 1,000\n"+good(900)); !errors.Is(err, ErrListShort) {
		t.Errorf("cut off list: %v", err)
	}
	// Single bad lines cost a rule and nothing else.
	x, st, err := parse(t, ParseOptions{Below: true}, good(300)+"com\nco.uk\n1.2.3.4\nx y.example\n"+strings.Repeat("z", 100_000)+".example\nafter.example\n")
	if err != nil || st.Rules != 301 || st.Skipped != 5 {
		t.Fatalf("%+v %v", st, err)
	}
	for _, n := range []string{"bbc.co.uk", "something.com", "1.2.3.4"} {
		if _, ok := x.Match(AppendKey(nil, n)); ok {
			t.Errorf("%s got blocked by a broken rule", n)
		}
	}
	if _, ok := x.Match(AppendKey(nil, "after.example")); !ok {
		t.Error("the line after an oversized one was lost")
	}
}

func TestDecide(t *testing.T) {
	soon := now.Add(time.Minute)
	p := NewPolicy(map[string]*Index{
		Malware: index(t, "*.evil.example", "both.example"), Personal: index(t, "*.mine.example"),
		Trackers: index(t, "*.track.example", "t.shop.example"), Ads: index(t, "*.track.example", "*.shop.example", "both.example", "*.late.example", "*.mine.example"),
	}, []Exception{
		{ID: "e1", Domain: "shop.example", Below: true, Categories: []string{Ads}, Until: soon},
		{ID: "e2", Domain: "both.example", Categories: []string{Ads, Trackers}, Until: soon},
		{ID: "e3", Domain: "late.example", Categories: []string{Ads}, Until: now},
		{ID: "e4", Domain: "mine.example", Categories: []string{Ads, Trackers}, Until: soon},
		{ID: "e5", Domain: "evil.example", Categories: []string{Malware, Ads}, Until: soon},
		{ID: "e6", Domain: "track.example", Categories: []string{Ads, Trackers}, Until: soon},
	})
	for _, tc := range []struct {
		name, category, exception, powerless string
		blocked                              bool
	}{
		{"free.example", "", "", "", false},
		{"shop.example", Ads, "e1", "", false},
		{"img.shop.example", Ads, "e1", "", false},
		{"t.shop.example", Trackers, "", "e1", true}, // the exception covers ads only
		{"both.example", Malware, "", "e2", true},
		{"late.example", Ads, "", "", true}, // ended at this very moment
		{"mine.example", Personal, "", "e4", true},
		{"evil.example", Malware, "", "e5", true}, // even when somebody asks for it
		{"track.example", Trackers, "e6", "", false},
		{"x.track.example", Trackers, "", "", true}, // without the names below
		{CheckBlocked, CheckCategory, "", "", true},
		{CheckAllowed, "", "", "", false},
	} {
		v := p.Decide(AppendKey(nil, tc.name), now)
		id := func(e *Exception) string {
			if e == nil {
				return ""
			}
			return e.ID
		}
		if v.Blocked != tc.blocked || v.Category != tc.category || id(v.Exception) != tc.exception || id(v.Powerless) != tc.powerless {
			t.Errorf("%s: %+v exception=%s powerless=%s", tc.name, v, id(v.Exception), id(v.Powerless))
		}
	}
	// An exception follows the name to where it leads, but not into malware.
	asked := AppendKey(nil, "shop.example")
	if v := p.DecideRedirect(AppendKey(nil, "cdn.late.example"), asked, now); v.Blocked {
		t.Error("the target of an allowed name was blocked")
	}
	if v := p.DecideRedirect(AppendKey(nil, "x.evil.example"), asked, now); !v.Blocked || v.Category != Malware {
		t.Error("an exception opened the way to malware")
	}
	if v := p.DecideRedirect(AppendKey(nil, "cdn.late.example"), AppendKey(nil, "free.example"), now); !v.Blocked {
		t.Error("a blocked target passed")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("a.example\n*.b.example\n# c\n"), false)
	f.Add([]byte("0.0.0.0 a.example\n127.0.0.1\tb.example"), true)
	f.Add([]byte("παράδειγμα.example\nxn--.example\n"), false)
	f.Fuzz(func(t *testing.T, b []byte, hosts bool) {
		o := ParseOptions{Below: true}
		if hosts {
			o = ParseOptions{Format: Hosts}
		}
		var bl Builder
		st, _ := Parse(bytes.NewReader(b), o, &bl)
		x := bl.Build()
		if x.Len() > st.Rules {
			t.Fatalf("%d rules from %d names", x.Len(), st.Rules)
		}
		x.Each(nil, func(n string, _ bool) {
			if c, err := Normalize(n); err != nil || c != n || SharedSuffix(n) {
				t.Fatalf("rule %q is not a clean name", n)
			}
			if _, ok := x.Match(AppendKey(nil, n)); !ok {
				t.Fatalf("rule %q does not match itself", n)
			}
		})
	})
}

func FuzzMatch(f *testing.F) {
	x := NewPolicy(map[string]*Index{Ads: index(f, "*.ads.example", "one.example")}, nil)
	f.Add("a.ads.example.")
	f.Add("ads\x01example")
	f.Fuzz(func(t *testing.T, name string) {
		v := x.Decide(AppendKey(nil, name), now)
		n := strings.ToLower(strings.TrimSuffix(name, "."))
		want := n == CheckBlocked || Covers("ads.example", true, n) || Covers("one.example", false, n)
		if v.Blocked != want && plain(name) {
			t.Fatalf("%q: blocked=%v", name, v.Blocked)
		}
	})
}

func million(n int) []byte {
	r := rand.New(rand.NewSource(1))
	var b bytes.Buffer
	kinds, sites := []string{"ads", "track", "cdn", "x"}, []string{"shop", "media", "news", "game", "blog"}
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%s%d.%s%d.example\n", kinds[r.Intn(4)], i, sites[r.Intn(5)], r.Intn(n/3+1))
	}
	return b.Bytes()
}

func BenchmarkLists(b *testing.B) {
	for _, n := range []int{100_000, 300_000, 1_000_000} {
		text := million(n)
		var x *Index
		b.Run(fmt.Sprintf("parse/%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				var bl Builder
				if _, err := Parse(bytes.NewReader(text), ParseOptions{Below: true}, &bl); err != nil {
					b.Fatal(err)
				}
				x = bl.Build()
			}
			b.ReportMetric(float64(len(x.Bytes()))/(1<<20), "index-MiB")
		})
		b.Run(fmt.Sprintf("open/%d", n), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := OpenIndex(x.Bytes()); err != nil {
					b.Fatal(err)
				}
			}
		})
		p := NewPolicy(map[string]*Index{Ads: x, Trackers: x, Malware: index(b, "q.example")}, nil)
		r := rand.New(rand.NewSource(3))
		keys := make([][]byte, 4096)
		for i := range keys {
			if i%2 == 0 {
				rn, _ := x.Rule(r.Intn(x.Len()))
				keys[i] = AppendKey(nil, "www."+rn)
			} else {
				keys[i] = AppendKey(nil, fmt.Sprintf("www.site%d.example", r.Intn(1e6)))
			}
		}
		b.Run(fmt.Sprintf("decide/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				p.Decide(keys[i&4095], now)
			}
		})
	}
}
