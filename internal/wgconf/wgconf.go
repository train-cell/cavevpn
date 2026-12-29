// Package wgconf reads WireGuard configuration files the way a stranger's file
// has to be read: only known settings, no commands, and every problem reported
// with its line but never with what the line says.
package wgconf

import (
	"bytes"
	"encoding/base64"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxBytes is the largest file that is read.
const MaxBytes = 1 << 20

const maxProblems = 50

// Problem codes.
const (
	Empty       = "EMPTY"
	TooLarge    = "TOO_LARGE"
	NotText     = "NOT_TEXT"
	Forbidden   = "FORBIDDEN_DIRECTIVE" // runs commands or changes routing by itself
	Unknown     = "UNKNOWN_DIRECTIVE"
	Section     = "UNKNOWN_SECTION"
	Malformed   = "MALFORMED_LINE"
	Duplicate   = "DUPLICATE"
	Missing     = "MISSING"
	BadKey      = "INVALID_KEY"
	BadAddress  = "INVALID_ADDRESS"
	BadEndpoint = "INVALID_ENDPOINT"
	BadNumber   = "INVALID_NUMBER"
	Peers       = "MULTIPLE_PEERS"
)

// Problem is one reason why a file cannot be used.
type Problem struct {
	Field string
	Code  string
	Line  int // 0 when it concerns the whole file
}

// Key is a WireGuard key. It prints as nothing, so it cannot end up in a log.
type Key [32]byte

func (Key) String() string   { return "(key)" }
func (Key) GoString() string { return "(key)" }

// Config is a file that can be used.
type Config struct {
	PrivateKey   Key
	Addresses    []netip.Prefix
	DNS          []netip.Addr
	MTU          int
	PublicKey    Key
	PresharedKey *Key
	Endpoint     string
	AllowedIPs   []netip.Prefix
	Keepalive    int
	// Ignored lists settings that are harmless and have no effect here.
	Ignored []string
}

var forbidden = map[string]bool{"preup": true, "postup": true, "predown": true, "postdown": true, "table": true, "saveconfig": true, "fwmark": true}

// names are how settings are written in a problem report. A name that is not in
// here is never repeated.
var names = map[string]string{
	"privatekey": "PrivateKey", "address": "Address", "listenport": "ListenPort", "dns": "DNS", "mtu": "MTU",
	"publickey": "PublicKey", "presharedkey": "PresharedKey", "endpoint": "Endpoint", "allowedips": "AllowedIPs", "persistentkeepalive": "PersistentKeepalive",
	"preup": "PreUp", "postup": "PostUp", "predown": "PreDown", "postdown": "PostDown", "table": "Table", "saveconfig": "SaveConfig", "fwmark": "FwMark",
}

var inSection = map[string]string{
	"privatekey": "interface", "address": "interface", "listenport": "interface", "dns": "interface", "mtu": "interface",
	"publickey": "peer", "presharedkey": "peer", "endpoint": "peer", "allowedips": "peer", "persistentkeepalive": "peer",
}

// ParseKey reads a key in its usual form.
func ParseKey(s string) (Key, bool) {
	var k Key
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != len(k) {
		return k, false
	}
	copy(k[:], b)
	clear(b)
	return k, k != Key{}
}

// Parse reads a file. With any problem the configuration is empty.
func Parse(b []byte) (Config, []Problem) {
	switch {
	case len(b) > MaxBytes:
		return Config{}, []Problem{{"file", TooLarge, 0}}
	case len(bytes.TrimSpace(b)) == 0:
		return Config{}, []Problem{{"file", Empty, 0}}
	case !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0:
		return Config{}, []Problem{{"file", NotText, 0}}
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	p := parser{seen: map[string]bool{}}
	n := 0
	for line := range strings.Lines(string(b)) {
		n++
		p.line(strings.TrimSpace(line), n)
	}
	p.finish()
	if len(p.problems) > 0 {
		return Config{}, p.problems
	}
	return p.c, nil
}

type parser struct {
	c        Config
	section  string
	peers    int
	ifaces   int
	seen     map[string]bool
	problems []Problem
}

func (p *parser) bad(field, code string, line int) {
	if len(p.problems) < maxProblems {
		p.problems = append(p.problems, Problem{field, code, line})
	}
}

func (p *parser) line(s string, n int) {
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if s == "" || s[0] == ';' {
		return
	}
	if s[0] == '[' {
		switch strings.ToLower(s) {
		case "[interface]":
			p.section = "interface"
			if p.ifaces++; p.ifaces > 1 {
				p.bad("Interface", Duplicate, n)
			}
		case "[peer]":
			p.section = "peer"
			if p.peers++; p.peers == 2 {
				p.bad("Peer", Peers, n)
			}
		default:
			p.section = "unknown"
			p.bad("section", Section, n)
		}
		return
	}
	if p.section == "unknown" || p.peers > 1 && p.section == "peer" {
		return // the section is already a problem
	}
	k, v, ok := strings.Cut(s, "=")
	k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
	name := names[k]
	switch {
	case !ok:
		p.bad("line", Malformed, n)
		return
	case forbidden[k]:
		p.bad(name, Forbidden, n)
		return
	case name == "":
		p.bad("directive", Unknown, n)
		return
	case inSection[k] != p.section:
		p.bad(name, Malformed, n)
		return
	case v == "":
		p.bad(name, Missing, n)
		return
	}
	if p.seen[k] && k != "address" && k != "allowedips" && k != "dns" {
		p.bad(name, Duplicate, n)
		return
	}
	p.seen[k] = true
	switch k {
	case "privatekey", "publickey", "presharedkey":
		key, ok := ParseKey(v)
		if !ok {
			p.bad(name, BadKey, n)
			return
		}
		switch k {
		case "privatekey":
			p.c.PrivateKey = key
		case "publickey":
			p.c.PublicKey = key
		default:
			p.c.PresharedKey = &key
		}
	case "address", "allowedips":
		for _, part := range strings.Split(v, ",") {
			a, ok := ParsePrefix(strings.TrimSpace(part))
			if !ok {
				p.bad(name, BadAddress, n)
				return
			}
			if k == "address" {
				p.c.Addresses = append(p.c.Addresses, a)
			} else {
				p.c.AllowedIPs = append(p.c.AllowedIPs, a.Masked())
			}
		}
	case "dns":
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			a, err := netip.ParseAddr(part)
			switch {
			case err == nil && a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast():
				p.c.DNS = append(p.c.DNS, a)
			case err != nil && part != "" && strings.Trim(strings.ToLower(part), "abcdefghijklmnopqrstuvwxyz0123456789.-") == "" && strings.ContainsAny(strings.ToLower(part), "abcdefghijklmnopqrstuvwxyz"):
				p.c.Ignored = append(p.c.Ignored, "SEARCH_DOMAIN_IGNORED")
			default:
				p.bad(name, BadAddress, n)
				return
			}
		}
	case "endpoint":
		if !ValidEndpoint(v) {
			p.bad(name, BadEndpoint, n)
			return
		}
		p.c.Endpoint = v
	case "mtu":
		p.c.MTU = p.number(v, name, 1280, 9000, n)
	case "listenport":
		p.number(v, name, 0, 65535, n)
		p.c.Ignored = append(p.c.Ignored, "LISTEN_PORT_IGNORED")
	case "persistentkeepalive":
		if strings.EqualFold(v, "off") {
			v = "0"
		}
		p.c.Keepalive = p.number(v, name, 0, 65535, n)
	}
}

func (p *parser) number(v, name string, low, high, line int) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < low || n > high {
		p.bad(name, BadNumber, line)
		return 0
	}
	return n
}

func (p *parser) finish() {
	need := func(k string) {
		if !p.seen[k] {
			p.bad(names[k], Missing, 0)
		}
	}
	if p.ifaces == 0 {
		p.bad("Interface", Missing, 0)
	} else {
		need("privatekey")
		need("address")
	}
	switch p.peers {
	case 0:
		p.bad("Peer", Missing, 0)
	case 1:
		need("publickey")
		need("endpoint")
		need("allowedips")
	}
}

// ParsePrefix reads an address with or without a length.
func ParsePrefix(s string) (netip.Prefix, bool) {
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), true
	}
	p, err := netip.ParsePrefix(s)
	if err != nil || p.Addr().Is4In6() {
		return netip.Prefix{}, false
	}
	return p, true
}

// ValidEndpoint accepts "host:port" with an address or a name.
func ValidEndpoint(s string) bool {
	host, port, err := net.SplitHostPort(s)
	n, err2 := strconv.Atoi(port)
	if err != nil || err2 != nil || n < 1 || n > 65535 || len(host) == 0 || len(host) > 253 {
		return false
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast()
	}
	if strings.Trim(strings.ToLower(host), "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
	}
	return true
}
