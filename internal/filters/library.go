package filters

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/dns"
)

// Record is what the database keeps about a category.
type Record struct {
	Enabled  bool      `json:"enabled"`
	SourceID string    `json:"sourceId,omitempty"` // empty means the list that shipped
	Version  string    `json:"version,omitempty"`
	Hash     string    `json:"hash,omitempty"`
	File     string    `json:"file,omitempty"`
	Entries  int       `json:"entries,omitempty"`
	ETag     string    `json:"etag,omitempty"`
	LastGood time.Time `json:"lastGood,omitzero"`
	Reason   string    `json:"reason,omitempty"` // why the last download failed
}

type shipped struct {
	list    *List
	source  string
	license string
	at      time.Time
}

// Library holds all lists. Its methods are safe for concurrent use.
type Library struct {
	dir     string
	mu      sync.RWMutex
	shipped map[string]shipped
	recs    map[string]Record
	got     map[string]*dns.Index // downloaded lists
	busy    map[string]bool
}

type manifest struct {
	Bundled []struct {
		Category, File, Source, License, Version, SHA256 string
		UpdatedAt                                        time.Time
	}
}

func readManifest(files fs.FS) (m manifest, err error) {
	b, err := fs.ReadFile(files, "bundled/manifest.json")
	if err != nil {
		return m, nil // a build without lists
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, errors.New("filters: unreadable manifest")
	}
	return m, nil
}

// ShippedVersion is the version of the newest list that ships with the
// product, or empty. The lists that a person downloads have their own.
func ShippedVersion(files fs.FS) (version string) {
	m, _ := readManifest(files)
	var newest time.Time
	for _, e := range m.Bundled {
		if version == "" || e.UpdatedAt.After(newest) {
			version, newest = e.Version, e.UpdatedAt
		}
	}
	return version
}

// Open reads the shipped lists from files and the downloaded ones from dir. A
// list that is damaged counts as missing, which the person sees.
func Open(dir string, files fs.FS, recs map[string]Record) (*Library, error) {
	l := &Library{dir: dir, shipped: map[string]shipped{}, recs: map[string]Record{}, got: map[string]*dns.Index{}, busy: map[string]bool{}}
	m, err := readManifest(files)
	if err != nil {
		return nil, err
	}
	for _, e := range m.Bundled {
		b, err := fs.ReadFile(files, "bundled/"+e.File)
		if err != nil {
			continue
		}
		list, err := read(bytes.NewReader(b), Source{}, 64*mib)
		if err != nil || !strings.EqualFold(list.Hash, e.SHA256) {
			continue
		}
		list.Version = e.Version
		l.shipped[e.Category] = shipped{list, e.Source, e.License, e.UpdatedAt}
	}
	used := map[string]bool{}
	for c, r := range recs {
		if r.File != "" {
			b, err := os.ReadFile(filepath.Join(dir, filepath.Base(r.File)))
			x, err2 := dns.OpenIndex(b)
			if err != nil || err2 != nil {
				r = Record{Enabled: r.Enabled, Reason: ReasonBroken}
			} else {
				l.got[c], used[r.File] = x, true
			}
		}
		l.recs[c] = r
	}
	// Files a crash left between writing and recording.
	if left, err := filepath.Glob(filepath.Join(dir, "list-*")); err == nil {
		for _, f := range left {
			if !used[filepath.Base(f)] {
				_ = os.Remove(f)
			}
		}
	}
	return l, nil
}

// Defaults are the categories that are on when somebody first turns filters on.
func (l *Library) Defaults() map[string]Record {
	out := map[string]Record{}
	for _, c := range dns.Order {
		s, ok := l.shipped[c]
		out[c] = Record{Enabled: c == dns.Personal || ok && !s.list.Placeholder}
	}
	return out
}

// Sources lists what a person can download for a category.
func Sources(category string) []Source {
	var out []Source
	for _, s := range sources {
		if s.Category == category {
			out = append(out, s)
		}
	}
	return out
}

// FindSource returns a source of the category.
func FindSource(category, id string) (Source, bool) {
	for _, s := range sources {
		if s.Category == category && s.ID == id {
			return s, true
		}
	}
	return Source{}, false
}

// current returns the list in use. ok is false when there is none that could
// protect anybody.
func (l *Library) current(c string) (x *dns.Index, ok bool) {
	if x := l.got[c]; x != nil {
		return x, true
	}
	if s, has := l.shipped[c]; has {
		return s.list.Index, !s.list.Placeholder
	}
	return nil, false
}

// Active returns the lists that are on, without personal rules.
func (l *Library) Active() map[string]*dns.Index { return l.ActiveWith("", nil, nil) }

// ActiveWith is Active as it would be with one category changed: on is nil to
// keep the switch and x is nil to keep the list.
func (l *Library) ActiveWith(category string, on *bool, x *dns.Index) map[string]*dns.Index {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := map[string]*dns.Index{}
	for _, c := range dns.Order {
		cur, ok := l.current(c)
		enabled := l.recs[c].Enabled
		if c == category {
			if x != nil {
				cur, ok = x, true
			}
			if on != nil {
				enabled = *on
			}
		}
		if ok && enabled && c != dns.Personal {
			out[c] = cur
		}
	}
	return out
}

// Usable reports whether the category has a list that protects.
func (l *Library) Usable(category string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	_, ok := l.current(category)
	return ok
}

// Record returns what is stored about a category.
func (l *Library) Record(category string) Record {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.recs[category]
}

// SetRecord changes the record after it was stored.
func (l *Library) SetRecord(category string, r Record) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs[category] = r
}

// Begin marks a download as running. It returns false when one already is.
func (l *Library) Begin(category string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[category] {
		return false
	}
	l.busy[category] = true
	return true
}

