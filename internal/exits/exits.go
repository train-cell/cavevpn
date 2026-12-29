// Package exits turns imported files into exits and orders exits by what was
// measured. Everything that identifies a server or unlocks it stays inside
// Spec, which only ever goes to the secret store.
package exits

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/wgconf"
)

// Import formats.
const (
	WireGuard     = "wireguard"
	ExitFile      = "cavevpn-exit"
	GatewayInvite = "gateway-invite"
)

// Kinds of exits.
const (
	KindProfile = "wireguard-profile"
	KindServer  = "own-server"
	KindHome    = "home-gateway"
)

// Spec is everything needed to connect. It holds secrets and prints as nothing.
type Spec struct {
	PrivateKey   wgconf.Key
	PublicKey    wgconf.Key
	PresharedKey *wgconf.Key
	Endpoint     string
	Addresses    []netip.Prefix
	AllowedIPs   []netip.Prefix
	DNS          []netip.Addr
	MTU          int
	Keepalive    int
	// ExpectedV4 and ExpectedV6 are the public addresses the owner of the
	// server declared or a person confirmed.
	ExpectedV4, ExpectedV6 netip.Addr
}

func (Spec) String() string   { return "(exit configuration)" }
func (Spec) GoString() string { return "(exit configuration)" }

type stored struct {
	V          int            `json:"v"`
	Private    []byte         `json:"private"`
	Public     []byte         `json:"public"`
	Preshared  []byte         `json:"preshared,omitempty"`
	Endpoint   string         `json:"endpoint"`
	Addresses  []netip.Prefix `json:"addresses"`
	AllowedIPs []netip.Prefix `json:"allowedIps"`
	DNS        []netip.Addr   `json:"dns,omitempty"`
	MTU        int            `json:"mtu,omitempty"`
	Keepalive  int            `json:"keepalive,omitempty"`
	ExpectedV4 netip.Addr     `json:"expectedV4,omitzero"`
	ExpectedV6 netip.Addr     `json:"expectedV6,omitzero"`
}

// Encode is the form for the secret store.
func (s Spec) Encode() []byte {
	o := stored{1, s.PrivateKey[:], s.PublicKey[:], nil, s.Endpoint, s.Addresses, s.AllowedIPs, s.DNS, s.MTU, s.Keepalive, s.ExpectedV4, s.ExpectedV6}
	if s.PresharedKey != nil {
		o.Preshared = s.PresharedKey[:]
	}
	b, err := json.Marshal(o)
	if err != nil {
		panic("exits: a checked configuration did not encode")
	}
	return b
}

// ErrSpec means a stored configuration is damaged.
var ErrSpec = errors.New("unreadable exit configuration")

// Decode is the reverse of Encode.
func Decode(b []byte) (Spec, error) {
	var o stored
	if json.Unmarshal(b, &o) != nil || o.V != 1 || len(o.Private) != 32 || len(o.Public) != 32 || !wgconf.ValidEndpoint(o.Endpoint) {
		return Spec{}, ErrSpec
	}
	s := Spec{PrivateKey: wgconf.Key(o.Private), PublicKey: wgconf.Key(o.Public), Endpoint: o.Endpoint, Addresses: o.Addresses, AllowedIPs: o.AllowedIPs,
		DNS: o.DNS, MTU: o.MTU, Keepalive: o.Keepalive, ExpectedV4: o.ExpectedV4, ExpectedV6: o.ExpectedV6}
	if len(o.Preshared) == 32 {
		k := wgconf.Key(o.Preshared)
		s.PresharedKey = &k
	}
	return s, nil
}

// Tag is equal for two exits that lead to the same server with the same key. It
// is keyed with a secret of this installation, so it says nothing elsewhere.
func (s Spec) Tag(key []byte) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte("exit"))
	h.Write(s.PublicKey[:])
	h.Write(s.PrivateKey[:])
	h.Write([]byte(strings.ToLower(s.Endpoint)))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Families are the IP families that go through the exit completely: there is an
// address for them and every destination is allowed.
func (s Spec) Families() []string {
	out := []string{}
	for _, f := range []struct {
		name string
		v4   bool
	}{{"ipv4", true}, {"ipv6", false}} {
		has := slices.ContainsFunc(s.Addresses, func(p netip.Prefix) bool { return p.Addr().Is4() == f.v4 })
		if has && covers(s.AllowedIPs, f.v4) {
			out = append(out, f.name)
		}
	}
	return out
}

// covers reports whether the prefixes together hold a whole address family,
// also when it is written as two halves.
func covers(ps []netip.Prefix, v4 bool) bool {
	have := map[netip.Prefix]bool{}
	bits := 128
	if v4 {
		bits = 32
	}
	for _, p := range ps {
		if p.Addr().Is4() == v4 {
			have[p.Masked()] = true
		}
	}
	for l := bits; l > 0; l-- {
		for p := range have {
			if p.Bits() != l {
				continue
			}
			b := p.Addr().AsSlice()
			b[(l-1)/8] ^= 0x80 >> ((l - 1) % 8)
			o, _ := netip.AddrFromSlice(b)
			if have[netip.PrefixFrom(o, l)] {
				up, _ := p.Addr().Prefix(l - 1)
				have[up] = true
			}
		}
	}
	for p := range have {
		if p.Bits() == 0 {
			return true
		}
	}
	return false
}

