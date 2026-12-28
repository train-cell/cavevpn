// Package hostsetup turns a Linux machine into a gateway or an exit server and
// back again. It first looks, then writes a plan a person can read, and only
// then changes something. Whatever it changes returns by itself when nobody
// confirms it over a new connection, or when the machine restarts before that.
package hostsetup

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"os"
	"path"
	"slices"

	"github.com/train-cell/cavevpn/internal/gatewayhost"
	"github.com/train-cell/cavevpn/internal/gatewaystore"
	"github.com/train-cell/cavevpn/internal/netstate"
)

// Interface is one network interface of the machine.
type Interface struct {
	Name      string
	Addresses []netip.Prefix
}

// Socket is a service that others could reach.
type Socket struct {
	netstate.Port
	Address netip.Addr // unspecified means every address
	Program string     // empty when unknown
}

// Session is the SSH connection this program runs in.
type Session struct {
	Port    uint16 // of the server side, zero when it could not be found
	Started uint64 // ticks since the machine started
}

// Facts is what was found on the machine. Collecting them changes nothing.
type Facts struct {
	Interfaces []Interface
	Default4   string // interface of the default route
	Default6   string
	Source4    netip.Addr // the address the machine would use for the Internet
	Source6    netip.Addr
	Routes     []netip.Prefix // everything except default routes
	Listening  []Socket
	SSH        *Session
	Missing    []string // programs the package needs
}

// Options are the owner's own choices. Zero values are worked out.
type Options struct {
	Role       netstate.Role
	Name       string
	Interface  string // towards the Internet
	LAN        string
	Port       uint16
	Endpoint   netip.Addr
	Egress4    netip.Addr // what websites see, when the machine cannot know it
	Egress6    netip.Addr
	SSHPort    uint16
	Keep       []netstate.Port
	Shared     bool
	Tunnel4    netip.Prefix
	ResolverID string
	Resolver   *netstate.Upstream // an own encrypted resolver
	Files      map[string][]byte  // what the own resolver brings along
	// Last is the setup that was removed while its keys and records stayed.
	// The devices still know its addresses.
	Last *netstate.Host
}

// Plan is what will happen.
type Plan struct {
	Host    netstate.Host
	Opens   []netstate.Port // new
	Stays   []netstate.Port // reachable before and after
	Closes  []Socket        // reachable before, not after
	Notes   []string        // fixed words, shown in the reader's language
	Changes bool            // false when the machine is set up like this already
	Files   map[string][]byte
}

// ReadResolver takes the owner's description of an own encrypted resolver.
// Certificates and trust anchors it names are kept as copies in our folder:
// the resolver may read nothing else on this machine, and it has to go on when
// somebody tidies up the originals. The content is part of the name, so going
// back to an earlier setup also goes back to its files.
func (o *Options) ReadResolver(file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var up netstate.Upstream
	if err := gatewaystore.Strict(b, &up); err != nil {
		return err
	}
	files := map[string][]byte{}
	for _, f := range []*string{&up.CAFile, &up.TrustAnchorFile} {
		if *f == "" {
			continue
		}
		b, err := os.ReadFile(*f)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		*f = path.Join(gatewayhost.ResolverDir, hex.EncodeToString(sum[:8]))
		files[*f] = b
	}
	o.Resolver, o.Files = &up, files
	return nil
}

// Problem stops a plan. Detail is a value to show, such as a port or a range.
type Problem struct {
	Code   string
	Detail string
}

func (p *Problem) Error() string {
	if p.Detail == "" {
		return p.Code
	}
	return p.Code + ": " + p.Detail
}

func stop(code string, detail any) error { return &Problem{code, fmt.Sprint(detail)} }

// DefaultPort is the usual port of WireGuard.
const DefaultPort = 51820

var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

// public reports whether the Internet can reach an address directly.
func public(a netip.Addr) bool {
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !carrierNAT.Contains(a)
}

// Make works out a plan. before is the present setup, or nil.
func Make(f Facts, o Options, before *netstate.Host) (Plan, error) {
	var p Plan
	if len(f.Missing) > 0 {
		return p, stop("programs-missing", f.Missing[0])
	}
	h := netstate.Host{SchemaVersion: netstate.SchemaVersion, Role: o.Role, Name: o.Name, ListenPort: o.Port, Dedicated: !o.Shared}
	if before != nil {
		if before.Role != o.Role {
			return p, stop("other-role", before.Role)
		}
		// What the owner does not mention stays the way it is.
		h = *before
		if o.Name != "" {
			h.Name = o.Name
		}
		if o.Port != 0 {
			h.ListenPort = o.Port
		}
		h.Dedicated = !o.Shared && h.Dedicated
	}
	if before != nil || o.Last != nil && o.Last.Role != o.Role {
		o.Last = nil
	}
	if o.Last != nil {
		if h.Name == "" {
			h.Name = o.Last.Name
		}
		if h.ListenPort == 0 {
			h.ListenPort = o.Last.ListenPort
		}
	}
	if h.Name == "" {
		h.Name = "Cave VPN"
	}
	if h.ListenPort == 0 {
		h.ListenPort = DefaultPort
	}
	if err := p.interfaces(f, o, &h, before != nil); err != nil {
		return p, err
	}
	if err := p.ports(f, o, &h, before); err != nil {
		return p, err
	}
	if err := p.tunnel(f, o, &h, before); err != nil {
		return p, err
	}
	switch {
	case o.Resolver != nil:
		h.Upstream, p.Files = *o.Resolver, o.Files
	case o.ResolverID != "" || before == nil:
		id := o.ResolverID
		if id == "" {
			id = gatewayhost.Resolvers[0].ProviderID
		}
		r, ok := gatewayhost.ResolverByID(id)
		if !ok {
			return p, stop("resolver", id)
		}
		h.Upstream = r.Upstream
	}
	if err := h.Validate(); err != nil {
		return p, stop("not-valid", err)
	}
	p.Host = h
	p.Changes = before == nil || !same(*before, h)
	return p, nil
}

