// Package journal is the durable record of what the agent changed on this
// computer and of what the person asked for. It is a separate file, so a
// damaged database never hides how to undo a network change.
//
// It also keeps which answers were wrong the last time somebody gave one. That
// has to be on disk before anything else happens, and the database cannot
// promise it: a request that is being stored may wait for the coordinator.
//
// The file is an append-only log. A line is written and flushed to disk before
// the change it describes. Notes about finished work are written without a
// flush: if a power cut loses them, the resource is simply inspected again.
package journal

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/platform"
)

var (
	// ErrFull means the record could not be written, so the change it was for
	// must not happen.
	ErrFull = errors.New("journal cannot be written")
	// ErrCorrupt means a line in the middle of the log is damaged. The file
	// stays where it is.
	ErrCorrupt = errors.New("journal is damaged")
)

// Op is a transition that started and did not finish.
type Op struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Generation uint64    `json:"gen"`
	StartedAt  time.Time `json:"at"`
}

// Owned is one system resource the project created or changed.
type Owned struct {
	Resource platform.Resource `json:"r"`
	OpID     string            `json:"op"`
	// Observed is false when only the intention was recorded, so the change may
	// or may not have happened.
	Observed bool `json:"ok"`
}

// Desired is what the person asked for. It decides what a restart does.
type Desired struct {
	Mode      string `json:"mode"` // OFF or a routing mode of the snapshot
	ProfileID string `json:"profile,omitempty"`
	ExitID    string `json:"exit,omitempty"`
	Strict    bool   `json:"strict,omitempty"`
	// Boot identifies the system start in which the request was made.
	Boot string `json:"boot,omitempty"`
}

type line struct {
	T   string             `json:"t"`
	Op  *Op                `json:"op,omitempty"`
	ID  string             `json:"id,omitempty"`
	Res *platform.Resource `json:"res,omitempty"`
	// All replaces Res when one entry covers several changes. It stays one line
	// with one checksum: after a power cut either every change is on record or
	// none, and none of them has happened yet.
	All     []platform.Resource `json:"all,omitempty"`
	OK      bool                `json:"ok,omitempty"`
	Desired *Desired            `json:"want,omitempty"`
	// Asked names questions by a digest that says nothing to a reader. Notes has
	// what was answered, one for each, in a form only the agent can read.
	Asked []string `json:"asked,omitempty"`
	Notes []string `json:"notes,omitempty"`
}

// answer is what somebody said to a question, when that was wrong.
type answer struct{ question, note string }

// answers brings a list of wrong answers up to date, the oldest first.
func (l line) answers(old []answer) []answer {
	list := slices.DeleteFunc(slices.Clone(old), func(a answer) bool {
		i := slices.Index(l.Asked, a.question)
		return i >= 0 && (l.T == lineRight || i < len(l.Notes) && l.Notes[i] != a.note)
	})
	if l.T == lineWrong {
		for i, q := range l.Asked {
			if !slices.ContainsFunc(list, func(a answer) bool { return a.question == q }) {
				a := answer{question: q}
				if i < len(l.Notes) {
					a.note = l.Notes[i]
				}
				list = append(list, a)
			}
		}
	}
	return list[max(0, len(list)-maxWrong):]
}

func wrongLine(list []answer) line {
	l := line{T: lineWrong}
	for _, a := range list {
		l.Asked, l.Notes = append(l.Asked, a.question), append(l.Notes, a.note)
	}
	return l
}

const (
	lineBegin    = "begin"
	lineEnd      = "end"
	lineIntend   = "intend"
	lineObserved = "observed"
	lineReleased = "released"
	lineDesired  = "desired"
	lineWrong    = "wrong"
	lineRight    = "right"

	compactAt = 128 << 10
	// maxWrong is far more than a person has exits. The oldest one goes first,
	// so that nobody can fill the record with answers.
	maxWrong = 256
)

// Options tune a journal. The zero value is right for the product.
type Options struct {
	MaxBytes int64 // 0 means 1 MiB
}

// Journal is safe for concurrent use.
type Journal struct {
	mu      sync.Mutex
	path    string
	max     int64
	f       *os.File
	size    int64
	ops     map[string]Op
	owned   map[string]Owned
	order   []string // resource IDs in the order they were created
	desired Desired
	wrong   []answer // questions whose last answer was wrong, the oldest first
	saved   []answer // the same as the file has it
	reading bool
}

func (j *Journal) trim(size int64) error {
	if j.reading {
		return nil
	}
	return j.f.Truncate(size)
}

