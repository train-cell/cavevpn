package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// serveInside starts what can be reached through the tunnel.
func serveInside(n *netstack.Net, seen *record) error {
	web, err := n.ListenTCPAddrPort(netip.AddrPortFrom(netip.Addr{}, 80))
	if err != nil {
		return err
	}
	go serveWeb("inside", web)
	for _, a := range []netip.Addr{insideV4, insideV6, dnsV4} {
		at := netip.AddrPortFrom(a, 53)
		u, err := n.ListenUDPAddrPort(at)
		if err != nil {
			return err
		}
		go serveNames(u, "inside", seen)
		t, err := n.ListenTCPAddrPort(at)
		if err != nil {
			return err
		}
		go serveNamesTCP(t, "inside", seen)
	}
	for _, a := range []netip.Addr{webV4, webV6} {
		u, err := n.ListenUDPAddrPort(netip.AddrPortFrom(a, echoPort))
		if err != nil {
			return err
		}
		go serveEcho(u, "inside")
	}
	return nil
}

const echoPort = 9999

// serveWeb says on which side of the tunnel it stands and who asked.
func serveWeb(side string, l net.Listener) {
	m := http.NewServeMux()
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		fmt.Fprintf(w, "%s %s\n", side, host)
	})
	// An old connection that never ends by itself.
	m.HandleFunc("GET /drip", func(w http.ResponseWriter, r *http.Request) {
		for {
			if _, err := io.WriteString(w, side+"\n"); err != nil || http.NewResponseController(w).Flush() != nil {
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	})
	// Full packets in both directions find a wrong MTU.
	m.HandleFunc("GET /bytes/{n}", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.ParseInt(r.PathValue("n"), 10, 32)
		if err != nil {
			http.Error(w, "how many?", http.StatusBadRequest)
			return
		}
		_, _ = io.CopyN(w, letters{}, n)
	})
	m.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		fmt.Fprintf(w, "%s %d\n", side, n)
	})
	_ = (&http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}).Serve(l)
}

type letters struct{}

func (letters) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 'x'
	}
	return len(b), nil
}

func serveEcho(c net.PacketConn, side string) {
	b := make([]byte, 2048)
	for {
		_, from, err := c.ReadFrom(b)
		if err != nil {
			return
		}
		_, _ = c.WriteTo([]byte(side), from)
	}
}

// answer knows one name, and says that every other one does not exist. The name
// leads to different addresses on the two sides.
func answer(question []byte, side string, seen *record) []byte {
	var m dnsmessage.Message
	if m.Unpack(question) != nil || len(m.Questions) != 1 {
		return nil
	}
	q := m.Questions[0]
	m.Header = dnsmessage.Header{ID: m.ID, Response: true, RecursionDesired: m.RecursionDesired, RecursionAvailable: true}
	m.Additionals = nil
	name := strings.ToLower(q.Name.String())
	if seen != nil {
		seen.asked(name)
	}
	head := dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, TTL: 1}
	a := webV4.As4()
	if side == "outside" {
		a = exitV4.As4()
	}
	// Any name below it is as good, so that each question can use a new one that
	// nobody remembers.
	where := name == "where.test." || strings.HasSuffix(name, ".where.test.")
	switch {
	case where && q.Type == dnsmessage.TypeA:
		m.Answers = []dnsmessage.Resource{{Header: head, Body: &dnsmessage.AResource{A: a}}}
	case where && q.Type == dnsmessage.TypeAAAA && side == "inside":
		m.Answers = []dnsmessage.Resource{{Header: head, Body: &dnsmessage.AAAAResource{AAAA: webV6.As16()}}}
	case name == "." && q.Type == dnsmessage.TypeNS:
		m.Answers = []dnsmessage.Resource{{Header: head, Body: &dnsmessage.NSResource{NS: dnsmessage.MustNewName("a.root.test.")}}}
	case where, name == ".":
	default:
		// Without a note of how long that is true, so that nobody keeps it and
		// real names work again right after the test.
		m.RCode = dnsmessage.RCodeNameError
	}
	b, err := m.Pack()
	if err != nil {
		return nil
	}
	return b
}

func serveNames(c net.PacketConn, side string, seen *record) {
	b := make([]byte, 4096)
	for {
		n, from, err := c.ReadFrom(b)
		if err != nil {
			return
		}
		if r := answer(b[:n], side, seen); r != nil {
			_, _ = c.WriteTo(r, from)
		}
	}
}

func serveNamesTCP(l net.Listener, side string, seen *record) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			for {
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var n uint16
				if binary.Read(c, binary.BigEndian, &n) != nil {
					return
				}
				b := make([]byte, n)
				if _, err := io.ReadFull(c, b); err != nil {
					return
				}
				r := answer(b, side, seen)
				if r == nil {
					return
				}
				if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(r))), r...)); err != nil {
					return
				}
			}
		}()
	}
}

// record is what came out of the tunnel at the exit.
type record struct {
	mu      sync.Mutex
	packets map[string]int
	names   map[string]int
}

func newRecord() *record { return &record{packets: map[string]int{}, names: map[string]int{}} }

const enough = 2000 // different entries, so that a scan cannot fill the memory

func (r *record) count(m map[string]int, k string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m[k] > 0 || len(m) < enough {
		m[k]++
	}
}

func (r *record) asked(name string) { r.count(r.names, name) }

// ServeHTTP gives the test what was seen and starts over.
func (r *record) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	r.mu.Lock()
	b, err := json.Marshal(map[string]any{"packets": r.packets, "names": r.names})
	clear(r.packets)
	clear(r.names)
	r.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(b)
}

// watched notes every packet that leaves the tunnel.
type watched struct {
	tun.Device
	seen *record
}

func (w *watched) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		if k := describe(b[offset:]); k != "" {
			w.seen.count(w.seen.packets, k)
		}
	}
	return w.Device.Write(bufs, offset)
}

// describe names the sender, the kind and the receiver of an IP packet. The
// sender has no port, because that is another one each time.
func describe(p []byte) string {
	var from, to netip.Addr
	var kind byte
	var rest []byte
	switch {
	case len(p) >= 20 && p[0]>>4 == 4:
		from, to = netip.AddrFrom4([4]byte(p[12:16])), netip.AddrFrom4([4]byte(p[16:20]))
		kind, rest = p[9], p[min(len(p), int(p[0]&15)*4):]
	case len(p) >= 40 && p[0]>>4 == 6:
		from, to = netip.AddrFrom16([16]byte(p[8:24])), netip.AddrFrom16([16]byte(p[24:40]))
		kind, rest = p[6], p[40:]
	default:
		return ""
	}
	name := map[byte]string{1: "icmp", 6: "tcp", 17: "udp", 58: "icmp6"}[kind]
	if name == "" {
		name = fmt.Sprint("protocol-", kind)
	}
	if (kind == 6 || kind == 17) && len(rest) >= 4 {
		return fmt.Sprintf("%s %s > %s", name, from, netip.AddrPortFrom(to, binary.BigEndian.Uint16(rest[2:])))
	}
	return fmt.Sprintf("%s %s > %s", name, from, to)
}