func same(a, b netstate.Host) bool {
	return fmt.Sprintf("%+v", a) == fmt.Sprintf("%+v", b)
}

func (p *Plan) note(code string) {
	if !slices.Contains(p.Notes, code) {
		p.Notes = append(p.Notes, code)
	}
}

func (p *Plan) interfaces(f Facts, o Options, h *netstate.Host, again bool) error {
	known := func(name string) bool {
		return slices.ContainsFunc(f.Interfaces, func(i Interface) bool { return i.Name == name })
	}
	if !again || o.Interface != "" {
		if h.WANIface = o.Interface; h.WANIface == "" {
			h.WANIface = f.Default4
		}
		if h.WANIface == "" {
			h.WANIface = f.Default6
		}
	}
	if h.WANIface == "" {
		return stop("no-internet", "")
	}
	if !known(h.WANIface) {
		return stop("interface", h.WANIface)
	}
	if h.Role == netstate.RoleGateway {
		if !again || o.LAN != "" {
			if h.LANIface = o.LAN; h.LANIface == "" {
				h.LANIface = h.WANIface // one cable, like most machines at home
			}
		}
		if !known(h.LANIface) {
			return stop("interface", h.LANIface)
		}
		if h.LANIface == h.WANIface {
			p.note("one-interface")
		}
	}
	if again && !o.Endpoint.IsValid() {
		return nil
	}
	h.Endpoints = nil
	if h.Role == netstate.RoleGateway {
		for _, i := range f.Interfaces {
			if i.Name != h.LANIface {
				continue
			}
			for _, a := range i.Addresses {
				// Only what the rules let in: private addresses of the local network.
				if a.Addr().IsPrivate() {
					h.Endpoints = append(h.Endpoints, a.Addr())
				}
			}
		}
		if o.Endpoint.IsValid() {
			h.Endpoints = append([]netip.Addr{o.Endpoint}, slices.DeleteFunc(h.Endpoints, func(a netip.Addr) bool { return a == o.Endpoint })...)
		}
		if len(h.Endpoints) == 0 {
			return stop("no-local-address", h.LANIface)
		}
		h.Endpoints = h.Endpoints[:min(len(h.Endpoints), 4)]
		return nil
	}
	h.Public4, h.Public6 = netip.Addr{}, netip.Addr{}
	for _, a := range []netip.Addr{f.Source4, f.Source6} {
		if public(a) {
			h.Endpoints = append(h.Endpoints, a)
			if a.Is4() {
				h.Public4 = a
			} else {
				h.Public6 = a
			}
		}
	}
	if o.Endpoint.IsValid() {
		h.Endpoints = append([]netip.Addr{o.Endpoint}, slices.DeleteFunc(h.Endpoints, func(a netip.Addr) bool { return a == o.Endpoint })...)
	}
	if len(h.Endpoints) == 0 {
		// Behind the address translation of a provider the machine does not know
		// its own public address, and nobody is asked without permission.
		return stop("endpoint-needed", f.Source4)
	}
	if o.Egress4.IsValid() {
		h.Public4 = o.Egress4
	}
	if o.Egress6.IsValid() {
		h.Public6 = o.Egress6
	}
	if f.Source4.IsValid() && !h.Public4.IsValid() || f.Source6.IsValid() && !h.Public6.IsValid() {
		p.note("egress-unknown")
	}
	if !f.Source6.IsValid() {
		p.note("no-ipv6")
	}
	if !f.Source4.IsValid() {
		p.note("no-ipv4")
	}
	return nil
}

// outside reports whether other machines can reach a service.
func outside(s Socket) bool {
	return !s.Address.IsLoopback() && !s.Address.IsLinkLocalUnicast() && !s.Address.IsMulticast()
}

