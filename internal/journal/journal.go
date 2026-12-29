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
	// Asked names questions by a digest that says nothing to a reader.
	Asked []string `json:"asked,omitempty"`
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
	wrong   []string // questions whose last answer was wrong, the oldest first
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
	case lineWrong:
		for _, q := range l.Asked {
			if !slices.Contains(j.wrong, q) {
				j.wrong = append(j.wrong, q)
			}
		}
		j.wrong = j.wrong[max(0, len(j.wrong)-maxWrong):]
	case lineRight:
		j.wrong = slices.DeleteFunc(j.wrong, func(q string) bool { return slices.Contains(l.Asked, q) })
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

// write appends one line. With flush the line is on disk before it returns, and
// a failure means the change must not happen. Without flush the line only notes
// something that is already true, so a full disk cannot stop an undo.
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
	if !flush {
		j.apply(l)
	}
	n := int64(len(b))
	if j.size+n > min(compactAt, j.max) {
		if err := j.compact(); !flush {
			return nil // the compacted log already contains the note
		} else if err != nil || j.size+n > j.max {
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
		if flush {
			return ErrFull
		}
		return nil
	}
	j.size += n
	if flush {
		j.apply(l)
	}
	return nil
}

// compact rewrites the log so it holds only what still matters.
func (j *Journal) compact() error {
	var out []byte
	add := func(l line) error {
		b, err := render(l)
		out = append(out, b...)
		return err
	}
	if err := add(line{T: lineDesired, Desired: &j.desired}); err != nil {
		return err
	}
	if len(j.wrong) > 0 {
		if err := add(line{T: lineWrong, Asked: j.wrong}); err != nil {
			return err
		}
	}
	for _, o := range j.ops {
		if err := add(line{T: lineBegin, Op: &o}); err != nil {
			return err
		}
	}
	for _, id := range j.order {
		o := j.owned[id]
		if err := add(line{T: lineIntend, ID: o.OpID, Res: &o.Resource, OK: o.Observed}); err != nil {
			return err
		}
	}
	tmp := j.path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(out); err == nil {
		err = flushFile(f)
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
	j.f, j.size = f, int64(len(out))
	return nil
}

// Begin records that a transition starts. Nothing may be changed before it
// returns without an error.
func (j *Journal) Begin(op Op) error { return j.write(line{T: lineBegin, Op: &op}, true) }

// End records that a transition finished or was undone completely.
func (j *Journal) End(opID string) error { return j.write(line{T: lineEnd, ID: opID}, false) }

// SetDesired records what the person asked for.
func (j *Journal) SetDesired(d Desired) error {
	if j.Desired() == d {
		return nil
	}
	return j.write(line{T: lineDesired, Desired: &d}, true)
}

// Desired returns what the person asked for last.
func (j *Journal) Desired() Desired {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.desired
}

// SetWrong records that a question got a wrong answer. It is remembered also
// when it cannot be written: then it lasts for as long as this process.
func (j *Journal) SetWrong(question string) error {
	if j.Wrong(question) {
		return nil
	}
	l := line{T: lineWrong, Asked: []string{question}}
	err := j.write(l, true)
	if err != nil {
		j.mu.Lock()
		j.apply(l)
		j.mu.Unlock()
	}
	return err
}

// SetRight records that a question got the right answer. If a power cut loses
// that, the question is only asked once more.
func (j *Journal) SetRight(question string) {
	if j.Wrong(question) {
		_ = j.write(line{T: lineRight, Asked: []string{question}}, false)
	}
}

// Wrong reports whether the last answer to a question was wrong. No answer
// changes nothing about that.
func (j *Journal) Wrong(question string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Contains(j.wrong, question)
}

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
	if res.ID == "" || res.Kind == "" {
		return errors.New("resource without identity")
	}
	return r.j.write(line{T: lineIntend, ID: r.op, Res: &res}, true)
}

// IntendAll records several planned changes at the cost of one flush. All of
// them are on the disk before it returns, and none of them may start earlier.
func (r recorder) IntendAll(all []platform.Resource) error {
	if len(all) == 0 {
		return nil
	}
	for _, res := range all {
		if res.ID == "" || res.Kind == "" {
			return errors.New("resource without identity")
		}
	}
	return r.j.write(line{T: lineIntend, ID: r.op, All: all}, true)
}

func (r recorder) Observed(res platform.Resource) error {
	return r.j.write(line{T: lineObserved, ID: r.op, Res: &res}, false)
}

func (r recorder) Released(id string) error { return r.j.write(line{T: lineReleased, ID: id}, false) }
