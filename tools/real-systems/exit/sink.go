package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// taken is what the sink has got so far.
type taken struct {
	Connections int64 `json:"connections"` // all that were ever opened
	Open        int64 `json:"open"`
	Bytes       int64 `json:"bytes"`
	Datagrams   int64 `json:"datagrams"`
}

// serveSink takes connections and datagrams and never says a word. The tests
// need many connections that go on sending, and no server of somebody else may be
// used for that. Whenever something came, it writes a line with the numbers.
func serveSink(ctx context.Context, at string, out io.Writer) error {
	l, err := net.Listen("tcp4", at)
	if err != nil {
		return err
	}
	u, err := net.ListenPacket("udp4", l.Addr().String())
	if err != nil {
		return errors.Join(err, l.Close())
	}
	var all, open, bytes, datagrams atomic.Int64
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			all.Add(1)
			open.Add(1)
			go func() {
				defer open.Add(-1)
				defer c.Close()
				b := make([]byte, 64<<10)
				for {
					n, err := c.Read(b)
					bytes.Add(int64(n))
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	go func() {
		b := make([]byte, 2048)
		for {
			if _, _, err := u.ReadFrom(b); errors.Is(err, net.ErrClosed) {
				return
			} else if err == nil {
				datagrams.Add(1)
			}
		}
	}()
	defer u.Close()
	defer l.Close()
	last := taken{Connections: -1}
	for {
		if now := (taken{all.Load(), open.Load(), bytes.Load(), datagrams.Load()}); now != last {
			last = now
			if err := json.NewEncoder(out).Encode(now); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
}