func (p *Plan) ports(f Facts, o Options, h *netstate.Host, before *netstate.Host) error {
	heard := func(port netstate.Port) bool {
		return slices.ContainsFunc(f.Listening, func(s Socket) bool { return s.Port == port && outside(s) })
	}
	own := func(port netstate.Port) bool {
		return port == netstate.Port{Protocol: "udp", Port: h.ListenPort} || before != nil && port == netstate.Port{Protocol: "udp", Port: before.ListenPort}
	}
	if (before == nil || before.ListenPort != h.ListenPort) && heard(netstate.Port{Protocol: "udp", Port: h.ListenPort}) {
		return stop("port-taken", h.ListenPort)
	}

	// The way back in comes first. A port nobody listens on is a mistake that
	// would lock the owner out.
	if before == nil || o.SSHPort != 0 {
		h.Management = nil
		var ssh []uint16
		switch {
		case o.SSHPort != 0:
			ssh = []uint16{o.SSHPort}
			if f.SSH != nil && f.SSH.Port != 0 && f.SSH.Port != o.SSHPort {
				p.note("this-session-uses-another-port")
			}
		case f.SSH != nil && f.SSH.Port != 0:
			ssh = []uint16{f.SSH.Port}
		default:
			for _, s := range f.Listening {
				if s.Protocol == "tcp" && outside(s) && (s.Program == "sshd" || s.Port.Port == 22) && !slices.Contains(ssh, s.Port.Port) {
					ssh = append(ssh, s.Port.Port)
				}
			}
		}
		for _, n := range ssh {
			port := netstate.Port{Protocol: "tcp", Port: n}
			if !heard(port) {
				return stop("ssh-port-silent", n)
			}
			h.Management = append(h.Management, port)
		}
		if len(ssh) == 0 {
			if f.SSH != nil {
				return stop("ssh-port-unknown", "")
			}
			p.note("no-ssh")
		}
	}
	if o.Keep != nil {
		h.KeepOpen = slices.Clone(o.Keep)
	}
	for _, x := range h.KeepOpen {
		if !heard(x) {
			p.note("kept-port-is-silent")
		}
	}
	if !h.Dedicated {
		p.note("shared")
	}
	p.Opens = []netstate.Port{{Protocol: "udp", Port: h.ListenPort}}
	p.Stays = append(slices.Clone(h.Management), h.KeepOpen...)
	for _, s := range f.Listening {
		lease := s.Protocol == "udp" && (s.Port.Port == 68 || s.Port.Port == 546) // the machine's own address
		if h.Dedicated && outside(s) && !own(s.Port) && !lease && !slices.Contains(p.Stays, s.Port) &&
			!slices.ContainsFunc(p.Closes, func(c Socket) bool { return c.Port == s.Port }) {
			p.Closes = append(p.Closes, s)
		}
	}
	slices.SortFunc(p.Closes, func(a, b Socket) int { return int(a.Port.Port) - int(b.Port.Port) })
	return nil
}

func (p *Plan) tunnel(f Facts, o Options, h *netstate.Host, before *netstate.Host) error {
	taken := func(x netip.Prefix) *netip.Prefix {
		if before != nil && (x == before.Tunnel4 || x == before.Tunnel6) {
			return nil // it is ours
		}
		check := slices.Clone(f.Routes)
		for _, i := range f.Interfaces {
			for _, a := range i.Addresses {
				check = append(check, a.Masked())
			}
		}
		for _, r := range check {
			if r.Overlaps(x) {
				return &r
			}
		}
		return nil
	}
	if last := o.Last; last != nil && !o.Tunnel4.IsValid() {
		if taken(last.Tunnel4) == nil && taken(last.Tunnel6) == nil {
			h.Tunnel4, h.Tunnel6 = last.Tunnel4, last.Tunnel6
			return nil
		}
		p.note("devices-join-again")
	}
	switch {
	case o.Tunnel4.IsValid():
		h.Tunnel4 = o.Tunnel4.Masked()
	case before == nil:
		// A random range, so that two homes, or a home and an exit server, do
		// not meet in the same one. Each role has its own half.
		base := uint32(10<<24 | 64<<16)
		if h.Role == netstate.RoleExit {
			base = 10<<24 | 128<<16
		}
		for range 256 {
			n, err := random(1 << 14)
			if err != nil {
				return err
			}
			a := base + uint32(n)<<8
			h.Tunnel4 = netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(a >> 24), byte(a >> 16), byte(a >> 8), 0}), 24)
			if taken(h.Tunnel4) == nil {
				break
			}
		}
	}
	if r := taken(h.Tunnel4); r != nil {
		return stop("range-taken", fmt.Sprintf("%s %s", h.Tunnel4, r))
	}
	if before == nil {
		var b [16]byte
		if _, err := rand.Read(b[1:8]); err != nil {
			return err
		}
		b[0] = 0xfd
		h.Tunnel6 = netip.PrefixFrom(netip.AddrFrom16(b), 64)
	}
	if r := taken(h.Tunnel6); r != nil {
		return stop("range-taken", fmt.Sprintf("%s %s", h.Tunnel6, r))
	}
	return nil
}

func random(n int64) (int64, error) {
	x, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		return 0, err
	}
	return x.Int64(), nil
}

// IsProblem returns the problem inside an error.
func IsProblem(err error) (*Problem, bool) {
	var p *Problem
	return p, errors.As(err, &p)
}
