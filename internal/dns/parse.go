package dns

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// Format says how a list is written.
type Format int

const (
	// Domains is one name per line. "*.example" and "example" mean the same.
	Domains Format = iota
	// Hosts is the format of a hosts file. It names single hosts.
	Hosts
)

// List errors. They describe the file, never a line of it.
var (
	ErrListEmpty    = errors.New("list has no rules")
	ErrListBroken   = errors.New("list is not in the expected format")
	ErrListTooLarge = errors.New("list is too large")
	ErrListShort    = errors.New("list has fewer entries than it says")
)

const maxLineBytes = 1024

// ParseOptions describe a list.
type ParseOptions struct {
	Format Format
	// Below makes every rule of a Domains list cover the names below it.
	Below    bool
	MaxRules int // 0 means two million
}

// ParseStats counts what was in a list.
type ParseStats struct {
	Rules   int // accepted names
	Skipped int // lines that are not a usable name
	// Version and Declared come from the comments many lists start with.
	Version  string
	Declared int // number of entries the list says it has
}

// Parse reads a list as a stream and adds its rules to b. It fails when more
// than one line in twenty is unusable, because then the file is something else,
// such as the login page of a hotel network.
func Parse(r io.Reader, o ParseOptions, b *Builder) (ParseStats, error) {
	if o.MaxRules == 0 {
		o.MaxRules = 2_000_000
	}
	var st ParseStats
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			// Longer than any list has. Skip the rest of it without keeping it.
			for err == bufio.ErrBufferFull {
				_, err = br.ReadSlice('\n')
			}
			st.Skipped++
			line = nil
		}
		if len(line) > 0 && !parseLine(line, o, b, &st) {
			return st, ErrListTooLarge
		}
		if st.Rules > o.MaxRules {
			return st, ErrListTooLarge
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return st, err
		}
	}
	if st.Skipped > 10 && st.Skipped*20 > st.Rules+st.Skipped {
		return st, ErrListBroken
	}
	if st.Rules == 0 {
		return st, ErrListEmpty
	}
	if st.Rules+st.Skipped < st.Declared-st.Declared/50 {
		return st, ErrListShort
	}
	return st, nil
}

var (
	versionLine  = regexp.MustCompile(`^# Version: ([0-9A-Za-z.-]{1,40})\s*$`)
	declaredLine = regexp.MustCompile(`^# Number of (?:entries|unique domains): ([0-9,]{1,12})\s*$`)
)

func parseHeader(line []byte, st *ParseStats) {
	if m := versionLine.FindSubmatch(line); m != nil {
		st.Version = string(m[1])
	} else if m := declaredLine.FindSubmatch(line); m != nil {
		st.Declared, _ = strconv.Atoi(strings.ReplaceAll(string(m[1]), ",", ""))
	}
}

func parseLine(line []byte, o ParseOptions, b *Builder, st *ParseStats) bool {
	if line[0] == '#' && st.Rules == 0 {
		parseHeader(line, st)
	}
	if i := bytes.IndexByte(line, '#'); i >= 0 {
		line = line[:i]
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] == '!' || line[0] == ';' {
		return true
	}
	if len(line) > maxLineBytes {
		st.Skipped++
		return true
	}
	if o.Format == Hosts {
		ip, rest, _ := bytes.Cut(line, []byte{' '})
		if t := bytes.IndexByte(ip, '\t'); t >= 0 {
			ip, rest = line[:t], line[t+1:]
		}
		if _, err := netip.ParseAddr(string(ip)); err != nil {
			st.Skipped++
			return true
		}
		for _, f := range bytes.Fields(rest) {
			if hostsHeader(f) {
				continue
			}
			if !addRule(f, false, b, st) {
				return false
			}
		}
		return true
	}
	below := o.Below
	if bytes.HasPrefix(line, []byte("*.")) {
		line, below = line[2:], true
	}
	return addRule(line, below, b, st)
}

// hostsHeader recognises the entries every hosts file starts with.
func hostsHeader(f []byte) bool {
	switch string(f) {
	case "localhost", "localhost.localdomain", "local", "broadcasthost", "ip6-localhost", "ip6-loopback",
		"ip6-localnet", "ip6-mcastprefix", "ip6-allnodes", "ip6-allrouters", "ip6-allhosts", "0.0.0.0":
		return true
	}
	return false
}

func addRule(name []byte, below bool, b *Builder, st *ParseStats) bool {
	name = bytes.TrimSuffix(name, []byte{'.'})
	s := ""
	if plain(string(name)) {
		if clean(name) {
			s = string(name)
		}
	} else if a, err := idna.Lookup.ToASCII(string(name)); err == nil && clean([]byte(a)) {
		s = a
	}
	// A rule for "co.uk" would take a whole country off the Internet. No list
	// means that, so it is a mistake or an attack.
	if s == "" || SharedSuffix(s) {
		st.Skipped++
		return true
	}
	if !b.Add(s, below) {
		return false
	}
	st.Rules++
	return true
}

// SharedSuffix reports whether a name is an ending like "com" or "co.uk" that
// belongs to many people.
func SharedSuffix(name string) bool {
	suffix, icann := publicsuffix.PublicSuffix(name)
	return icann && suffix == name
}
