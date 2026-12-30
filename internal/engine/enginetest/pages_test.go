//go:build !windows

package enginetest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/ipc"
	"github.com/train-cell/cavevpn/internal/storage"
)

// pages reads a list to its end, one page after the other. between runs after
// the first page.
func (a *app) pages(cmd string, limit int, between func()) (ids []string, answers int) {
	a.w.t.Helper()
	var cursor any
	for {
		q := set{"cursor": cursor}
		if limit > 0 {
			q["limit"] = limit
		}
		r := a.ask(cmd, q)
		b, _ := json.Marshal(r)
		if len(b) > ipc.MaxResponse {
			a.w.t.Errorf("%s: an answer of %d bytes", cmd, len(b))
		}
		for _, it := range r["items"].([]any) {
			ids = append(ids, it.(map[string]any)["id"].(string))
		}
		if answers++; answers == 1 && between != nil {
			between()
		}
		if cursor = r["nextCursor"]; cursor == nil {
			return ids, answers
		}
	}
}

// As many rules as anybody may have, each as long as a name can be. One answer
// for all of them would be too long to send.
func TestLongListsComeInPages(t *testing.T) {
	in(t, func(w *world) {
		w.ready(nil)
		w.stop()
		db, err := storage.OpenAgent(w.file(engine.DatabaseFile), storage.AgentOptions{})
		if err != nil {
			t.Fatal(err)
		}
		label := strings.Repeat("a", 61)
		long := func(i int) string { return fmt.Sprintf("n%05d.%s.%s.%s.example", i, label, label, label) }
		const rules, exceptions = 10_000, 3_000
		if err := db.Update(context.Background(), func(tx *storage.Tx) error {
			for i := range rules {
				tx.PutPersonalRule(storage.PersonalRule{ID: fmt.Sprintf("rule-%05d", i), Domain: long(rules - i), IncludeSubdomains: true, CreatedAt: time.Now()})
			}
			for i := range exceptions {
				doc, _ := json.Marshal(set{"domain": long(i), "below": false, "categories": []string{"ads", "trackers"}})
				tx.PutLease(storage.Lease{ID: fmt.Sprintf("exception-%05d", i), Kind: "exception", Owner: ann, Doc: doc, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(20 * time.Hour), Boot: w.boot, Mono: w.mono()})
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		w.start()
		a := w.app(ann)
		for _, c := range []struct {
			cmd   string
			limit int
			want  int
		}{{"personalRules.list", 0, rules}, {"personalRules.list", 700, rules}, {"personalRules.list", 1_000_000, rules}, {"exceptions.list", 0, exceptions}, {"exceptions.list", 999, exceptions}} {
			ids, answers := a.pages(c.cmd, c.limit, nil)
			seen := map[string]bool{}
			for _, id := range ids {
				seen[id] = true
			}
			if len(ids) != c.want || len(seen) != c.want || answers < 2 {
				t.Errorf("%s by %d: %d entries, %d different, %d answers", c.cmd, c.limit, len(ids), len(seen), answers)
			}
		}
		// A rule that goes in between does not hide another one.
		ids, _ := a.pages("personalRules.list", 5000, func() { a.ask("personalRules.remove", set{"id": "rule-09999"}) })
		if len(ids) != rules {
			t.Errorf("%d entries", len(ids))
		}
	})
}

// The same name again with another reach changes the rule. There is only one
// for each name.
func TestPersonalRuleChangesItsReach(t *testing.T) {
	in(t, func(w *world) {
		a := w.filtering()
		one := a.ask("personalRules.add", set{"domain": "news.example", "includeSubdomains": true})
		two := a.ask("personalRules.add", set{"domain": "news.example", "includeSubdomains": false})
		if two["id"] != one["id"] || two["includeSubdomains"] != false {
			t.Errorf("%v became %v", one, two)
		}
		check := func() {
			t.Helper()
			if n := len(a.ask("personalRules.list", set{})["items"].([]any)); n != 1 || w.dns.blocks("www.news.example") || !w.dns.blocks("news.example") {
				t.Errorf("%d rules", n)
			}
		}
		check()
		w.restart()
		a = w.app(ann)
		a.until("LOCAL_FILTERS")
		check()
	})
}
