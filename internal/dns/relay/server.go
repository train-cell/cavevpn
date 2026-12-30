// Package relay is the small DNS server that applications on this computer
// talk to. It decides whether a name is blocked, and passes everything else
// unchanged to the resolver on this computer that validates and encrypts.
//
// It runs as its own process without privileges. It never talks to the network,
// never resolves anything and never invents an answer except "blocked". If the
// resolver behind it is gone, questions stay unanswered.
package relay

import (
	"encoding/binary"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/train-cell/cavevpn/internal/dns"
	"github.com/train-cell/cavevpn/internal/onepacket"
)

const (
	maxQuery    = 4096
	maxInFlight = 2048 // per backend socket
	waitAnswer  = 12 * time.Second
	maxTCP      = 128
	idleTCP     = 15 * time.Second
	sockets     = 4
)

// Totals are counts since the process started. There is no other record of what
// was asked.
type Totals struct {
	Queries uint64            `json:"queries"`
	Blocked map[string]uint64 `json:"blocked"`
	Dropped uint64            `json:"dropped"`
}

type server struct {
	state   atomic.Pointer[state]
	queries atomic.Uint64
	dropped atomic.Uint64
	blocked [len(dns.Order)]atomic.Uint64
	tcp     chan struct{}
}

// state is swapped as one piece, so no question sees half of a change.
type state struct {
	policy  *dns.Policy
	backend *backend
}

func newServer() *server { return &server{tcp: make(chan struct{}, maxTCP)} }

func (s *server) totals() Totals {
	t := Totals{Queries: s.queries.Load(), Dropped: s.dropped.Load(), Blocked: map[string]uint64{}}
	for i, c := range dns.Order {
		t.Blocked[c] = s.blocked[i].Load()
	}
	return t
}

// set installs new rules and, when the address changed, a new resolver. Answers
// the old resolver still owes are delivered.
func (s *server) set(p *dns.Policy, addr netip.AddrPort) error {
	old := s.state.Load()
	b := (*backend)(nil)
	if old != nil && old.backend != nil && old.backend.addr == addr {
		b = old.backend
	} else if addr.IsValid() {
		var err error
		if b, err = dialBackend(s, addr); err != nil {
			return err
		}
	}
	s.state.Store(&state{p, b})
	if old != nil && old.backend != nil && old.backend != b {
		time.AfterFunc(waitAnswer, old.backend.close)
	}
	return nil
}

// judge decides and counts. It is the only place that counts a block.
func (s *server) judge(v dns.Verdict) bool {
	if !v.Blocked {
		return false
	}
	for i, c := range dns.Order {
		if c == v.Category {
			s.blocked[i].Add(1)
		}
	}
	return true
}

var checkKey = dns.AppendKey(nil, "check.cavevpn.invalid")

func ownCheck(key []byte) bool {
	return len(key) > len(checkKey) && string(key[:len(checkKey)]) == string(checkKey)
}

// serveUDP answers one socket until it is closed.
func (s *server) serveUDP(c *net.UDPConn) {
	in, out, keyBuf := make([]byte, maxQuery), make([]byte, 0, 1024), make([]byte, 0, 256)
	for {
		n, from, err := c.ReadFromUDPAddrPort(in)
		if err != nil {
			if closed(err) {
				return
			}
			continue
		}
		q, err := readQuery(in[:n], keyBuf)
		st := s.state.Load()
		if err != nil || n == maxQuery || st == nil {
			s.dropped.Add(1)
			continue
		}
		if !ownCheck(q.key) {
			s.queries.Add(1)
		}
		if v := st.policy.Decide(q.key, time.Now()); s.judge(v) {
			if b, err := blockedAnswer(out, q.header, q.question, q.edns, v.Category == dns.Personal); err == nil {
				_, _ = c.WriteToUDPAddrPort(b, from)
			}
			continue
		}
		if st.backend == nil || !st.backend.ask(in[:n], waiting{conn: c, from: from, id: q.header.ID, name: q.question.Name, typ: q.question.Type, edns: q.edns}) {
			s.dropped.Add(1)
		}
	}
}

