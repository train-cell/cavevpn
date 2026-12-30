// Package pathsize finds out how large a packet can be on the way through a
// tunnel. Where large ones get lost and nobody says so, small answers arrive and
// pages hang.
//
// It asks the other end of the tunnel itself, with an echo as "ping" sends it,
// and nobody else. The echo comes back in the same size, so both directions are
// looked at.
package pathsize

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

var (
	// ErrNoAnswer means that not even a small echo came back. Many servers answer
	// none, and nothing is wrong with them.
	ErrNoAnswer = errors.New("the other end answers no echo")
	// ErrNoTunnel means that no network card has these addresses.
	ErrNoTunnel = errors.New("there is no such tunnel")
)

// Result is in bytes with all headers inside the tunnel.
type Result struct {
	Tunnel  int // what the tunnel takes
	Largest int // what came back
}

const (
	small  = 128   // gets through everywhere
	common = 1280  // what every network with IPv6 has to carry
	most   = 65535 // an IP packet cannot be larger
	step   = 8     // a closer answer helps nobody
	tries  = 3     // one lost packet says nothing about its size

	limit    = 15 * time.Second
	shortest = 300 * time.Millisecond
	longest  = time.Second
)

// Measure asks the address at through the tunnel that has one of our own ones.
func Measure(ctx context.Context, at netip.Addr, own []netip.Prefix) (Result, error) {
	mtu, err := sizeOf(own)
	if err != nil {
		return Result{}, err
	}
	p, err := open(at)
	if err != nil {
		return Result{}, err
	}
	defer p.conn.Close()
	return find(ctx, mtu, p.echo)
}

// find looks for the largest size that comes back. echo sends one packet and
// reports how long its answer took.
func find(ctx context.Context, mtu int, echo func(ctx context.Context, size int, wait time.Duration) (time.Duration, bool)) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	wait := longest
	fits := func(size int) bool {
		for range tries {
			if took, ok := echo(ctx, size, wait); ok {
				wait = min(max(4*took, shortest), longest)
				return true
			}
			if ctx.Err() != nil {
				return false
			}
		}
		return false
	}
	if !fits(small) {
		return Result{}, errors.Join(ErrNoAnswer, ctx.Err())
	}
	if fits(mtu) {
		return Result{mtu, mtu}, nil
	}
	low, high := small, mtu
	if common < mtu {
		if fits(common) {
			low = common
		} else {
			high = common
		}
	}
	for high-low > step && ctx.Err() == nil {
		if mid := (low + high) / 2; fits(mid) {
			low = mid
		} else {
			high = mid
		}
	}
	// A line that was gone for a moment looks the same.
	if fits(mtu) {
		return Result{mtu, mtu}, nil
	}
	if !fits(small) {
		return Result{}, errors.Join(ErrNoAnswer, ctx.Err())
	}
	return Result{mtu, low}, nil
}

func sizeOf(own []netip.Prefix) (int, error) {
	cards, err := net.Interfaces()
	if err != nil {
		return 0, ErrNoTunnel
	}
	for _, c := range cards {
		addrs, _ := c.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && slices.ContainsFunc(own, func(o netip.Prefix) bool { return o.Addr() == p.Addr() }) {
				if c.MTU <= 0 || c.MTU > most { // the card inside the computer has no limit on Windows
					return most, nil
				}
				return c.MTU, nil
			}
		}
	}
	return 0, ErrNoTunnel
}

type pinger struct {
	conn     *icmp.PacketConn
	to       net.Addr
	at       netip.Addr
	ask      icmp.Type
	answer   icmp.Type
	protocol int
	header   int
	n        int
}

func open(at netip.Addr) (*pinger, error) {
	p := &pinger{at: at, ask: ipv4.ICMPTypeEcho, answer: ipv4.ICMPTypeEchoReply, protocol: 1, header: ipv4.HeaderLen + 8}
	plain, raw, from := "udp4", "ip4:icmp", "0.0.0.0"
	if at.Is6() {
		p.ask, p.answer, p.protocol, p.header = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply, 58, ipv6.HeaderLen+8
		plain, raw, from = "udp6", "ip6:ipv6-icmp", "::"
	}
	// The first kind needs no rights, but not every system has it.
	var err error
	if p.conn, err = icmp.ListenPacket(plain, from); err == nil {
		p.to = &net.UDPAddr{IP: at.AsSlice()}
		return p, nil
	}
	if p.conn, err = icmp.ListenPacket(raw, from); err != nil {
		return nil, err
	}
	p.to = &net.IPAddr{IP: at.AsSlice()}
	return p, nil
}

func (p *pinger) echo(ctx context.Context, size int, wait time.Duration) (time.Duration, bool) {
	// Some systems choose the number of the question themselves, and with rights a
	// socket hears the answers to everybody. So the content tells what is ours.
	data := make([]byte, size-p.header)
	_, _ = rand.Read(data)
	p.n++
	m := icmp.Message{Type: p.ask, Body: &icmp.Echo{ID: p.n, Seq: p.n, Data: data}}
	b, err := m.Marshal(nil)
	if err != nil {
		return 0, false
	}
	stop := context.AfterFunc(ctx, func() { _ = p.conn.SetReadDeadline(time.Now()) })
	defer stop()
	began := time.Now()
	_ = p.conn.SetReadDeadline(began.Add(wait))
	if ctx.Err() != nil {
		return 0, false
	}
	if _, err := p.conn.WriteTo(b, p.to); err != nil {
		return 0, false
	}
	buf := make([]byte, 65536)
	for {
		n, from, err := p.conn.ReadFrom(buf)
		if err != nil {
			return 0, false
		}
		if sender(from) != p.at {
			continue
		}
		got, err := icmp.ParseMessage(p.protocol, buf[:n])
		if err != nil || got.Type != p.answer {
			continue
		}
		if e, ok := got.Body.(*icmp.Echo); ok && bytes.Equal(e.Data, data) {
			return time.Since(began), true
		}
	}
}

func sender(a net.Addr) netip.Addr {
	var ip net.IP
	switch a := a.(type) {
	case *net.UDPAddr:
		ip = a.IP
	case *net.IPAddr:
		ip = a.IP
	}
	at, _ := netip.AddrFromSlice(ip)
	return at.Unmap()
}