// Open reads the log. A half-written last line is what a power cut leaves and
// is dropped. Damage anywhere else returns ErrCorrupt.
func Open(path string, o Options) (*Journal, error) {
	if o.MaxBytes == 0 {
		o.MaxBytes = 1 << 20
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	j := &Journal{path: path, max: o.MaxBytes, f: f, ops: map[string]Op{}, owned: map[string]Owned{}, desired: Desired{Mode: "OFF"}}
	if err := j.replay(); err != nil {
		f.Close()
		return nil, err
	}
	return j, nil
}

// ErrReadOnly means the journal was opened only to look at it.
var ErrReadOnly = errors.New("journal: opened for reading")

// Read opens an existing journal without changing it, not even to tidy up after
// a power cut. An agent may be writing to it at the same time.
func Read(path string) (*Journal, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	j := &Journal{path: path, f: f, reading: true, ops: map[string]Op{}, owned: map[string]Owned{}, desired: Desired{Mode: "OFF"}}
	if err := j.replay(); err != nil {
		f.Close()
		return nil, err
	}
	return j, nil
}

// Renew puts a damaged journal aside, where somebody can still look at it, and
// starts a new one.
func Renew(path string, now time.Time, o Options) (*Journal, error) {
	if err := os.Rename(path, path+".damaged-"+now.UTC().Format("20060102-150405")); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return Open(path, o)
}

func (j *Journal) replay() error {
	r := bufio.NewReader(j.f)
	var good int64
	for {
		b, err := r.ReadBytes('\n')
		if err == io.EOF {
			if len(b) > 0 {
				if err := j.trim(good); err != nil {
					return err
				}
			}
			break
		}
		if err != nil {
			return err
		}
		l, ok := parse(b)
		if !ok {
			// Only the very last line can be the victim of a power cut.
			if _, err := r.Peek(1); err != io.EOF {
				return ErrCorrupt
			}
			if err := j.trim(good); err != nil {
				return err
			}
			break
		}
		j.apply(l)
		j.saved = j.wrong
		good += int64(len(b))
	}
	j.size = good
	_, err := j.f.Seek(good, io.SeekStart)
	return err
}

func render(l line) ([]byte, error) {
	b, err := json.Marshal(l)
	if err != nil {
		return nil, err
	}
	return append(fmt.Appendf(nil, "%08x ", crc32.ChecksumIEEE(b)), append(b, '\n')...), nil
}

func parse(b []byte) (line, bool) {
	var l line
	if len(b) < 11 || b[8] != ' ' {
		return l, false
	}
	sum, err := strconv.ParseUint(string(b[:8]), 16, 32)
	body := b[9 : len(b)-1]
	if err != nil || uint32(sum) != crc32.ChecksumIEEE(body) || json.Unmarshal(body, &l) != nil {
		return l, false
	}
	return l, true
}

func (j *Journal) apply(l line) {
	switch l.T {
	case lineBegin:
		if l.Op != nil {
			j.ops[l.Op.ID] = *l.Op
		}
	case lineEnd:
		delete(j.ops, l.ID)
	case lineIntend:
		if l.Res != nil {
			j.intend(*l.Res, l)
		}
		for _, r := range l.All {
			j.intend(r, l)
		}
	case lineObserved:
		if l.Res == nil {
			return
		}
		if o, ok := j.owned[l.Res.ID]; ok {
			o.Resource.Written, o.Observed = l.Res.Written, true
			j.owned[l.Res.ID] = o
		}
	case lineReleased:
		if _, ok := j.owned[l.ID]; ok {
			delete(j.owned, l.ID)
			for i, id := range j.order {
				if id == l.ID {
					j.order = append(j.order[:i:i], j.order[i+1:]...)
					break
				}
			}
		}
	case lineDesired:
		if l.Desired != nil {
			j.desired = *l.Desired
		}
	case lineWrong, lineRight:
		j.wrong = l.answers(j.wrong)
	}
}

func (j *Journal) intend(r platform.Resource, l line) {
	o := Owned{Resource: r, OpID: l.ID, Observed: l.OK}
	if old, ok := j.owned[r.ID]; ok {
		// Changing something twice must still lead back to the state from before
		// the first change.
		o.Resource.Previous = old.Resource.Previous
	} else {
		j.order = append(j.order, r.ID)
	}
	j.owned[r.ID] = o
}

// note writes down something that is already true, so a full disk cannot stop
// an undo.
func (j *Journal) note(l line) error {
	if err := j.write(l, false); !errors.Is(err, ErrFull) {
		return err
	}
	return nil
}

// write appends one line. With flush the line is on disk before it returns, and
// it counts only then. Without flush it counts in any case.
func (j *Journal) write(l line, flush bool) error {
	b, err := render(l)
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return os.ErrClosed
	}
	if j.reading {
		return ErrReadOnly
	}
	about := l.T == lineWrong || l.T == lineRight // answers count from the moment they are heard
	if !flush && !about {
		j.apply(l)
	}
	n := int64(len(b))
	if j.size+n > min(compactAt, j.max) {
		// Tidying up needs room for a second file. Without it there may still be
		// some for one more line.
		if err := j.compact(); err == nil && !flush {
			return nil // the compacted log already contains the note
		}
		if j.size+n > j.max {
			return ErrFull
		}
	}
	_, err = j.f.Write(b)
	if err == nil && flush {
		err = flushFile(j.f)
	}
	if err != nil {
		// Leave no half line behind that a later write would bury.
		_ = j.f.Truncate(j.size)
		_, _ = j.f.Seek(j.size, io.SeekStart)
		return ErrFull
	}
	j.size += n
	switch {
	case about:
		j.saved = l.answers(j.saved)
	case flush:
		j.apply(l)
	}
	return nil
}

