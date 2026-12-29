package dns

import (
	"context"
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
	return s.LocalAddr().(*net.UDPAddr).AddrPort(), func() map[string]int { mu.Lock(); defer mu.Unlock(); return seen }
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
