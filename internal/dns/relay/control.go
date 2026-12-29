package relay

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/dns"
)

// The agent talks to the relay over the relay's standard input and output, in
// frames of one type byte, four length bytes and a body. The relay gets rules
// and an address, never a file, a key or a way to ask for more. When the pipe
// closes, the relay ends.
const (
	frameList  = 'L' // agent: one rule index
	frameSetup = 'S' // agent: which lists and exceptions to use, and the resolver
	frameStats = 'T' // agent: ask for the totals
	frameReply = 'R' // relay: a reply

	maxFrame = 1 << 30
)

type setup struct {
	Backend    netip.AddrPort    `json:"backend"`
	Lists      map[string]string `json:"lists"` // category to content hash
	Exceptions []exception       `json:"exceptions"`
}

type exception struct {
	Domain     string        `json:"domain"`
	Below      bool          `json:"below"`
	Categories []string      `json:"categories"`
	Left       time.Duration `json:"left"`
	Until      time.Time     `json:"until"`
}

type reply struct {
	Error  string  `json:"error,omitempty"` // a fixed word, never a name
	Totals *Totals `json:"totals,omitempty"`
}

func writeFrame(w io.Writer, kind byte, body []byte) error {
	head := [5]byte{kind}
	binary.BigEndian.PutUint32(head[1:], uint32(len(body)))
	if _, err := w.Write(head[:]); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > maxFrame {
		return 0, nil, errors.New("frame too large")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return head[0], b, err
}

// Main is the whole relay process. args names the inherited sockets, as in
// "udp=3 tcp=4", or addresses to bind where sockets cannot be inherited, as in
// "listen=127.0.0.1:53". It returns the exit code.
func Main(args []string, in io.Reader, out io.Writer) int {
	if err := harden(); err != nil {
		return 3
	}
	debug.SetTraceback("none")
	if len(args) > 0 && args[0] == lookRole {
		return codeBase + int(look(args[1:]))
	}
	runtime.GOMAXPROCS(min(4, runtime.NumCPU()))
	s := newServer()
	for _, a := range args {
		kind, v, _ := strings.Cut(a, "=")
		if err := s.open(kind, v); err != nil {
			return 4
		}
	}
	lists := map[string]*dns.Index{}
	for {
		kind, body, err := readFrame(in)
		if err != nil {
			return 0 // the agent is gone
		}
		var r reply
		switch kind {
		case frameList:
			x, err := dns.OpenIndex(body)
			if err != nil {
				r.Error = "list"
				break
			}
			lists[x.Sum()] = x
		case frameSetup:
			r.Error = s.apply(body, lists)
		case frameStats:
			t := s.totals()
			r.Totals = &t
		default:
			return 5
		}
		b, _ := json.Marshal(r)
		if writeFrame(out, frameReply, b) != nil {
			return 0
		}
		if kind == frameSetup {
			body = nil
			debug.FreeOSMemory() // give back the lists that were replaced
		}
	}
}

func (s *server) open(kind, v string) error {
	readers := min(4, runtime.NumCPU())
	udp := func(c net.PacketConn) error {
		u, ok := c.(*net.UDPConn)
		if !ok {
			return errMessage
		}
		_ = u.SetReadBuffer(1 << 20)
		for range readers {
			go s.serveUDP(u)
		}
		return nil
	}
	if kind == "listen" {
		c, err := net.ListenPacket("udp", v)
		if err != nil {
			return err
		}
		ln, err := net.Listen("tcp", v)
		if err != nil {
			return err
		}
		go s.serveTCP(ln)
		return udp(c)
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(n), kind)
	defer f.Close()
	switch kind {
	case "udp":
		c, err := net.FilePacketConn(f)
		if err != nil {
			return err
		}
		return udp(c)
	case "tcp":
		ln, err := net.FileListener(f)
		if err != nil {
			return err
		}
		go s.serveTCP(ln)
		return nil
	}
	return fmt.Errorf("unknown socket kind")
}

// apply installs a setup as a whole or not at all.
func (s *server) apply(body []byte, have map[string]*dns.Index) string {
	var in setup
	if json.Unmarshal(body, &in) != nil {
		return "setup"
	}
	if in.Backend.IsValid() && !in.Backend.Addr().IsLoopback() {
		return "backend"
	}
	lists, keep := map[string]*dns.Index{}, map[string]bool{}
	for c, sum := range in.Lists {
		x := have[sum]
		if x == nil {
			return "list"
		}
		lists[c], keep[sum] = x, true
	}
	now := time.Now()
	var ex []dns.Exception
	for _, e := range in.Exceptions {
		until := now.Add(e.Left)
		if e.Until.Before(until) {
			until = until.Add(e.Until.Sub(until))
		}
		ex = append(ex, dns.Exception{Domain: e.Domain, Below: e.Below, Categories: e.Categories, Until: until})
	}
	if s.set(dns.NewPolicy(lists, ex), in.Backend) != nil {
		return "backend"
	}
	for sum := range have {
		if !keep[sum] {
			delete(have, sum)
		}
	}
	return ""
}

func closed(err error) bool { return errors.Is(err, net.ErrClosed) }