// content is the shortest log that says what still matters.
func (j *Journal) content() (out []byte, err error) {
	lines := []line{{T: lineDesired, Desired: &j.desired}}
	if len(j.wrong) > 0 {
		lines = append(lines, wrongLine(j.wrong))
	}
	for _, o := range j.ops {
		lines = append(lines, line{T: lineBegin, Op: &o})
	}
	for _, id := range j.order {
		o := j.owned[id]
		lines = append(lines, line{T: lineIntend, ID: o.OpID, Res: &o.Resource, OK: o.Observed})
	}
	for _, l := range lines {
		b, err := render(l)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

// Tidy takes everything out of the file that is over: which connections there
// were and when, and what was once in place for them. The way back from what is
// in place now stays, and what was wanted.
func (j *Journal) Tidy() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return os.ErrClosed
	}
	if j.reading {
		return ErrReadOnly
	}
	if out, err := j.content(); err != nil || int64(len(out)) == j.size {
		return err
	}
	return j.compact()
}

// closeFirst says that a file can only take the place of another when nobody has
// either of them open. Windows is like that.
var closeFirst = runtime.GOOS == "windows"

// compact rewrites the log so it holds only what still matters.
func (j *Journal) compact() error {
	out, err := j.content()
	if err != nil {
		return err
	}
	tmp := j.path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(out); err == nil {
		err = flushFile(f)
	}
	if err == nil && closeFirst {
		return j.exchange(f, tmp, int64(len(out)))
	}
	if err == nil {
		err = os.Rename(tmp, j.path)
	}
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	syncDir(filepath.Dir(j.path))
	j.f.Close()
	j.f, j.size, j.saved = f, int64(len(out)), j.wrong
	return nil
}

// exchange is the end of compact where both files have to be closed first. The
// name leads to a whole log at every moment. If the new one cannot take the
// place, because another program reads the old one, the old one goes on.
func (j *Journal) exchange(f *os.File, tmp string, size int64) error {
	err := errors.Join(f.Close(), j.f.Close())
	if err == nil {
		err = os.Rename(tmp, j.path)
	}
	if err != nil {
		os.Remove(tmp)
		size = j.size
	}
	var open error
	if j.f, open = os.OpenFile(j.path, os.O_RDWR, 0o600); open == nil {
		_, open = j.f.Seek(size, io.SeekStart)
	}
	if open != nil {
		// Writing at an unknown place would be worse than writing nothing.
		_ = j.f.Close()
		j.f = nil
		return errors.Join(err, open)
	}
	if err == nil {
		j.size, j.saved = size, j.wrong
	}
	return err
}

// startOver records on a full disk that nothing is wanted any more. Making a
// file shorter needs no room, and an empty log says just that. Then there is
// room again for what is still worth keeping.
func (j *Journal) startOver(d Desired) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil || j.reading || len(j.owned) > 0 {
		return ErrFull // the way back is on record, and it is needed
	}
	empty := func() error {
		if err := j.f.Truncate(0); err != nil {
			return ErrFull
		}
		j.size, j.saved = 0, nil
		_, err := j.f.Seek(0, io.SeekStart)
		if errors.Join(err, flushFile(j.f)) != nil {
			return ErrFull
		}
		return nil
	}
	if err := empty(); err != nil {
		return err
	}
	j.desired = d
	out, err := j.content()
	if err != nil {
		return nil
	}
	if _, err = j.f.Write(out); err == nil {
		err = flushFile(j.f)
	}
	if err != nil {
		return empty()
	}
	j.size, j.saved = int64(len(out)), j.wrong
	return nil
}

// Begin records that a transition starts. Nothing may be changed before it
// returns without an error.
func (j *Journal) Begin(op Op) error { return j.write(line{T: lineBegin, Op: &op}, true) }

// End records that a transition finished or was undone completely.
func (j *Journal) End(opID string) error { return j.note(line{T: lineEnd, ID: opID}) }

// SetDesired records what the person asked for. That nothing is wanted can be
// recorded also when the disk is full, as soon as nothing is left to undo. An
// earlier wish would close the network again at the next start.
func (j *Journal) SetDesired(d Desired) error {
	if j.Desired() == d {
		return nil
	}
	err := j.write(line{T: lineDesired, Desired: &d}, true)
	if errors.Is(err, ErrFull) && d.Mode == "OFF" {
		return j.startOver(d)
	}
	return err
}

