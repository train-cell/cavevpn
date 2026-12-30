package journal

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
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

func wrong(j *Journal, question string) bool { _, ok := j.Wrong(question); return ok }

// full leaves no room for another line, nor for a second file to tidy up with.
func full(t *testing.T, j *Journal) (free func()) {
	t.Helper()
	was := j.max
	j.max = j.size
	must(t, os.Mkdir(j.path+".new", 0o700))
	return func() { t.Helper(); j.max = was; must(t, os.Remove(j.path+".new")) }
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
	must(t, j.Close()) // Windows replaces no file that is still open somewhere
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

// Windows moves no file that somebody has open. The way around that is the same
// code everywhere, so it is tried everywhere.
func TestLogStaysSmallWhereOpenFilesDoNotMove(t *testing.T) {
	defer func(was bool) { closeFirst = was }(closeFirst)
	closeFirst = true
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	keep := res("nft-keep", "none", "v")
	must(t, j.Recorder("op").Intend(keep), j.Recorder("op").Observed(keep), j.SetWrong("exit", "note"))
	fill := func() (tidied bool) {
		t.Helper()
		for size := j.size; j.size <= compactAt && !tidied; size = j.size {
			must(t, j.End("some note"))
			tidied = j.size < size
		}
		return tidied
	}
	for range 2 {
		if !fill() {
			t.Fatalf("it grows to %d bytes", j.size)
		}
		must(t, j.SetDesired(Desired{Mode: "DIRECT", ProfileID: "p"}))
		again := open(t, path, Options{})
		if len(again.Owned()) != 1 || !wrong(again, "exit") || again.Desired().ProfileID != "p" {
			t.Fatalf("read back %+v, wanted %+v", again.Owned(), again.Desired())
		}
		must(t, again.Close())
	}

	// The new file cannot take the place: the old one goes on.
	must(t, os.Mkdir(path+".new", 0o700))
	if fill() {
		t.Fatal("it tidied up without a second file")
	}
	must(t, os.Remove(path+".new"), j.SetDesired(Desired{Mode: "OFF"}))
	if again := open(t, path, Options{}); len(again.Owned()) != 1 || again.Desired().Mode != "OFF" {
		t.Fatalf("read back %+v", again.Owned())
	}
	f, err := os.CreateTemp(filepath.Dir(path), "new")
	must(t, err)
	size := j.size
	if err := j.exchange(f, path+"-not-there", 1); err == nil || j.size != size {
		t.Fatalf("a failed exchange says %v, and the size is %d instead of %d", err, j.size, size)
	}
	must(t, j.SetDesired(Desired{Mode: "SPLIT"}))
	if again := open(t, path, Options{}); len(again.Owned()) != 1 || again.Desired().Mode != "SPLIT" {
		t.Fatalf("read back %+v after a failed exchange", again.Owned())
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

// What is over leaves the file when somebody asks for that. What a recovery needs
// is still there, also for the next start.
func TestTidyKeepsOnlyWhatStillMatters(t *testing.T) {
	defer func(was bool) { closeFirst = was }(closeFirst)
	for _, closeFirst = range []bool{false, true} {
		if runtime.GOOS == "windows" && !closeFirst {
			continue // an open file cannot be replaced there
		}
		path := filepath.Join(t.TempDir(), "j.log")
		j := open(t, path, Options{})
		op := func(id string) Op {
			return Op{ID: id, Kind: "connect", StartedAt: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
		}
		nft, dns := res("nft", "none", "v"), res("dns", "dhcp", "127.0.0.1")
		must(t, j.SetDesired(Desired{Mode: "DIRECT", ProfileID: "p"}), j.SetWrong("exit", "note"),
			j.Begin(op("op-over")), j.Recorder("op-over").Intend(nft), j.Recorder("op-over").Observed(nft), j.Recorder("op-over").Intend(dns), j.Recorder("op-over").Released("dns"), j.End("op-over"),
			j.Begin(op("op-open")))
		state := func(j *Journal) []any { return []any{j.Desired(), j.Pending(), j.Owned(), wrong(j, "exit")} }
		before := state(j)
		must(t, j.Tidy())
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := bytes.Count(b, []byte("2026-12-29")); n != 1 || bytes.Contains(b, []byte("dhcp")) {
			t.Errorf("%d times are there, and only one operation is open\n%s", n, b)
		}
		must(t, j.Tidy(), j.End("op-open"))
		if after := state(open(t, path, Options{})); len(after[1].([]Op)) != 0 {
			t.Errorf("nothing can be written any more: %+v", after)
		}
		must(t, j.Begin(op("op-open")))
		if after := state(open(t, path, Options{})); !reflect.DeepEqual(before, after) {
			t.Errorf("before %+v\nafter  %+v", before, after)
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

// What was wrong stays wrong over a crash at any step, and only the right answer
// to the same question ends it.
func TestWrongAnswersSurviveACrashAtEveryStep(t *testing.T) {
	steps := []struct {
		do   func(j *Journal) error
		want []string
	}{
		{func(j *Journal) error { return j.SetWrong("a", "x") }, []string{"a"}},
		{func(j *Journal) error { return j.SetWrong("b", "y") }, []string{"a", "b"}},
		{func(j *Journal) error { return j.SetWrong("a", "x") }, []string{"a", "b"}},
		{func(j *Journal) error { return j.SetDesired(Desired{Mode: "OFF"}) }, []string{"a", "b"}},
		{func(j *Journal) error { return j.SetRight("c") }, []string{"a", "b"}},
		{func(j *Journal) error { return j.SetRight("a") }, []string{"b"}},
		{func(j *Journal) error { return j.SetWrong("a", "x") }, []string{"a", "b"}},
		{func(j *Journal) error { return errors.Join(j.SetRight("b"), j.SetRight("a")) }, nil},
	}
	for crash := 1; crash <= len(steps); crash++ {
		path := filepath.Join(t.TempDir(), "j.log")
		j := open(t, path, Options{})
		for _, s := range steps[:crash] {
			must(t, s.do(j))
		}
		for start := range 3 { // the first one is the process that is still alive
			for _, q := range []string{"a", "b", "c"} {
				if want := slices.Contains(steps[crash-1].want, q); wrong(j, q) != want {
					t.Errorf("crash after step %d, start %d: %q is wrong: %v", crash, start, q, !want)
				}
			}
			j = open(t, path, Options{})
		}
	}
}

func TestWrongAnswersOutliveTidyingUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	must(t, j.SetWrong("exit", "note"), j.SetWrong("over", ""), j.SetRight("over"))
	tidied := false
	for size := j.size; !tidied; size = j.size {
		must(t, j.End("some note")) // which nobody waits for
		tidied = j.size < size
		if j.size > compactAt {
			break
		}
	}
	if !tidied {
		t.Fatal("it was never tidied up, so this proves nothing")
	}
	j = open(t, path, Options{})
	if note, ok := j.Wrong("exit"); !ok || note != "note" || wrong(j, "over") {
		t.Errorf("exit %v %q, over %v", ok, note, wrong(j, "over"))
	}
}

// Nobody can fill the record with wrong answers. The newest ones count.
func TestWrongAnswersAreLimited(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	for i := range maxWrong + 10 {
		l := wrongLine([]answer{{question: fmt.Sprint(i)}})
		j.apply(l)
		must(t, j.write(l, false)) // as SetWrong, without the wait for the disk
	}
	for range 2 {
		if len(j.wrong) != maxWrong || wrong(j, "9") || !wrong(j, "10") || !wrong(j, fmt.Sprint(maxWrong+9)) {
			t.Fatalf("%d are kept, from %s to %s", len(j.wrong), j.wrong[0], j.wrong[len(j.wrong)-1])
		}
		j = open(t, path, Options{})
	}
}

// Without room on the disk an answer counts for as long as the agent runs. It is
// written with the next one that comes, also when that says the same.
func TestAnswersWithoutRoom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	again := func() *Journal { t.Helper(); return open(t, path, Options{}) }
	free := full(t, j)
	if err := j.SetWrong("a", "x"); !errors.Is(err, ErrFull) || !wrong(j, "a") {
		t.Fatalf("got %v, and it counts: %v", err, wrong(j, "a"))
	}
	if wrong(again(), "a") {
		t.Fatal("it was written, so this proves nothing")
	}
	free()
	must(t, j.SetWrong("a", "x"))
	if !wrong(again(), "a") {
		t.Error("the same answer again did not write it")
	}
	free = full(t, j)
	if err := j.SetRight("a"); !errors.Is(err, ErrFull) || wrong(j, "a") {
		t.Fatalf("got %v, and it still counts: %v", err, wrong(j, "a"))
	}
	if !wrong(again(), "a") {
		t.Fatal("it was written, so this proves nothing")
	}
	free()
	must(t, j.SaveAnswers()) // nobody said anything this time
	if wrong(again(), "a") {
		t.Error("a right answer was never written")
	}
	size := j.size
	if must(t, j.SaveAnswers(), j.SetRight("a")); j.size != size {
		t.Error("it writes when there is nothing to write")
	}
}

// A guard that is on record already has to close on a full disk too. Something
// new must not be made there, because nobody could undo it.
func TestChangingAgainNeedsNoRoom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	r := j.Recorder("op")
	must(t, r.Intend(res("guard", "none", "open")), r.Observed(res("guard", "", "open")))
	full(t, j)
	must(t, r.Intend(res("guard", "open", "closed")), r.(batch).IntendAll([]platform.Resource{res("guard", "open", "closed")}))
	if got := j.Owned()[0]; got.Resource.Written != "closed" || got.Resource.Previous != "none" {
		t.Errorf("it knows %+v", got)
	}
	for what, err := range map[string]error{
		"new":         r.Intend(res("link", "", "")),
		"one of both": r.(batch).IntendAll([]platform.Resource{res("guard", "", "x"), res("link", "", "")}),
	} {
		if !errors.Is(err, ErrFull) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if len(j.Owned()) != 1 {
		t.Errorf("it owns %+v", j.Owned())
	}
}

// That nothing is wanted can always be recorded, once nothing is left to undo.
func TestOffNeedsNoRoom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.log")
	j := open(t, path, Options{})
	on, off := Desired{Mode: "DIRECT", Strict: true}, Desired{Mode: "OFF"}
	must(t, j.SetDesired(on), j.SetWrong("a", "x"), j.Recorder("op").Intend(res("guard", "none", "v")))
	free := full(t, j)
	if err := j.SetDesired(off); !errors.Is(err, ErrFull) {
		t.Fatalf("with a guard to undo: %v", err)
	}
	if k := open(t, path, Options{}); k.Desired() != on || len(k.Owned()) != 1 {
		t.Fatalf("the way back is lost: %+v %+v", k.Desired(), k.Owned())
	}
	must(t, j.Recorder("op").Released("guard"), j.SetDesired(off))
	k := open(t, path, Options{})
	if k.Desired().Mode != "OFF" || len(k.Owned()) != 0 || !wrong(k, "a") {
		t.Errorf("after a restart: %+v %+v, the wrong answer is known: %v", k.Desired(), k.Owned(), wrong(k, "a"))
	}
	// And it goes on as before.
	free()
	must(t, j.SetDesired(on))
	if k := open(t, path, Options{}); k.Desired() != on {
		t.Errorf("then %+v", k.Desired())
	}
}
