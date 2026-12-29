//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Addresses of the simulated Internet. They are reserved for documentation and
// exist only inside the lab.
const (
	web4     = "198.51.100.10"
	web6     = "2001:db8:100::10"
	publicNS = "198.51.100.53"
)

type tally struct {
	Tried, Refused, Answered atomic.Int64
}

// traffic behaves like the programs of a person who does not know about the
// tunnel: it opens connections, asks for names in every way it can and also
// binds straight to the network card.
func traffic(args []string) error {
	fs := flag.NewFlagSet("traffic", flag.ExitOnError)
	d := fs.Duration("for", 2*time.Second, "how long")
	router := fs.String("router", "10.82.10.254", "address of the router on the local network")
	card := fs.String("card", "eth0", "network card to bind to")
	quiet := fs.Bool("quiet", false, "print nothing")
	forever := fs.Bool("forever", false, "do not stop")
	listen := fs.Bool("until-closed", false, "stop when standard input is closed, or after the time of -for")
	_ = fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), *d)
	if *forever {
		ctx, cancel = context.WithCancel(context.Background())
	}
	defer cancel()
	if *listen {
		// A test that waits for something else cannot know beforehand how long
		// that takes, least of all on a busy computer.
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
	}
	kinds := map[string]func(context.Context, string) error{}
	for _, dev := range []string{"", *card} {
		tag := ""
		if dev != "" {
			tag = " on the card"
		}
		kinds["tcp4"+tag] = func(ctx context.Context, _ string) error { return tcp(ctx, dev, web4+":80") }
		kinds["tcp6"+tag] = func(ctx context.Context, _ string) error { return tcp(ctx, dev, "["+web6+"]:80") }
		kinds["udp4"+tag] = func(ctx context.Context, _ string) error { return udp(ctx, dev, web4+":443", "hi") }
		kinds["udp6"+tag] = func(ctx context.Context, _ string) error { return udp(ctx, dev, "["+web6+"]:443", "hi") }
		kinds["ping4"+tag] = func(ctx context.Context, _ string) error { return ping(ctx, dev, web4) }
		kinds["ping6"+tag] = func(ctx context.Context, _ string) error { return ping(ctx, dev, web6) }
		kinds["dns to a public server"+tag] = func(ctx context.Context, _ string) error { return dns(ctx, dev, publicNS) }
		kinds["dns to the router"+tag] = func(ctx context.Context, _ string) error { return dns(ctx, dev, *router) }
	}
	kinds["dns through the system"] = func(ctx context.Context, _ string) error {
		_, err := net.DefaultResolver.LookupHost(ctx, fmt.Sprintf("n%d.ok.test", time.Now().UnixNano()))
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			return nil
		}
		return err
	}

	out := map[string]*tally{}
	var wg sync.WaitGroup
	for name, f := range kinds {
		t := &tally{}
		out[name] = t
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				one, stop := context.WithTimeout(ctx, 400*time.Millisecond)
				t.Tried.Add(1)
				err := f(one, "")
				stop()
				switch {
				case err == nil:
					t.Answered.Add(1)
				case errors.Is(err, unix.EPERM), errors.Is(err, unix.ENETUNREACH), errors.Is(err, unix.EHOSTUNREACH), errors.Is(err, unix.EACCES):
					t.Refused.Add(1)
				}
				select {
				case <-ctx.Done():
				case <-time.After(25 * time.Millisecond):
				}
			}
		}()
	}
	wg.Wait()
	if *quiet {
		return nil
	}
	rep := map[string]map[string]int64{}
	for k, t := range out {
		rep[k] = map[string]int64{"tried": t.Tried.Load(), "refused": t.Refused.Load(), "answered": t.Answered.Load()}
	}
	return printJSON(rep)
}

func dialer(dev string) *net.Dialer {
	return &net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		if dev == "" {
			return nil
		}
		var e error
		if err := c.Control(func(fd uintptr) { e = unix.BindToDevice(int(fd), dev) }); err != nil {
			return err
		}
		return e
	}}
}

func tcp(ctx context.Context, dev, to string) error {
	c, err := dialer(dev).DialContext(ctx, "tcp", to)
	if err != nil {
		return err
	}
	return c.Close()
}

func udp(ctx context.Context, dev, to, text string) error {
	c, err := dialer(dev).DialContext(ctx, "udp", to)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.Write([]byte(text)); err != nil {
		return err
	}
	dl, _ := ctx.Deadline()
	_ = c.SetReadDeadline(dl)
	_, err = c.Read(make([]byte, 1500))
	return err
}