// Desired returns what the person asked for last.
func (j *Journal) Desired() Desired {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.desired
}

// SetWrong records that a question got a wrong answer, with a note about it. It
// is remembered also when it cannot be written. The next answer to any question
// tries that again.
func (j *Journal) SetWrong(question, note string) error {
	return j.answered(wrongLine([]answer{{question, note}}))
}

// SetRight records that a question got the right answer.
func (j *Journal) SetRight(question string) error {
	return j.answered(line{T: lineRight, Asked: []string{question}})
}

func (j *Journal) answered(l line) error {
	j.mu.Lock()
	j.apply(l)
	j.mu.Unlock()
	return j.SaveAnswers()
}

// SaveAnswers writes what the file does not have yet about answers. It costs
// nothing when there is nothing.
func (j *Journal) SaveAnswers() error {
	j.mu.Lock()
	over := slices.DeleteFunc(slices.Clone(j.saved), func(a answer) bool {
		return slices.ContainsFunc(j.wrong, func(b answer) bool { return a.question == b.question })
	})
	fresh := slices.DeleteFunc(slices.Clone(j.wrong), func(a answer) bool { return slices.Contains(j.saved, a) })
	j.mu.Unlock()
	var err error
	if len(fresh) > 0 {
		err = j.write(wrongLine(fresh), true)
	}
	if len(over) > 0 {
		// If a power cut loses this, the question is only asked once more.
		l := line{T: lineRight}
		for _, a := range over {
			l.Asked = append(l.Asked, a.question)
		}
		err = errors.Join(err, j.write(l, false))
	}
	return err
}

// Wrong reports whether the last answer to a question was wrong, and the note
// about it. No answer changes nothing about that.
func (j *Journal) Wrong(question string) (note string, wrong bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	i := slices.IndexFunc(j.wrong, func(a answer) bool { return a.question == question })
	if i < 0 {
		return "", false
	}
	return j.wrong[i].note, true
}

// HasRoom tries whether the record of a change could be written now.
func (j *Journal) HasRoom() bool { return j.write(line{T: lineEnd}, true) == nil }

// Pending lists transitions that started and never finished.
func (j *Journal) Pending() []Op {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Op, 0, len(j.ops))
	for _, o := range j.ops {
		out = append(out, o)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Generation < out[b].Generation })
	return out
}

// Owned lists the resources the project holds, oldest first.
func (j *Journal) Owned() []Owned {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Owned, 0, len(j.order))
	for _, id := range j.order {
		out = append(out, j.owned[id])
	}
	return out
}

// Resources is Owned without the bookkeeping, newest first, which is the order
// for undoing.
func (j *Journal) Resources() []platform.Resource {
	owned := j.Owned()
	out := make([]platform.Resource, len(owned))
	for i, o := range owned {
		out[len(owned)-1-i] = o.Resource
	}
	return out
}

// Close closes the file.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return nil
	}
	err := j.f.Close()
	j.f = nil
	return err
}

// Recorder returns the view an adapter gets for one operation.
func (j *Journal) Recorder(opID string) platform.Recorder { return recorder{j, opID} }

type recorder struct {
	j  *Journal
	op string
}

func (r recorder) Intend(res platform.Resource) error {
	return r.intend(line{T: lineIntend, ID: r.op, Res: &res}, res)
}

// IntendAll records several planned changes at the cost of one flush. All of
// them are on the disk before it returns, and none of them may start earlier.
func (r recorder) IntendAll(all []platform.Resource) error {
	if len(all) == 0 {
		return nil
	}
	return r.intend(line{T: lineIntend, ID: r.op, All: all}, all...)
}

func (r recorder) intend(l line, all ...platform.Resource) error {
	for _, res := range all {
		if res.ID == "" || res.Kind == "" {
			return errors.New("resource without identity")
		}
	}
	err := r.j.write(l, true)
	if !errors.Is(err, ErrFull) || !r.j.owns(all) {
		return err
	}
	// The way back is on the disk since the first change. Changing the same
	// things once more needs nothing new, and a guard has to close also when the
	// disk is full.
	r.j.mu.Lock()
	defer r.j.mu.Unlock()
	r.j.apply(l)
	return nil
}

func (j *Journal) owns(all []platform.Resource) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return !slices.ContainsFunc(all, func(r platform.Resource) bool { _, ok := j.owned[r.ID]; return !ok })
}

func (r recorder) Observed(res platform.Resource) error {
	return r.j.note(line{T: lineObserved, ID: r.op, Res: &res})
}

func (r recorder) Released(id string) error { return r.j.note(line{T: lineReleased, ID: id}) }
