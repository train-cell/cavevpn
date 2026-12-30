package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/onepacket"
)

// Reply is what a server answered. It is used for checks only.
type Reply struct {
	RCode dnsmessage.RCode
	// Authentic means the server says it validated the answer.
	Authentic bool
	// Extended holds the extended error codes of RFC 8914.
	Extended []uint16
	Addrs    []netip.Addr
	Time     time.Duration
}

// ErrReply means something answered, but not the question.
var ErrReply = errors.New("unusable DNS reply")

// A lost packet looks like a server that says nothing, so over UDP the question
// is sent again. The socket stays the same: an answer to the first packet counts
// as well, however long the line takes.
const (
	firstWait = time.Second
	nextWait  = 2 * time.Second
)

// Exchange asks one question over "udp" or "tcp". It never falls back to the
// resolver of the system.
func Exchange(ctx context.Context, network string, server netip.AddrPort, name string, typ dnsmessage.Type) (Reply, error) {
	n, err := dnsmessage.NewName(name + ".")
	if err != nil {
		return Reply{}, ErrName
	}
	if name == "" {
		n = dnsmessage.MustNewName(".")
	}
	id := uint16(rand.Uint32())
	q := dnsmessage.Question{Name: n, Type: typ, Class: dnsmessage.ClassINET}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true, AuthenticData: true})
	var opt dnsmessage.ResourceHeader
	if err := errors.Join(b.StartQuestions(), b.Question(q), b.StartAdditionals(), opt.SetEDNS0(1232, 0, false), b.OPTResource(opt, dnsmessage.OPTResource{})); err != nil {
		return Reply{}, err
	}
	msg, err := b.Finish()
	if err != nil {
		return Reply{}, err
	}
	var d net.Dialer
	start := time.Now()
	c, err := d.DialContext(ctx, network, server.String())
	if err != nil {
		return Reply{}, err
	}
	defer c.Close()
	if t, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(t)
	}
	defer context.AfterFunc(ctx, func() { c.Close() })()
	wait := firstWait
	if network == "tcp" {
		msg = append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...)
	}
	if err := onepacket.Send(c, msg); err != nil {
		return Reply{}, err
	}
	in := make([]byte, 4096)
	for {
		var n int
		if network == "tcp" {
			if _, err = io.ReadFull(c, in[:2]); err == nil {
				if n = int(binary.BigEndian.Uint16(in)); n > len(in) {
					return Reply{}, ErrReply
				}
				_, err = io.ReadFull(c, in[:n])
			}
		} else {
			_ = c.SetReadDeadline(time.Now().Add(wait))
			n, err = c.Read(in)
			if late := net.Error(nil); errors.As(err, &late) && late.Timeout() && ctx.Err() == nil {
				if err = onepacket.Send(c, msg); err == nil {
					wait = nextWait
					continue
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return Reply{}, err
		}
		var m dnsmessage.Message
		ours := m.Unpack(in[:n]) == nil && m.Response && m.ID == id
		// A server that cannot read the question may leave it out of its answer.
		unread := len(m.Questions) == 0 && m.RCode == dnsmessage.RCodeFormatError
		if !ours || !unread && (len(m.Questions) != 1 || m.Questions[0] != q) {
			if network == "tcp" {
				return Reply{}, ErrReply
			}
			continue // not ours; keep waiting for the real one
		}
		r := Reply{RCode: m.RCode, Authentic: m.AuthenticData, Time: time.Since(start)}
		for _, a := range m.Answers {
			switch v := a.Body.(type) {
			case *dnsmessage.AResource:
				r.Addrs = append(r.Addrs, netip.AddrFrom4(v.A))
			case *dnsmessage.AAAAResource:
				r.Addrs = append(r.Addrs, netip.AddrFrom16(v.AAAA))
			}
		}
		for _, a := range m.Additionals {
			if o, ok := a.Body.(*dnsmessage.OPTResource); ok {
				for _, e := range o.Options {
					if e.Code == 15 && len(e.Data) >= 2 {
						r.Extended = append(r.Extended, binary.BigEndian.Uint16(e.Data))
					}
				}
			}
		}
		return r, nil
	}
}

// serverLimit is how long one of several servers may take. One that says nothing
// must not use up all the time.
const serverLimit = 3 * time.Second

// Addresses finds the addresses of a host at the first of the servers that knows
// any. Like Exchange it never asks the system. While applications have to wait,
// the program of the system that looks up names waits with them, so whoever may
// go on in the meantime has to ask for himself.
func Addresses(ctx context.Context, servers []netip.AddrPort, host string, typ dnsmessage.Type) []netip.Addr {
	for _, s := range servers {
		one, cancel := context.WithTimeout(ctx, serverLimit)
		r, err := Exchange(one, "udp", s, strings.TrimSuffix(host, "."), typ)
		cancel()
		if err == nil && len(r.Addrs) > 0 {
			return r.Addrs
		}
	}
	return nil
}

// Answers reports whether a server says anything at all within the time of ctx.
// A server that is just starting refuses at once, so that is asked again.
func Answers(ctx context.Context, server netip.AddrPort) bool {
	for {
		if _, err := Exchange(ctx, "udp", server, "", dnsmessage.TypeNS); err == nil {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}