// check looks at an answer of the resolver. It returns the answer to deliver:
// the same bytes, or "blocked" when it leads to a blocked name.
func (s *server) check(answer, out, keyBuf []byte, asked []byte, h dnsmessage.Header, q dnsmessage.Question, edns bool) ([]byte, error) {
	if binary.BigEndian.Uint16(answer[6:]) == 0 {
		return answer, nil
	}
	st, now := s.state.Load(), time.Now()
	var hit dns.Verdict
	err := redirects(answer, keyBuf, func(key []byte) bool {
		hit = st.policy.DecideRedirect(key, asked, now)
		return !hit.Blocked
	})
	if err != nil {
		return nil, err
	}
	if s.judge(hit) {
		return blockedAnswer(out, h, q, edns, hit.Category == dns.Personal)
	}
	return answer, nil
}

// waiting is a question whose answer the resolver owes.
type waiting struct {
	conn  *net.UDPConn
	from  netip.AddrPort
	id    uint16
	name  dnsmessage.Name
	typ   dnsmessage.Type
	edns  bool
	until time.Time
}

// backend is the resolver on this computer.
type backend struct {
	s    *server
	addr netip.AddrPort
	udp  [sockets]*lane
}

type lane struct {
	conn    *net.UDPConn
	mu      sync.Mutex
	waiting map[uint16]waiting
	swept   time.Time
}

func dialBackend(s *server, addr netip.AddrPort) (*backend, error) {
	b := &backend{s: s, addr: addr}
	for i := range b.udp {
		// A connected socket takes answers from this address only.
		c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addr))
		if err != nil {
			for _, l := range b.udp[:i] {
				l.conn.Close()
			}
			return nil, err
		}
		_ = c.SetReadBuffer(1 << 20)
		b.udp[i] = &lane{conn: c, waiting: map[uint16]waiting{}}
	}
	for _, l := range b.udp {
		go b.answers(l)
	}
	return b, nil
}

func (b *backend) close() {
	for _, l := range b.udp {
		l.conn.Close()
	}
}

// ask sends the question on with an ID of its own and changes nothing else.
func (b *backend) ask(q []byte, w waiting) bool {
	r := rand.Uint32()
	l := b.udp[r%sockets]
	id := uint16(r >> 16)
	now := time.Now()
	w.until = now.Add(waitAnswer)
	l.mu.Lock()
	if len(l.waiting) >= maxInFlight {
		if now.Sub(l.swept) > 100*time.Millisecond {
			l.swept = now
			for k, o := range l.waiting {
				if now.After(o.until) {
					delete(l.waiting, k)
				}
			}
		}
		if len(l.waiting) >= maxInFlight {
			l.mu.Unlock()
			return false
		}
	}
	for {
		if o, taken := l.waiting[id]; !taken || now.After(o.until) {
			break
		}
		id++
	}
	l.waiting[id] = w
	l.mu.Unlock()
	binary.BigEndian.PutUint16(q, id)
	if err := onepacket.Send(l.conn, q); err != nil {
		// A refused earlier packet shows up here. Once more tells whether the
		// resolver is really gone.
		if err = onepacket.Send(l.conn, q); err != nil {
			l.mu.Lock()
			delete(l.waiting, id)
			l.mu.Unlock()
			return false
		}
	}
	return true
}

func (b *backend) answers(l *lane) {
	in, out := make([]byte, 65535), make([]byte, 0, 1024)
	askedBuf, keyBuf := make([]byte, 0, 256), make([]byte, 0, 256)
	for {
		n, err := l.conn.Read(in)
		if err != nil {
			if closed(err) {
				return
			}
			time.Sleep(time.Millisecond) // a resolver that is restarting refuses packets
			continue
		}
		if n < 12 {
			continue
		}
		id := binary.BigEndian.Uint16(in)
		l.mu.Lock()
		w, ok := l.waiting[id]
		l.mu.Unlock()
		if !ok || !answersQuestion(in[:n], w.name, w.typ) {
			continue
		}
		l.mu.Lock()
		delete(l.waiting, id)
		l.mu.Unlock()
		asked := dns.AppendKey(askedBuf[:0], w.name.Data[:w.name.Length])
		h := dnsmessage.Header{ID: w.id, RecursionDesired: in[2]&1 != 0, CheckingDisabled: in[3]&0x10 != 0}
		a, err := b.s.check(in[:n], out, keyBuf, asked, h, dnsmessage.Question{Name: w.name, Type: w.typ, Class: dnsmessage.ClassINET}, w.edns)
		if err != nil {
			b.s.dropped.Add(1)
			continue
		}
		binary.BigEndian.PutUint16(a, w.id)
		_, _ = w.conn.WriteToUDPAddrPort(a, w.from)
	}
}

