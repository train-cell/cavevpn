package journal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

func res(id, prev, written string) platform.Resource {
	return platform.Resource{ID: id, Kind: "firewall", Previous: prev, Written: written}
}

func open(t testing.TB, path string, o Options) *Journal {
	t.Helper()
	j, err := Open(path, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

// must fails the test on the first error, so a step that silently did nothing
// cannot make a later assertion pass.
func must(t testing.TB, errs ...error) {
	t.Helper()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
}

func TestStateSurvivesACrashAtEveryStep(t *testing.T) {
	want := Desired{Mode: "DIRECT", ProfileID: "p", ExitID: "x", Strict: true, Boot: "b1"}
	op := Op{ID: "op-1", Kind: "connect", Generation: 4, StartedAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
	steps := []func(j *Journal) error{
		func(j *Journal) error { return j.SetDesired(want) },
		func(j *Journal) error { return j.Begin(op) },
		func(j *Journal) error { return j.Recorder("op-1").Intend(res("nft", "none", "v1")) },
		func(j *Journal) error { return j.Recorder("op-1").Observed(res("nft", "", "v1")) },
		func(j *Journal) error { return j.Recorder("op-1").Intend(res("dns", "dhcp", "127.0.0.1")) },
		func(j *Journal) error { return j.Recorder("op-1").Observed(res("dns", "", "127.0.0.1")) },
		func(j *Journal) error { return j.End("op-1") },
		func(j *Journal) error { return j.Recorder("op-2").Released("dns") },
	}
	for crash := 0; crash <= len(steps); crash++ {
		path := filepath.Join(t.TempDir(), "j.log")
		j := open(t, path, Options{})
		for _, s := range steps[:crash] {
			must(t, s(j))
		}
		before := []any{j.Desired(), j.Pending(), j.Owned()}
		// No Close: a killed process does not get to say goodbye. Then a second
		// crash right after the start must change nothing either.
		for round := 0; round < 2; round++ {
			j = open(t, path, Options{})
			after := []any{j.Desired(), j.Pending(), j.Owned()}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("crash after step %d, start %d:\n before %+v\n after  %+v", crash, round+1, before, after)
			}
		}
	}
}

func TestChangingTwiceStillLeadsBackToTheOriginal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	r := j.Recorder("op")
	must(t, r.Intend(res("dns", "dhcp", "10.0.0.1")), r.Observed(res("dns", "", "10.0.0.1")),
		r.Intend(res("dns", "10.0.0.1", "127.0.0.1")))
	j = open(t, path, Options{})
	got := j.Owned()
	if len(got) != 1 || got[0].Resource.Previous != "dhcp" || got[0].Resource.Written != "127.0.0.1" || got[0].Observed {
		t.Fatalf("got %+v", got)
	}
}

func TestTornLastLineIsDroppedAndDamageIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	must(t, j.Begin(Op{ID: "a"}), j.Recorder("a").Intend(res("nft", "", "v")))
	j.Close()
	whole, _ := os.ReadFile(path)
	for cut := 1; cut < 30; cut++ {
		must(t, os.WriteFile(path, whole[:len(whole)-cut], 0o600))
		j := open(t, path, Options{})
		if len(j.Pending()) != 1 || len(j.Owned()) != 0 {
			t.Fatalf("cut %d: pending %v owned %v", cut, j.Pending(), j.Owned())
		}
		must(t, j.Recorder("a").Intend(res("dns", "", "v")))
		j.Close()
		if j = open(t, path, Options{}); len(j.Owned()) != 1 {
			t.Fatalf("cut %d: writing after a torn line lost data", cut)
		}
		j.Close()
	}
	bad := append([]byte(nil), whole...)
	bad[12] ^= 1
	must(t, os.WriteFile(path, bad, 0o600))
	if _, err := Open(path, Options{}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("damage in the middle: %v", err)
	}
	if now, _ := os.ReadFile(path); !reflect.DeepEqual(now, bad) {
		t.Fatal("a damaged journal was changed")
	}
}

type batch interface {
	IntendAll([]platform.Resource) error
}