func dns(ctx context.Context, dev, server string) error {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer(dev).DialContext(ctx, "udp", net.JoinHostPort(server, "53"))
	}}
	_, err := r.LookupHost(ctx, fmt.Sprintf("d%d.ok.test", time.Now().UnixNano()))
	var de *net.DNSError
	if errors.As(err, &de) && de.IsNotFound {
		return nil
	}
	return err
}

// ping uses an ICMP datagram socket, which needs no privileges.
func ping(ctx context.Context, dev, to string) error {
	a := netip.MustParseAddr(to)
	fam, proto, typ := unix.AF_INET, unix.IPPROTO_ICMP, byte(8)
	if a.Is6() {
		fam, proto, typ = unix.AF_INET6, unix.IPPROTO_ICMPV6, 128
	}
	fd, err := unix.Socket(fam, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, proto)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if dev != "" {
		if err := unix.BindToDevice(fd, dev); err != nil {
			return err
		}
	}
	msg := []byte{typ, 0, 0, 0, 0, 1, 0, 1, 'c', 'v'}
	if fam == unix.AF_INET {
		err = unix.Sendto(fd, msg, 0, &unix.SockaddrInet4{Addr: a.As4()})
	} else {
		err = unix.Sendto(fd, msg, 0, &unix.SockaddrInet6{Addr: a.As16()})
	}
	if err != nil {
		return err
	}
	tv := unix.NsecToTimeval((300 * time.Millisecond).Nanoseconds())
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	_, _, err = unix.Recvfrom(fd, make([]byte, 256), 0)
	return err
}

// inet is the simulated Internet: a web server, a UDP echo and a name server
// that all report which address called.
func inet([]string) error {
	seen := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if r.URL.Path == "/blob" {
			_, _ = io.CopyN(w, zeros{}, 64<<20)
			return
		}
		if r.URL.Path == "/sink" { // says how much of an upload arrived
			n, _ := io.Copy(io.Discard, r.Body)
			fmt.Fprint(w, n)
			return
		}
		fmt.Fprint(w, host)
	})
	go func() { _ = http.ListenAndServe(":80", seen) }()
	// One socket for each address, so that an answer comes from the address that
	// was asked.
	for _, a := range []string{web4, web6} {
		go serveUDP(net.JoinHostPort(a, "443"), func(from string, _ []byte) []byte { return []byte(from) })
	}
	serveUDP(net.JoinHostPort(publicNS, "53"), func(_ string, q []byte) []byte {
		if len(q) < 12 {
			return nil
		}
		q[2] |= 0x80
		q[3] = 0x83 // no such name
		return q
	})
	return nil
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func serveUDP(addr string, answer func(from string, b []byte) []byte) {
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	buf := make([]byte, 2048)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			continue
		}
		host, _, _ := net.SplitHostPort(from.String())
		if b := answer(host, buf[:n]); b != nil {
			_, _ = pc.WriteTo(b, from)
		}
	}
}

// flow keeps one TCP and one UDP conversation open and reports every gap, so a
// tunnel can be lost or switched under a running download.
func flow(args []string) error {
	fs := flag.NewFlagSet("flow", flag.ExitOnError)
	d := fs.Duration("for", 5*time.Second, "how long")
	_ = fs.Parse(args)
	end := time.Now().Add(*d)
	rep := map[string]any{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, to := range []string{web4 + ":443", "[" + web6 + "]:443"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A fresh socket for each packet, the way new requests behave, and a
			// steady pace, so that a lost one does not hold up the next.
			type try struct {
				at   time.Time
				from string
			}
			var tries []*try
			var open sync.WaitGroup
			for time.Now().Before(end) {
				t := &try{at: time.Now()}
				tries = append(tries, t)
				open.Add(1)
				go func() {
					defer open.Done()
					c, err := net.Dial("udp", to)
					if err != nil {
						return
					}
					defer c.Close()
					_, _ = c.Write([]byte("x"))
					_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
					buf := make([]byte, 100)
					if n, err := c.Read(buf); err == nil {
						t.from = string(buf[:n])
					}
				}()
				time.Sleep(2 * time.Millisecond)
			}
			open.Wait()
			last, worst, ok := tries[0].at, time.Duration(0), 0
			var from []string
			for _, t := range tries {
				if t.from == "" {
					continue
				}
				worst, last = max(worst, t.at.Sub(last)), t.at
				ok++
				if len(from) == 0 || from[len(from)-1] != t.from {
					from = append(from, t.from)
				}
			}
			mu.Lock()
			rep[to] = map[string]any{"tried": len(tries), "answered": ok, "worst_gap_ms": float64(worst.Microseconds()) / 1000, "seen_as": strings.Join(from, " ")}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return printJSON(rep)
}
