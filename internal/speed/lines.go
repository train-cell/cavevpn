package speed

import (
	"net"
	"sync"
	"sync/atomic"
	"syscall"
)

// lines are the open connections of one direction. What a program has written is
// not what has arrived: the system takes a lot at once and sends it later. So
// what still waits here does not count.
type lines struct {
	sending bool
	mu      sync.Mutex
	open    map[*line]syscall.RawConn
}

type line struct {
	net.Conn
	of      *lines
	once    sync.Once
	written atomic.Int64
}

func (l *lines) add(c net.Conn) net.Conn {
	s, ok := c.(syscall.Conn)
	if !l.sending || !ok {
		return c
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return c
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == nil {
		l.open = map[*line]syscall.RawConn{}
	}
	n := &line{Conn: c, of: l}
	l.open[n] = raw
	return n
}

func (c *line) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.written.Add(int64(n))
	return n, err
}

func (c *line) Close() error {
	c.once.Do(func() {
		c.of.mu.Lock()
		delete(c.of.open, c)
		c.of.mu.Unlock()
	})
	return c.Conn.Close()
}

// waiting is how much of what was written has not reached the other side.
func (l *lines) waiting() (n int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for c, raw := range l.open {
		_ = raw.Control(func(fd uintptr) { n += max(queued(fd, c.written.Load()), 0) })
	}
	return n
}

func (f *flow) delivered() int64 { return f.moved.Load() - f.waiting() }
