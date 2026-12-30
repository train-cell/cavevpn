package filters

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	bundled "github.com/train-cell/cavevpn/data/filters"
	"github.com/train-cell/cavevpn/internal/dns"
)

var now = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func names(n int, suffix string) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "n%d.%s\n", i, suffix)
	}
	return b.String()
}

func server(t *testing.T, h http.HandlerFunc) (*httptest.Server, *Downloader) {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = nil
	s.StartTLS()
	t.Cleanup(s.Close)
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return s, &Downloader{roots: pool, local: true}
}

func reason(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestDownloadFailuresAreToldApart(t *testing.T) {
	other, _ := server(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, names(50, "example")) })
	good := names(100, "example")
	h := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good", "/there":
			w.Header().Set("ETag", `"one"`)
			if r.Header.Get("If-None-Match") == `"one"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Last-Modified", "Mon, 28 Dec 2026 22:30:27 GMT")
			fmt.Fprint(w, good)
		case "/same-host":
			http.Redirect(w, r, "/there", http.StatusFound)
		case "/other-host":
			http.Redirect(w, r, other.URL+"/x", http.StatusFound)
		case "/plain":
			http.Redirect(w, r, "http://"+r.Host+"/good", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/empty":
		case "/portal":
			fmt.Fprint(w, strings.Repeat("<p>Please accept the terms of the hotel</p>\n", 40))
		case "/cut":
			w.Header().Set("Content-Length", fmt.Sprint(len(good)))
			fmt.Fprint(w, good[:len(good)/2])
		case "/short":
			fmt.Fprint(w, "# Number of entries: 200\n"+good)
		case "/large":
			for range 100 {
				fmt.Fprint(w, good)
				w.(http.Flusher).Flush()
			}
		case "/announced":
			w.Header().Set("Content-Length", "99999999")
			fmt.Fprint(w, good)
		case "/zipped":
			w.Header().Set("Content-Encoding", "gzip")
			fmt.Fprint(w, "\x1f\x8b\x08")
		case "/sum":
			fmt.Fprintf(w, "%x *list.txt\n", sha256.Sum256([]byte(good)))
		case "/wrong-sum":
			fmt.Fprintf(w, "%x\n", sha256.Sum256([]byte("else")))
		default:
			http.NotFound(w, r)
		}
	}
	s, d := server(t, h)
	src := func(path string) Source {
		return Source{ID: "s", Category: dns.Ads, URL: s.URL + path, MaxBytes: 20 << 10}
	}
	for path, want := range map[string]string{
		"/good": "", "/same-host": "", "/other-host": ReasonRedirected, "/plain": ReasonRedirected, "/loop": ReasonRedirected,
		"/empty": ReasonBroken, "/portal": ReasonBroken, "/cut": ReasonIncomplete, "/short": ReasonIncomplete,
		"/large": ReasonTooLarge, "/announced": ReasonTooLarge, "/zipped": ReasonBroken, "/missing": ReasonUnreachable,
	} {
		l, err := d.Download(context.Background(), src(path), "", now)
		if got := reason(err); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
		if want == "" && (l == nil || l.Entries != 100 || l.Version != "2026.12.28" || l.Placeholder) {
			t.Errorf("%s: %+v", path, l)
		}
	}
	if l, err := d.Download(context.Background(), src("/good"), `"one"`, now); l != nil || err != nil {
		t.Errorf("unchanged list: %v %v", l, err)
	}
	for sum, want := range map[string]string{"/sum": "", "/wrong-sum": ReasonChecksum, "/missing": ReasonUnreachable, "/good": ReasonChecksum} {
		x := src("/good")
		x.SumURL = s.URL + sum
		if _, err := d.Download(context.Background(), x, "", now); reason(err) != want {
			t.Errorf("checksum at %s: %q, want %q", sum, reason(err), want)
		}
	}
	if _, err := (&Downloader{local: true}).Download(context.Background(), src("/good"), "", now); reason(err) != ReasonUntrusted {
		t.Errorf("unknown certificate: %v", err)
	}
	if _, err := (&Downloader{roots: d.roots}).Download(context.Background(), src("/good"), "", now); reason(err) != ReasonUnreachable {
		t.Errorf("a server in the home network was contacted: %v", err)
	}
	x := src("/good")
	x.URL = strings.Replace(x.URL, "https", "http", 1)
	if _, err := d.Download(context.Background(), x, "", now); err == nil {
		t.Error("plain HTTP was used")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.Download(ctx, src("/good"), "", now); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestPublicAddresses(t *testing.T) {
	for a, want := range map[string]bool{
		"93.184.216.34": true, "2606:4700::1": true,
		"127.0.0.1": false, "10.0.0.1": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false, "100.64.0.1": false,
		"0.0.0.0": false, "224.0.0.1": false, "255.255.255.255": false, "::1": false, "fe80::1": false, "fd00::1": false,
		"::ffff:192.168.1.1": false, "::ffff:127.0.0.1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false, "198.18.0.1": false,
	} {
		if got := public(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: %v", a, got)
		}
	}
}

func TestCatalogueIsSane(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range sources {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || seen[s.ID] || s.License == "" || s.Name == "" || s.Homepage == "" || s.Approx == 0 || s.MaxBytes < int64(s.Approx)*30 {
			t.Errorf("%+v", s)
		}
		if s.Evidence.Parts == "" || len(s.Evidence.Read) < 2 {
			t.Errorf("%s: nobody wrote down where the licence was read", s.ID)
		}
		if _, err := time.Parse(time.DateOnly, s.Evidence.On); err != nil {
			t.Errorf("%s: no date for the licence check", s.ID)
		}
		seen[s.ID] = true
	}
	for _, c := range []string{dns.Ads, dns.Trackers, dns.Phishing, dns.Malware} {
		if len(Sources(c)) == 0 {
			t.Errorf("nothing to download for %s", c)
		}
	}
}

func library(t *testing.T, dir string, files fs.FS, recs map[string]Record) *Library {
	t.Helper()
	l, err := Open(dir, files, recs)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

var today = time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

// The shipped malware and phishing files hold only names that cannot exist.
// Showing them as protection would be a lie.
func TestShippedListsSayWhatTheyAre(t *testing.T) {
	l := library(t, t.TempDir(), bundled.Files, nil)
	for c, r := range l.Defaults() {
		l.SetRecord(c, r)
	}
	for c, want := range map[string]string{dns.Ads: "bundled", dns.Trackers: "bundled", dns.Phishing: "placeholder", dns.Malware: "placeholder", dns.Personal: "bundled"} {
		got := l.Category(c, 3, today)
		if got.ListState != want || got.Enabled != (want == "bundled") {
			t.Errorf("%s: %s enabled=%v", c, got.ListState, got.Enabled)
		}
	}
	a := l.Active()
	if a[dns.Ads].Len() == 0 || a[dns.Trackers].Len() == 0 || a[dns.Malware] != nil || a[dns.Phishing] != nil || a[dns.Personal] != nil {
		t.Errorf("active: %v", a)
	}
	// Not even a switch left on by an older version makes them active.
	l.SetRecord(dns.Malware, Record{Enabled: true})
	if l.Active()[dns.Malware] != nil || l.Category(dns.Malware, 0, today).Enabled || l.Usable(dns.Malware) {
		t.Error("placeholder entries count as protection")
	}
	if got := l.Category(dns.Malware, 0, today); len(got.AvailableSources) == 0 {
		t.Error("no way to get a real list")
	}
}

// A list gets old by itself, and nothing else about it changes.
func TestOldListIsTold(t *testing.T) {
	day := 24 * time.Hour
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	l := library(t, t.TempDir(), bundled.Files, map[string]Record{dns.Ads: {Enabled: true}, dns.Trackers: {Enabled: true}})
	get := func(id, category string) {
		s, _ := FindSource(category, id)
		n, err := read(strings.NewReader("one.example\ntwo.example\n"), s, mib)
		if err != nil {
			t.Fatal(err)
		}
		r, err := l.Save(s, n, at)
		if err != nil {
			t.Fatal(err)
		}
		r.Enabled = true
		l.Install(category, r, n.Index)
	}
	get("hagezi-light", dns.Ads)
	get("hagezi-tif", dns.Malware)
	for _, c := range []struct {
		category string
		after    time.Duration
		since    string
	}{
		{dns.Ads, 30 * day, ""}, {dns.Ads, 30*day + time.Second, "2027-01-28T10:00:00Z"}, {dns.Ads, 300 * day, "2027-01-28T10:00:00Z"}, {dns.Ads, -day, ""},
		{dns.Malware, 7 * day, ""}, {dns.Malware, 7*day + time.Second, "2027-01-05T10:00:00Z"},
		// This one came with the product and has the date of its making.
		{dns.Trackers, 28 * day, ""}, {dns.Trackers, 29 * day, "2027-01-27T00:00:00Z"},
		// There is no list that could be old.
		{dns.Phishing, 300 * day, ""}, {dns.Personal, 300 * day, ""},
	} {
		before, after := l.Category(c.category, 0, at), l.Category(c.category, 0, at.Add(c.after))
		got := ""
		if after.OldSince != nil {
			got = *after.OldSince
		}
		if got != c.since {
			t.Errorf("%s after %v: %q", c.category, c.after, got)
		}
		if after.OldSince = nil; !reflect.DeepEqual(before, after) {
			t.Errorf("%s became %+v", c.category, after)
		}
	}
	if d, ok := l.Age(at.Add(day)); !ok || d != day+34*time.Hour {
		t.Errorf("the oldest list is %v old", d)
	}
	l.SetRecord(dns.Trackers, Record{})
	if d, ok := l.Age(at.Add(day)); !ok || d != day {
		t.Errorf("a list that is off counts: %v", d)
	}
	if _, ok := library(t, t.TempDir(), bundled.Files, nil).Age(at); ok {
		t.Error("an age without a list in use")
	}
}

func TestShippedVersion(t *testing.T) {
	files := func(s string) fs.FS { return fstest.MapFS{"bundled/manifest.json": {Data: []byte(s)}} }
	for name, c := range map[string]struct {
		files fs.FS
		want  string
	}{
		"the newest one": {files(`{"bundled":[{"version":"2026.9.1","updatedAt":"2026-09-01T00:00:00Z"},{"version":"2026.12.1","updatedAt":"2026-12-01T00:00:00Z"},{"version":"2026.2.1","updatedAt":"2026-02-01T00:00:00Z"}]}`), "2026.12.1"},
		"no date":        {files(`{"bundled":[{"version":"1"}]}`), "1"},
		"no lists":       {fstest.MapFS{}, ""},
		"damaged":        {files(`{"bundled":`), ""},
	} {
		if got := ShippedVersion(c.files); got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestMissingOrChangedShippedList(t *testing.T) {
	files := fstest.MapFS{}
	for _, n := range []string{"manifest.json", "ads.txt", "trackers.txt", "phishing.txt", "malware.txt"} {
		b, err := fs.ReadFile(bundled.Files, "bundled/"+n)
		if err != nil {
			t.Fatal(err)
		}
		files["bundled/"+n] = &fstest.MapFile{Data: b}
	}
	delete(files, "bundled/ads.txt")
	files["bundled/trackers.txt"].Data = append(files["bundled/trackers.txt"].Data, "google.com\n"...)
	l := library(t, t.TempDir(), files, map[string]Record{dns.Ads: {Enabled: true}, dns.Trackers: {Enabled: true}})
	for _, c := range []string{dns.Ads, dns.Trackers} {
		if got := l.Category(c, 0, today); got.ListState != "needs-download" || got.Enabled || l.Active()[c] != nil {
			t.Errorf("%s: %+v", c, got)
		}
	}
}

func TestReplacementKeepsTheLastGoodList(t *testing.T) {
	dir := t.TempDir()
	l := library(t, dir, bundled.Files, map[string]Record{dns.Malware: {Enabled: true}})
	s, _ := FindSource(dns.Malware, "hagezi-tif-medium")
	s.Approx = 100
	mk := func(n int, suffix string) *List {
		x, err := read(strings.NewReader(names(n, suffix)), s, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	first := mk(100, "one.example")
	if err := l.Check(s, first); err != nil {
		t.Fatal(err)
	}
	r, err := l.Save(s, first, now)
	if err != nil {
		t.Fatal(err)
	}
	if l.Active()[dns.Malware] != nil {
		t.Fatal("a list became active before it was installed")
	}
	l.Install(dns.Malware, r, first.Index)
	if got := l.Category(dns.Malware, 0, today); got.ListState != "downloaded" || !got.Enabled || *got.RuleCount != 100 || *got.License != "GPL-3.0-only" || *got.LastGoodFetch != "2026-12-29T10:00:00Z" {
		t.Fatalf("%+v", got)
	}
	for what, bad := range map[string]*List{"half as long": mk(49, "one.example"), "placeholder": mk(100, "nothing.invalid")} {
		if l.Check(s, bad) == nil {
			t.Errorf("a list that is %s was accepted", what)
		}
	}
	s.Approx = 5000
	if l.Check(s, mk(400, "x.example")) == nil {
		t.Error("a list far shorter than its source ever was got accepted")
	}
	s.Approx = 100

	// A failed attempt is visible and leaves the good list in use.
	bad := r
	bad.Reason = ReasonBroken
	l.SetRecord(dns.Malware, bad)
	if got := l.Category(dns.Malware, 0, today); got.ListState != "downloaded" || *got.ReasonCode != ReasonBroken || l.Active()[dns.Malware].Len() != 100 {
		t.Fatalf("%+v", got)
	}

	second := mk(120, "two.example")
	r2, err := l.Save(s, second, now)
	if err != nil {
		t.Fatal(err)
	}
	l.Install(dns.Malware, r2, second.Index)
	third, _ := l.Save(s, mk(130, "three.example"), now) // a crash before Install
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 2 {
		t.Fatalf("files %v", files)
	}

	l = library(t, dir, bundled.Files, map[string]Record{dns.Malware: r2})
	if l.Active()[dns.Malware].Len() != 120 {
		t.Fatal("the list did not survive a restart")
	}
	if _, err := os.Stat(filepath.Join(dir, third.File)); err == nil {
		t.Error("a leftover file stayed")
	}
	path := filepath.Join(dir, r2.File)
	b, _ := os.ReadFile(path)
	b[len(b)/2] ^= 1
	_ = os.WriteFile(path, b, 0o600)
	l = library(t, dir, bundled.Files, map[string]Record{dns.Malware: r2})
	if got := l.Category(dns.Malware, 0, today); got.Enabled || l.Active()[dns.Malware] != nil || *got.ReasonCode != ReasonBroken {
		t.Errorf("a damaged list on disk: %+v", got)
	}
	if !l.Begin(dns.Ads) || l.Begin(dns.Ads) || l.Category(dns.Ads, 0, today).ListState != "downloading" {
		t.Error("two downloads at once")
	}
	l.End(dns.Ads)
	if l.Category(dns.Ads, 0, today).ListState != "bundled" {
		t.Error("the download mark stayed")
	}
}