// End is the counterpart of Begin.
func (l *Library) End(category string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.busy, category)
}

// Check compares a new list with the one it replaces. A list that suddenly lost
// half of its entries is more likely broken than finished.
func (l *Library) Check(s Source, n *List) error {
	l.mu.RLock()
	defer l.mu.RUnlock()
	r := l.recs[s.Category]
	if n.Placeholder {
		return fail(ReasonBroken)
	}
	if n.Entries < s.Approx/10 || r.SourceID == s.ID && n.Entries < r.Entries/2 {
		return fail(ReasonShrunk)
	}
	return nil
}

// Save writes a list next to the current one and returns the record for it.
// Nothing uses the file until Install.
func (l *Library) Save(s Source, n *List, now time.Time) (Record, error) {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return Record{}, fail(ReasonStorage)
	}
	name := "list-" + s.Category + "-" + n.Index.Sum()[:16] + ".idx"
	path := filepath.Join(l.dir, name)
	f, err := os.CreateTemp(l.dir, "list-new-*")
	if err != nil {
		return Record{}, fail(ReasonStorage)
	}
	_, err = n.Index.WriteTo(f)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return Record{}, fail(ReasonStorage)
	}
	return Record{Enabled: l.Record(s.Category).Enabled, SourceID: s.ID, Version: n.Version, Hash: n.Hash, File: name, Entries: n.Entries, ETag: n.ETag, LastGood: now}, nil
}

// Install makes a saved list the current one and removes the old file.
func (l *Library) Install(category string, r Record, x *dns.Index) {
	l.mu.Lock()
	old := l.recs[category].File
	l.recs[category], l.got[category] = r, x
	l.mu.Unlock()
	if old != "" && old != r.File {
		_ = os.Remove(filepath.Join(l.dir, filepath.Base(old)))
	}
}

// Discard removes a saved list that was not installed.
func (l *Library) Discard(category string, r Record) {
	if r.File != "" && l.Record(category).File != r.File {
		_ = os.Remove(filepath.Join(l.dir, filepath.Base(r.File)))
	}
}

// goodFor says how long a list counts as up to date. Nothing downloads one
// without the person, so an old list is told and never replaced by itself.
// Pages for phishing and malware live for days, those for ads for years.
func goodFor(category string) time.Duration {
	if category == dns.Phishing || category == dns.Malware {
		return 7 * 24 * time.Hour
	}
	return 30 * 24 * time.Hour
}

// from is the moment at which the list in use was known to be the newest: the
// last good download, or the day the shipped list was made. The caller holds
// the lock.
func (l *Library) from(c string) time.Time {
	if l.got[c] != nil {
		return l.recs[c].LastGood
	}
	return l.shipped[c].at
}

// Age is the age of the oldest list in use. It is false when none is.
func (l *Library) Age(now time.Time) (time.Duration, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	var oldest time.Time
	for _, c := range dns.Order {
		if _, ok := l.current(c); !ok || !l.recs[c].Enabled {
			continue
		}
		if t := l.from(c); !t.IsZero() && (oldest.IsZero() || t.Before(oldest)) {
			oldest = t
		}
	}
	return max(now.Sub(oldest), 0), !oldest.IsZero()
}

// Category describes one category the way the app shows it. personal is the
// number of personal rules.
func (l *Library) Category(c string, personal int, now time.Time) contracts.FilterCategory {
	l.mu.RLock()
	defer l.mu.RUnlock()
	r := l.recs[c]
	out := contracts.FilterCategory{Category: c, Enabled: r.Enabled, ListState: "needs-download"}
	str := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	count := func(n int) *int64 { v := int64(n); return &v }
	if c == dns.Personal {
		out.ListState, out.RuleCount = "bundled", count(personal)
		return out
	}
	stamp := func(t time.Time) *string {
		if t.IsZero() {
			return nil
		}
		return str(t.UTC().Format(time.RFC3339))
	}
	if l.got[c] != nil {
		out.ListState, out.Source, out.Version, out.Hash = "downloaded", str(r.SourceID), str(r.Version), str(r.Hash)
		if s, ok := FindSource(c, r.SourceID); ok {
			out.License = str(s.License)
		}
		out.RuleCount, out.LastGoodFetch = count(r.Entries), stamp(r.LastGood)
	} else if s, ok := l.shipped[c]; ok {
		out.ListState = "bundled"
		out.Source, out.License, out.Version, out.Hash = str(s.source), str(s.license), str(s.list.Version), str(s.list.Hash)
		out.RuleCount, out.LastGoodFetch = count(s.list.Entries), stamp(s.at)
		if s.list.Placeholder {
			// These entries only prove that the software works. They protect
			// nobody, so the category cannot be on.
			out.ListState, out.Enabled = "placeholder", false
		}
	} else {
		out.Enabled = false
	}
	if _, ok := l.current(c); ok && now.Sub(l.from(c)) > goodFor(c) {
		out.OldSince = stamp(l.from(c).Add(goodFor(c)))
	}
	out.ReasonCode = str(r.Reason)
	if l.busy[c] {
		out.ListState = "downloading"
	} else if r.Reason != "" && l.got[c] == nil && out.ListState != "bundled" {
		out.ListState = "failed"
	}
	for _, s := range Sources(c) {
		out.AvailableSources = append(out.AvailableSources, contracts.FilterCategoryAvailableSourcesItem{SourceID: s.ID, Name: s.Name, License: s.License, URL: s.Homepage, ApproxRules: count(s.Approx)})
	}
	return out
}

// Source names the list a rule came from.
func (l *Library) Source(c string) (source, version string) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.got[c] != nil {
		return l.recs[c].SourceID, l.recs[c].Version
	}
	if s, ok := l.shipped[c]; ok {
		return s.source, s.list.Version
	}
	return "", ""
}
