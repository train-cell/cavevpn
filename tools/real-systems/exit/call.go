package main

import (
	"context"
	"fmt"
	"net"
	"time"
)

// callOut keeps sending to an address where nobody answers. In a container this
// shows whether its packets get past a closed guard: some belong to a flow from
// before, some to a new one, and some ask for a new connection. The address has to
// be one that is reserved for documentation.
func callOut(ctx context.Context, to string, gap time.Duration) error {
	host, _, err := net.SplitHostPort(to)
	if err != nil {
		return err
	}
	if _, documentation, _ := net.ParseCIDR("198.51.100.0/24"); !documentation.Contains(net.ParseIP(host)) {
		return fmt.Errorf("%s is not reserved for documentation, so it may be a server of somebody", host)
	}
	var old net.Conn
	for n := 0; ; n++ {
		if old == nil {
			old, _ = net.Dial("udp4", to) // there may be no way at the moment
		}
		if old != nil {
			_, _ = fmt.Fprintf(old, "cavevpn-container-old-%06d.", n)
		}
		if n%5 == 0 {
			if c, err := net.Dial("udp4", to); err == nil {
				_, _ = fmt.Fprintf(c, "cavevpn-container-new-%06d.", n)
				_ = c.Close()
			}
			go func() {
				if c, err := net.DialTimeout("tcp4", to, 8*gap); err == nil {
					_ = c.Close()
				}
			}()
		}
		select {
		case <-ctx.Done():
			if old != nil {
				return old.Close()
			}
			return nil
		case <-time.After(gap):
		}
	}
}