// One entry for several changes must be as good as one for each: complete after
// a power cut at any byte or not there at all, and never half.
func TestSeveralChangesInOneEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	all := []platform.Resource{res("link", "", ""), res("dns", "dhcp", ""), res("rules", "none", "")}
	must(t, j.Begin(Op{ID: "a"}), j.Recorder("a").Intend(res("dns", "router", "old")))
	start, _ := os.ReadFile(path)
	r := j.Recorder("a").(batch)
	must(t, r.IntendAll(nil), r.IntendAll(all))
	got := j.Owned()
	if len(got) != 3 || got[0].Resource.Previous != "router" || got[0].Observed || got[1].Resource.ID != "link" || got[2].Resource.Previous != "none" {
		t.Fatalf("got %+v", got)
	}
	whole, _ := os.ReadFile(path)
	must(t, j.Recorder("a").Observed(res("link", "", "v")), j.Recorder("a").Released("rules"))
	if again := open(t, path, Options{}).Owned(); !reflect.DeepEqual(again, j.Owned()) || len(again) != 2 || !again[1].Observed {
		t.Fatalf("read back %+v, had %+v", again, j.Owned())
	}
	for cut := len(start); cut <= len(whole); cut++ {
		must(t, os.WriteFile(path, whole[:cut], 0o600))
		k, err := Open(path, Options{})
		must(t, err)
		want := 1
		if cut == len(whole) {
			want = 3
		}
		if n := len(k.Owned()); n != want {
			t.Fatalf("cut at byte %d of %d: %d resources, want %d", cut, len(whole), n, want)
		}
		must(t, k.Close())
	}
	bad := j.Recorder("a").(batch).IntendAll([]platform.Resource{res("good", "", ""), {ID: "without a kind"}})
	if bad == nil || len(j.Owned()) != 2 {
		t.Errorf("a resource nobody could undo was accepted: %v, %+v", bad, j.Owned())
	}
	small := open(t, filepath.Join(t.TempDir(), "j.log"), Options{MaxBytes: 300})
	must(t, small.Begin(Op{ID: "a"}))
	if err := small.Recorder("a").(batch).IntendAll(all); !errors.Is(err, ErrFull) || len(small.Owned()) != 0 {
		t.Errorf("without space: %v, %+v", err, small.Owned())
	}
}

func TestNoSpaceRefusesTheChangeAndKeepsTheState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{MaxBytes: 700})
	must(t, j.Begin(Op{ID: "a"}))
	var err error
	n := 0
	for ; n < 100 && err == nil; n++ {
		err = j.Recorder("a").Intend(res(fmt.Sprint("r", n), "previous", "written"))
	}
	if !errors.Is(err, ErrFull) || n < 2 {
		t.Fatalf("after %d resources: %v", n, err)
	}
	owned := j.Owned()
	if len(owned) != n-1 {
		t.Fatalf("%d resources recorded, %d were confirmed", len(owned), n-1)
	}
	if j = open(t, path, Options{MaxBytes: 700}); !reflect.DeepEqual(j.Owned(), owned) {
		t.Fatal("the state on disk differs from what was confirmed")
	}
	// Undoing must work without space, or the computer stays stuck.
	must(t, j.Recorder("a").Released("r0"))
	if len(j.Owned()) != n-2 || len(open(t, path, Options{MaxBytes: 700}).Owned()) != n-2 {
		t.Fatal("release was not recorded")
	}
}

func TestLogStaysSmall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	keep := res("nft-keep", "none", "v")
	must(t, j.Recorder("op").Intend(keep), j.Recorder("op").Observed(keep))
	for i := 0; i < 4000; i++ {
		must(t, j.Recorder("op").Observed(res("nft-keep", "", "v")), j.End("x"))
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() > compactAt {
		t.Fatalf("size %d, %v", st.Size(), err)
	}
	if got := open(t, path, Options{}).Owned(); len(got) != 1 || !got[0].Observed || got[0].Resource.Previous != "none" {
		t.Fatalf("got %+v", got)
	}
}

func BenchmarkTwelveResources(b *testing.B) {
	for i := 0; i < b.N; i++ {
		j := open(b, filepath.Join(b.TempDir(), "j.log"), Options{})
		r := j.Recorder("op")
		for n := 0; n < 12; n++ {
			x := res(fmt.Sprint("nft-", n), "", "x")
			if r.Intend(x) != nil || r.Observed(x) != nil {
				b.Fatal("write")
			}
		}
	}
}

func TestReadingChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	j := open(t, path, Options{})
	must(t, j.SetDesired(Desired{Mode: "DIRECT", Strict: true}), j.Begin(Op{ID: "op-1"}), j.Recorder("op-1").Intend(res("guard", "", "x")), j.Close())
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = f.WriteString("half a li")
	must(t, err, f.Close())
	before, _ := os.ReadFile(path)
	r, err := Read(path)
	must(t, err)
	if len(r.Resources()) != 1 || !r.Desired().Strict {
		t.Errorf("read %v %v", r.Resources(), r.Desired())
	}
	if err := r.SetDesired(Desired{Mode: "OFF"}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("writing says %v", err)
	}
	must(t, r.Close())
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("reading changed the file")
	}
	if _, err := Read(path + "-other"); !os.IsNotExist(err) {
		t.Errorf("a missing file says %v", err)
	}
}

func TestRenewKeepsTheDamagedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	must(t, os.WriteFile(path, []byte("no\njournal\nat all\n"), 0o600))
	if _, err := Read(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("reading says %v", err)
	}
	j, err := Renew(path, time.Now(), Options{})
	must(t, err, j.SetDesired(Desired{Mode: "OFF", Boot: "b"}), j.Close())
	if old, _ := filepath.Glob(path + ".damaged-*"); len(old) != 1 {
		t.Error("the damaged file is gone")
	}
}
