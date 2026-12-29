package ipc

import (
	"net"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
)

// Late is a transport of a system that tells who is calling only after the
// caller has sent something, such as a Windows named pipe. It reads one byte,
// asks, and hands the connection on with the byte still in it.
type Late struct {
	Open func() (net.Listener, error)
	Who  func(net.Conn) (agentapi.Caller, error)
}

const (
	firstByteLimit = 10 * time.Second
	maxSilent      = 32 // connections that have not said anything yet
)

type known struct {
	net.Conn
	who   agentapi.Caller
	err   error
	first []byte
}

func (k *known) Read(b []byte) (int, error) {
	if len(k.first) > 0 && len(b) > 0 {
		n := copy(b, k.first)
		k.first = k.first[n:]
		return n, nil
	}
	return k.Conn.Read(b)
}

// Peer returns what was found out before the connection was handed on.
func (l Late) Peer(c net.Conn) (agentapi.Caller, error) {
	k, ok := c.(*known)
	if !ok {
		return agentapi.Caller{}, ErrPeerUnknown
	}
	return k.who, k.err
}

// Listen opens the address.
func (l Late) Listen() (net.Listener, error) {
	ln, err := l.Open()
	if err != nil {
		return nil, err
	}
	a := &lateListener{Listener: ln, who: l.Who, ready: make(chan *known), failed: make(chan error, 1), done: make(chan struct{})}
	go a.run()
	return a, nil
}

type lateListener struct {
	net.Listener
	who    func(net.Conn) (agentapi.Caller, error)
	ready  chan *known
	failed chan error
	done   chan struct{}
	once   sync.Once
}

// run keeps a silent caller from holding up the others.
func (l *lateListener) run() {
	slots := make(chan struct{}, maxSilent)
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			select {
			case l.failed <- err:
			case <-l.done:
				return
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			k := &known{Conn: c, first: make([]byte, 1)}
			_ = c.SetReadDeadline(time.Now().Add(firstByteLimit))
			if _, err := c.Read(k.first); err != nil {
				c.Close()
				return
			}
			_ = c.SetReadDeadline(time.Time{})
			k.who, k.err = l.who(c)
			select {
			case l.ready <- k:
			case <-l.done:
				c.Close()
			}
		}()
	}
}

func (l *lateListener) Accept() (net.Conn, error) {
	select {
	case k := <-l.ready:
		return k, nil
	case err := <-l.failed:
		return nil, err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *lateListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}
