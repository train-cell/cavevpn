package dns

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"slices"
)

// ErrIndex means an index file is damaged or from another version.
var ErrIndex = errors.New("damaged rule index")

// Index is an immutable, sorted set of rules. It is one block of bytes, so a
// process can map a file instead of building anything, and it costs the
// garbage collector nothing.
//
// Layout: magic, count, key bytes, SHA-256 of everything after the header,
// count+1 offsets, keys. The top bit of an offset marks a rule that also covers
// the names below.
type Index struct {
	n    int
	off  []byte
	keys []byte
	sum  string
	raw  []byte
}

const (
	indexMagic  = "CVPNIX01"
	indexHeader = 8 + 4 + 4 + sha256.Size
	belowFlag   = 1 << 31
	maxKeys     = 1 << 30
)

// OpenIndex checks b and returns an index that uses it in place.
func OpenIndex(b []byte) (*Index, error) {
	if len(b) < indexHeader+4 || string(b[:8]) != indexMagic {
		return nil, ErrIndex
	}
	n := int(binary.LittleEndian.Uint32(b[8:]))
	size := int(binary.LittleEndian.Uint32(b[12:]))
	if n > maxKeys/4 || size > maxKeys || len(b) != indexHeader+4*(n+1)+size {
		return nil, ErrIndex
	}
	sum := sha256.Sum256(b[indexHeader:])
	if !bytes.Equal(sum[:], b[16:indexHeader]) {
		return nil, ErrIndex
	}
	x := &Index{n: n, off: b[indexHeader : indexHeader+4*(n+1)], keys: b[indexHeader+4*(n+1):], sum: hex.EncodeToString(sum[:]), raw: b}
	prev := uint32(0)
	for i := 0; i <= n; i++ {
		o := x.offset(i)
		if o < prev || int(o) > size {
			return nil, ErrIndex
		}
		prev = o
	}
	if int(prev) != size {
		return nil, ErrIndex
	}
	return x, nil
}

func (x *Index) offset(i int) uint32 {
	return binary.LittleEndian.Uint32(x.off[4*i:]) &^ belowFlag
}

func (x *Index) key(i int) []byte { return x.keys[x.offset(i):x.offset(i+1)] }

func (x *Index) below(i int) bool {
	return binary.LittleEndian.Uint32(x.off[4*i:])&belowFlag != 0
}

// Len returns the number of rules.
func (x *Index) Len() int {
	if x == nil {
		return 0
	}
	return x.n
}

// Sum identifies the content.
func (x *Index) Sum() string { return x.sum }

// Bytes is the file form of the index.
func (x *Index) Bytes() []byte { return x.raw }

// search returns the first position in [lo, hi) whose key is not less than k.
func (x *Index) search(k []byte, lo, hi int) int {
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if bytes.Compare(x.key(m), k) < 0 {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo
}

// Match finds the rule that covers key and returns its position. The broadest
// rule wins, which is also the one a person would have to know about.
func (x *Index) Match(key []byte) (int, bool) {
	if x == nil || x.n == 0 {
		return 0, false
	}
	lo, hi := 0, x.n
	for end := 0; end <= len(key); end++ {
		if end < len(key) && key[end] != sep {
			continue
		}
		lo = x.search(key[:end], lo, hi)
		if lo == x.n {
			return 0, false
		}
		if k := x.key(lo); bytes.Equal(k, key[:end]) && (end == len(key) || x.below(lo)) {
			return lo, true
		} else if !bytes.HasPrefix(k, key[:end]) {
			return 0, false // nothing at or below this name
		}
	}
	return 0, false
}

// Rule returns the name of rule i and whether it covers the names below.
func (x *Index) Rule(i int) (name string, below bool) { return nameOf(x.key(i)), x.below(i) }

// Each calls fn for every rule at or below parent. An empty parent means all.
func (x *Index) Each(parent []byte, fn func(name string, below bool)) {
	if x == nil {
		return
	}
	i := 0
	if len(parent) > 0 {
		i = x.search(parent, 0, x.n)
	}
	for ; i < x.n; i++ {
		k := x.key(i)
		if len(parent) > 0 && !under(k, parent) {
			return
		}
		fn(nameOf(k), x.below(i))
	}
}

// Builder collects rules in any order.
type Builder struct {
	keys []byte
	ents []entry
}

type entry struct {
	head  uint64 // the first bytes of the key, to compare without a jump
	start uint32
	size  uint16
	below bool
}

// Add adds a clean name. It reports false when the index would grow too large.
func (b *Builder) Add(name string, below bool) bool {
	start := len(b.keys)
	if start+len(name) > maxKeys {
		return false
	}
	b.keys = AppendKey(b.keys, name)
	k := b.keys[start:]
	var head [8]byte
	copy(head[:], k)
	b.ents = append(b.ents, entry{binary.BigEndian.Uint64(head[:]), uint32(start), uint16(len(k)), below})
	return true
}

// Build sorts the rules, drops the ones a broader rule already covers and
// returns the index. The builder is empty afterwards.
func (b *Builder) Build() *Index {
	keys, ents := b.keys, b.ents
	b.keys, b.ents = nil, nil
	at := func(e entry) []byte { return keys[e.start : e.start+uint32(e.size)] }
	slices.SortFunc(ents, func(p, q entry) int {
		if p.head != q.head {
			return cmp.Compare(p.head, q.head)
		}
		if c := bytes.Compare(at(p), at(q)); c != 0 {
			return c
		}
		if p.below == q.below {
			return 0
		} else if p.below {
			return -1
		}
		return 1
	})
	n, size := 0, 0
	var last []byte
	broad := false
	for _, e := range ents {
		k := at(e)
		if last != nil && (bytes.Equal(k, last) || broad && under(k, last)) {
			continue
		}
		last, broad = k, e.below
		ents[n] = e
		n++
		size += len(k)
	}
	ents = ents[:n]
	raw := make([]byte, indexHeader+4*(n+1)+size)
	copy(raw, indexMagic)
	binary.LittleEndian.PutUint32(raw[8:], uint32(n))
	binary.LittleEndian.PutUint32(raw[12:], uint32(size))
	off := raw[indexHeader:]
	dst := raw[indexHeader+4*(n+1):]
	pos := 0
	for i, e := range ents {
		o := uint32(pos)
		if e.below {
			o |= belowFlag
		}
		binary.LittleEndian.PutUint32(off[4*i:], o)
		pos += copy(dst[pos:], at(e))
	}
	binary.LittleEndian.PutUint32(off[4*n:], uint32(pos))
	sum := sha256.Sum256(raw[indexHeader:])
	copy(raw[16:], sum[:])
	x, err := OpenIndex(raw)
	if err != nil {
		panic("dns: the index builder wrote an invalid index")
	}
	return x
}

// WriteTo writes the file form of the index.
func (x *Index) WriteTo(w io.Writer) (int64, error) {
	n, err := w.Write(x.raw)
	return int64(n), err
}