// answersQuestion makes sure a late answer to an earlier use of the same ID is
// not delivered to the wrong program.
func answersQuestion(b []byte, name dnsmessage.Name, typ dnsmessage.Type) bool {
	var p dnsmessage.Parser
	h, err := p.Start(b)
	if err != nil || !h.Response {
		return false
	}
	q, err := p.Question()
	return err == nil && q.Type == typ && q.Name.Length == name.Length && q.Name.Data == name.Data
}

// serveTCP accepts connections until the listener is closed.
func (s *server) serveTCP(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if closed(err) {
				return
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		select {
		case s.tcp <- struct{}{}:
			go func() {
				defer func() { <-s.tcp }()
				s.stream(c)
			}()
		default:
			c.Close()
		}
	}
}

// stream relays one TCP connection over one connection to the resolver, so
// answers may come back in any order.
func (s *server) stream(c net.Conn) {
	defer c.Close()
	st := s.state.Load()
	if st == nil || st.backend == nil {
		return
	}
	up, err := net.DialTimeout("tcp", st.backend.addr.String(), 2*time.Second)
	if err != nil {
		return
	}
	defer up.Close()
	var mu sync.Mutex
	send := func(w net.Conn, b []byte) error {
		_ = w.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err := w.Write(append(binary.BigEndian.AppendUint16(make([]byte, 0, 2+len(b)), uint16(len(b))), b...))
		return err
	}
	edns := sync.Map{} // question ID to whether it had EDNS
	go func() {
		defer c.Close()
		defer up.Close()
		out, askedBuf, keyBuf := make([]byte, 0, 1024), make([]byte, 0, 256), make([]byte, 0, 256)
		for {
			_ = up.SetReadDeadline(time.Now().Add(idleTCP + waitAnswer))
			b, err := frame(up)
			if err != nil || len(b) < 12 {
				return
			}
			var p dnsmessage.Parser
			h, err := p.Start(b)
			q, err2 := p.Question()
			if err != nil || err2 != nil {
				return
			}
			e, _ := edns.LoadAndDelete(h.ID)
			a, err := s.check(b, out, keyBuf, dns.AppendKey(askedBuf[:0], q.Name.Data[:q.Name.Length]), h, q, e == true)
			if err != nil {
				s.dropped.Add(1)
				return
			}
			mu.Lock()
			err = send(c, a)
			mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	keyBuf := make([]byte, 0, 256)
	for {
		_ = c.SetReadDeadline(time.Now().Add(idleTCP))
		b, err := frame(c)
		if err != nil {
			return
		}
		q, err := readQuery(b, keyBuf)
		if err != nil {
			s.dropped.Add(1)
			return
		}
		if !ownCheck(q.key) {
			s.queries.Add(1)
		}
		if v := s.state.Load().policy.Decide(q.key, time.Now()); s.judge(v) {
			a, err := blockedAnswer(nil, q.header, q.question, q.edns, v.Category == dns.Personal)
			if err != nil {
				return
			}
			mu.Lock()
			err = send(c, a)
			mu.Unlock()
			if err != nil {
				return
			}
			continue
		}
		edns.Store(q.header.ID, q.edns)
		if send(up, b) != nil {
			return
		}
	}
}

func frame(r io.Reader) ([]byte, error) {
	var n [2]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(n[:]))
	_, err := io.ReadFull(r, b)
	return b, err
}