// Candidate is an inspected file before anything was stored.
type Candidate struct {
	Format     string
	Kind       string
	Label      string
	Spec       Spec
	ValidUntil *time.Time
	Warnings   []string
	Problems   []wgconf.Problem
	// DeviceKey is the public key this computer created for the file.
	DeviceKey wgconf.Key
	Raw       []byte // only for an invite, which another module reads
}

// Usable reports whether the file can be saved.
func (c Candidate) Usable() bool { return len(c.Problems) == 0 }

// Draft is what the app may show.
func (c Candidate) Draft(handle string, expires time.Time, duplicate *string) contracts.ExitDraft {
	d := contracts.ExitDraft{Handle: handle, ExpiresAt: expires.UTC().Format(time.RFC3339), SuggestedLabel: c.Label, Kind: c.Kind, Families: []string{},
		SupportedModes: []string{}, Warnings: c.Warnings, Problems: []contracts.ExitDraftProblemsItem{}, DuplicateOfExitID: duplicate}
	if d.Warnings == nil {
		d.Warnings = []string{}
	}
	for _, p := range c.Problems {
		i := contracts.ExitDraftProblemsItem{Field: p.Field, Code: p.Code}
		if p.Line > 0 {
			n := int64(p.Line)
			i.Line = &n
		}
		d.Problems = append(d.Problems, i)
	}
	if !c.Usable() {
		return d
	}
	if c.Format == GatewayInvite {
		d.SupportedModes = []string{"HOME_GATEWAY", "GATEWAY_EXIT"}
		return d
	}
	d.Families, d.SupportedModes = c.Spec.Families(), []string{"DIRECT"}
	d.ProvidesDNS = len(c.Spec.DNS) > 0
	d.HasPresharedKey = c.Spec.PresharedKey != nil
	d.ExpectedExitIPDeclared = c.Spec.ExpectedV4.IsValid() || c.Spec.ExpectedV6.IsValid()
	return d
}

// Inspect reads a file. It never fails: what is wrong is in Problems. own finds
// the private key for a public key that this computer created earlier.
func Inspect(format string, content []byte, fileName string, now time.Time, own func(wgconf.Key) (wgconf.Key, bool)) Candidate {
	c := Candidate{Format: format, Label: label(fileName)}
	switch format {
	case WireGuard:
		c.Kind = KindProfile
		var w wgconf.Config
		w, c.Problems = wgconf.Parse(content)
		if len(c.Problems) == 0 {
			c.Spec = Spec{PrivateKey: w.PrivateKey, PublicKey: w.PublicKey, PresharedKey: w.PresharedKey, Endpoint: w.Endpoint, Addresses: w.Addresses,
				AllowedIPs: w.AllowedIPs, DNS: w.DNS, MTU: w.MTU, Keepalive: w.Keepalive}
			c.Warnings = append(c.Warnings, w.Ignored...)
		}
	case ExitFile:
		c.Kind = KindServer
		c.exitFile(content, now, own)
	case GatewayInvite:
		c.Kind = KindHome
		if len(content) > 64<<10 {
			c.problem("file", wgconf.TooLarge)
		} else if len(bytes.TrimSpace(content)) == 0 {
			c.problem("file", wgconf.Empty)
		} else {
			c.Raw = bytes.Clone(content)
		}
		return c
	}
	if !c.Usable() {
		return c
	}
	f := c.Spec.Families()
	if len(f) == 0 {
		// Part of the traffic would stay outside, which none of the modes allow.
		c.problem("AllowedIPs", "NO_DEFAULT_ROUTE")
		return c
	}
	if !slices.Contains(f, "ipv4") {
		c.Warnings = append(c.Warnings, "IPV4_BLOCKED")
	}
	if !slices.Contains(f, "ipv6") {
		c.Warnings = append(c.Warnings, "IPV6_BLOCKED")
	}
	if len(c.Spec.DNS) == 0 {
		c.Warnings = append(c.Warnings, "NO_DNS")
	}
	if _, err := netip.ParseAddrPort(c.Spec.Endpoint); err != nil {
		c.Warnings = append(c.Warnings, "ENDPOINT_BY_NAME")
	}
	return c
}

func (c *Candidate) problem(field, code string) {
	c.Problems = append(c.Problems, wgconf.Problem{Field: field, Code: code})
}

