package onepacket

import (
	"net"
	"testing"
	"time"
)

func TestSend(t *testing.T) {
	to, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	c, err := net.Dial("udp4", to.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"a", "", "a longer one"} {
		if err := Send(c, []byte(s)); err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		b := make([]byte, 64)
		_ = to.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := to.Read(b); err != nil || string(b[:n]) != s {
			t.Errorf("%q came instead of %q: %v", b[:n], s, err)
		}
	}
	c.Close()
	if Send(c, []byte("a")) == nil {
		t.Error("a closed socket took a packet")
	}

	// A stream takes what it is given in the ordinary way.
	in, out := net.Pipe()
	go func() { _ = Send(in, []byte("stream")); in.Close() }()
	b := make([]byte, 64)
	if n, _ := out.Read(b); string(b[:n]) != "stream" {
		t.Errorf("%q came through the stream", b[:n])
	}
}
