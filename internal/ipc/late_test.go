package ipc

import (
	"bufio"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

func TestLateIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	var asked int
	l := Late{Open: func() (net.Listener, error) { return net.Listen("unix", path) }, Who: func(net.Conn) (agentapi.Caller, error) {
		asked++
		if asked == 2 {
			return agentapi.Caller{}, errors.New("nobody knows")
		}
		return agentapi.Caller{UID: "S-1-5-21-1"}, nil
	}}
	ln, err := l.Listen()
	if err != nil {
		t.Skip("no socket with this path here")
	}
	defer ln.Close()
	silent, err := net.Dial("unix", path) // says nothing and holds up nobody
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	for i, want := range []error{nil, errors.New("nobody knows")} {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := io.WriteString(c, "a whole line\n"); err != nil {
			t.Fatal(err)
		}
		got, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		who, err := l.Peer(got)
		if (err == nil) != (want == nil) || err == nil && who.UID != "S-1-5-21-1" {
			t.Errorf("%d: %+v %v", i, who, err)
		}
		_ = got.SetReadDeadline(time.Now().Add(5 * time.Second))
		if line, err := bufio.NewReader(got).ReadString('\n'); line != "a whole line\n" {
			t.Errorf("%d: read %q %v", i, line, err)
		}
	}
	if _, err := l.Peer(silent); !errors.Is(err, ErrPeerUnknown) {
		t.Errorf("a connection from elsewhere says %v", err)
	}
	ln.Close()
	if _, err := ln.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("after closing: %v", err)
	}
}