func (c *Candidate) exitFile(content []byte, now time.Time, own func(wgconf.Key) (wgconf.Key, bool)) {
	if len(content) > 64<<10 {
		c.problem("file", wgconf.TooLarge)
		return
	}
	if len(bytes.TrimSpace(content)) == 0 {
		c.problem("file", wgconf.Empty)
		return
	}
	var loose map[string]json.RawMessage
	if json.Unmarshal(content, &loose) != nil {
		c.problem("file", wgconf.Malformed)
		return
	}
	for k := range loose {
		if l := strings.ToLower(k); strings.Contains(l, "private") || strings.Contains(l, "preshared") || strings.Contains(l, "secret") {
			// A server that hands out private keys is set up wrongly, and the
			// key has already travelled through who knows what.
			c.problem("file", "CONTAINS_SECRET")
			return
		}
	}
	var f contracts.ExitFile
	d := json.NewDecoder(bytes.NewReader(content))
	d.DisallowUnknownFields()
	if d.Decode(&f) != nil {
		c.problem("file", wgconf.Unknown)
		return
	}
	if f.SchemaVersion != 1 {
		c.problem("schemaVersion", "NEWER_VERSION")
		return
	}
	if f.Role != "exit" {
		c.problem("role", wgconf.Malformed)
	}
	s := &c.Spec
	var ok bool
	if s.PublicKey, ok = wgconf.ParseKey(f.ExitPublicKey); !ok {
		c.problem("exitPublicKey", wgconf.BadKey)
	}
	if c.DeviceKey, ok = wgconf.ParseKey(f.DevicePublicKey); !ok {
		c.problem("devicePublicKey", wgconf.BadKey)
	} else if s.PrivateKey, ok = own(c.DeviceKey); !ok {
		c.problem("devicePublicKey", "OTHER_DEVICE")
	}
	if s.Endpoint = f.Endpoint; !wgconf.ValidEndpoint(f.Endpoint) {
		c.problem("endpoint", wgconf.BadEndpoint)
	}
	prefixes := func(field string, in []string, mask bool) (out []netip.Prefix) {
		for _, a := range in {
			p, ok := wgconf.ParsePrefix(a)
			if !ok {
				c.problem(field, wgconf.BadAddress)
				return nil
			}
			if mask {
				p = p.Masked()
			}
			out = append(out, p)
		}
		if len(out) == 0 {
			c.problem(field, wgconf.Missing)
		}
		return out
	}
	s.Addresses, s.AllowedIPs = prefixes("deviceAddresses", f.DeviceAddresses, false), prefixes("allowedIps", f.AllowedIps, true)
	for _, a := range f.TunnelDNS {
		ip, err := netip.ParseAddr(a)
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() {
			c.problem("tunnelDns", wgconf.BadAddress)
			break
		}
		s.DNS = append(s.DNS, ip)
	}
	expected := func(field string, in *string, v4 bool) netip.Addr {
		if in == nil {
			return netip.Addr{}
		}
		a, err := netip.ParseAddr(*in)
		if err != nil || a.Is4() != v4 || a.Is4In6() {
			c.problem(field, wgconf.BadAddress)
		}
		return a
	}
	s.ExpectedV4, s.ExpectedV6 = expected("expectedEgressV4", f.ExpectedEgressV4, true), expected("expectedEgressV6", f.ExpectedEgressV6, false)
	if f.Mtu != nil {
		if s.MTU = int(*f.Mtu); s.MTU < 1280 || s.MTU > 9000 {
			c.problem("mtu", wgconf.BadNumber)
		}
	}
	if f.Keepalive != nil {
		if s.Keepalive = int(*f.Keepalive); s.Keepalive < 0 || s.Keepalive > 65535 {
			c.problem("keepalive", wgconf.BadNumber)
		}
	}
	if f.ValidUntil != nil {
		t, err := time.Parse(time.RFC3339, *f.ValidUntil)
		switch {
		case err != nil:
			c.problem("validUntil", wgconf.Malformed)
		case !now.Before(t):
			c.problem("validUntil", "EXPIRED")
		default:
			c.ValidUntil = &t
			c.Warnings = append(c.Warnings, "EXPIRES")
		}
	}
	if f.Label != nil {
		if l := CleanLabel(*f.Label); l != "" {
			c.Label = l
		}
	}
}

// PublicKey derives the public key.
func PublicKey(private wgconf.Key) (wgconf.Key, error) {
	k, err := ecdh.X25519().NewPrivateKey(private[:])
	if err != nil {
		return wgconf.Key{}, err
	}
	return wgconf.Key(k.PublicKey().Bytes()), nil
}

// Text is the usual written form of a public key.
func Text(public wgconf.Key) string { return base64.StdEncoding.EncodeToString(public[:]) }

func label(fileName string) string {
	if i := strings.LastIndexAny(fileName, `/\`); i >= 0 {
		fileName = fileName[i+1:]
	}
	for _, e := range []string{".conf", ".json", ".cavevpn-exit", ".txt"} {
		fileName = strings.TrimSuffix(fileName, e)
	}
	return CleanLabel(fileName)
}

// CleanLabel removes what does not belong into a name: control characters,
// direction marks that make text look like something else, and excess length.
func CleanLabel(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar
	}), " ")
	if r := []rune(s); len(r) > 60 {
		s = strings.TrimSpace(string(r[:60]))
	}
	return s
}

// UniqueLabel adds a number when another exit already has the name.
func UniqueLabel(want string, taken func(string) bool) string {
	name := want
	for n := 2; taken(name); n++ {
		name = want + " (" + itoa(n) + ")"
	}
	return name
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}
