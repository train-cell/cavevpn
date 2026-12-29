package dns

import (
	"context"
	"maps"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// slowServer answers every question after a while, and loses the first ones.
func slowServer(t *testing.T, after time.Duration, lost int) (at netip.AddrPort, from func() map[string]int) {
	t.Helper()
	s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var mu sync.Mutex
	seen := map[string]int{}
	go func() {
		buf := make([]byte, 1500)
		for n := 0; ; n++ {
			size, who, err := s.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			mu.Lock()
			seen[who.String()]++
			mu.Unlock()
			var m dnsmessage.Message
			if n < lost || m.Unpack(buf[:size]) != nil {
				continue
			}
			m.Response, m.Additionals = true, nil
			b, _ := m.Pack()
			time.AfterFunc(after, func() { _, _ = s.WriteToUDPAddrPort(b, who) })
		}
	}()
	return s.LocalAddr().(*net.UDPAddr).AddrPort(), func() map[string]int { mu.Lock(); defer mu.Unlock(); return maps.Clone(seen) }
}

func TestSlowAndLossyLines(t *testing.T) {
	for name, c := range map[string]struct {
		after   time.Duration
		lost    int
		packets int
	}{
		"slower than the first wait": {1300 * time.Millisecond, 0, 2},
		"the first packet is lost":   {0, 1, 2},
		"nothing is lost":            {0, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			at, from := slowServer(t, c.after, c.lost)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if _, err := Exchange(ctx, "udp", at, "www.example.com", dnsmessage.TypeA); err != nil {
				t.Fatal(err)
			}
			// Another socket would miss the answer to the first packet.
			for who, n := range from() {
				if len(from()) != 1 || n != c.packets {
					t.Errorf("%d packets from %s, %d sockets", n, who, len(from()))
				}
			}
		})
	}
}

func TestAnswers(t *testing.T) {
	t.Run("after two seconds", func(t *testing.T) {
		t.Parallel()
		at, _ := slowServer(t, 2*time.Second, 0)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if !Answers(ctx, at) {
			t.Error("a slow server counts as silent")
		}
	})
	t.Run("never", func(t *testing.T) {
		t.Parallel()
		at, _ := slowServer(t, 0, 1000)
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if began := time.Now(); Answers(ctx, at) || time.Since(began) > 2*time.Second {
			t.Errorf("a silent server answered, or it took %v", time.Since(began))
		}
	})
	t.Run("not running at first", func(t *testing.T) {
		t.Parallel()
		at, _ := slowServer(t, 0, 0)
		gone, err := net.ListenUDP("udp4", nil)
		if err != nil {
			t.Fatal(err)
		}
		port := gone.LocalAddr().(*net.UDPAddr).AddrPort().Port()
		gone.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		time.AfterFunc(300*time.Millisecond, func() {
			s, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
			if err != nil {
				return
			}
			context.AfterFunc(ctx, func() { s.Close() })
			buf := make([]byte, 1500)
			for {
				n, who, err := s.ReadFromUDPAddrPort(buf)
				if err != nil {
					return
				}
				buf[2] |= 0x80 // the question comes back as an answer
				_, _ = s.WriteToUDPAddrPort(buf[:n], who)
			}
		})
		if !Answers(ctx, netip.AddrPortFrom(at.Addr(), port)) {
			t.Error("a server that starts a moment later is never found")
		}
	})
}

// A server that cannot read a question may answer without repeating it. It is
// there all the same. Anything else without the question is not for us.
func TestAnswerWithoutTheQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		code dnsmessage.RCode
		want bool
	}{"cannot read it": {dnsmessage.RCodeFormatError, true}, "claims success": {dnsmessage.RCodeSuccess, false}} {
		t.Run(name, func(t *testing.T) {
			s, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			go func() {
				buf := make([]byte, 1500)
				for {
					_, who, err := s.ReadFromUDPAddrPort(buf)
					if err != nil {
						return
					}
					m := dnsmessage.Message{Header: dnsmessage.Header{ID: uint16(buf[0])<<8 | uint16(buf[1]), Response: true, RCode: c.code}}
					b, _ := m.Pack()
					_, _ = s.WriteToUDPAddrPort(b, who)
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			if got := Answers(ctx, s.LocalAddr().(*net.UDPAddr).AddrPort()); got != c.want {
				t.Errorf("it counts as an answer: %v", got)
			}
		})
	}
}

// The next server is asked when one says nothing or does not know the name.
func TestAddressesAsksTheNextServer(t *testing.T) {
	silent, _ := slowServer(t, 0, 1000)
	empty, asked := slowServer(t, 0, 0) // an answer without any address
	want := netip.MustParseAddr("203.0.113.2")
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go func() {
		b := make([]byte, 1500)
		for {
			n, who, err := c.ReadFromUDPAddrPort(b)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil {
				continue
			}
			m.Response, m.Additionals = true, nil
			m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.AResource{A: want.As4()}}}
			r, _ := m.Pack()
			_, _ = c.WriteToUDPAddrPort(r, who)
		}
	}()
	good := c.LocalAddr().(*net.UDPAddr).AddrPort()
	begin := time.Now()
	got := Addresses(t.Context(), []netip.AddrPort{silent, empty, good}, "exit.example.", dnsmessage.TypeA)
	if len(got) != 1 || got[0] != want || len(asked()) == 0 {
		t.Errorf("%v, the second server was asked by %v", got, asked())
	}
	if took := time.Since(begin); took > serverLimit+2*time.Second {
		t.Errorf("the silent server cost %v", took)
	}
	if got := Addresses(t.Context(), []netip.AddrPort{empty}, "exit.example", dnsmessage.TypeA); got != nil {
		t.Errorf("addresses out of nowhere: %v", got)
	}
}
