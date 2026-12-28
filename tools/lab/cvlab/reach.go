//go:build linux

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

// serve is a program of the person that listens on every address, over TCP and
// UDP. It writes down who reached it, because a datagram that arrives has done
// its work even when the answer is lost.
func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	port := fs.String("port", "8000", "port for both protocols")
	text := fs.String("text", "private", "what it hands out")
	path := fs.String("log", "/tmp/reached", "file that names every caller")
	_ = fs.Parse(args)
	log, err := os.OpenFile(*path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", ":"+*port)
	if err != nil {
		return err
	}
	pc, err := net.ListenPacket("udp", ":"+*port)
	if err != nil {
		return err
	}
	fmt.Println("listening")
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, from, err := pc.ReadFrom(buf); err == nil {
				fmt.Fprintln(log, "udp", from)
				_, _ = pc.WriteTo([]byte(*text), from)
			}
		}
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		fmt.Fprintln(log, "tcp", c.RemoteAddr())
		_, _ = io.WriteString(c, *text)
		_ = c.Close()
	}
}

// reach tries to get to programs the way somebody at the exit would, and prints
// what each of them handed out. An empty text means that nothing came back.
func reach(args []string) error {
	fs := flag.NewFlagSet("reach", flag.ExitOnError)
	wait := fs.Duration("wait", time.Second, "how long to wait for an answer")
	_ = fs.Parse(args)
	out := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	try := func(name string, f func(context.Context) (string, error)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), *wait)
			defer cancel()
			got, _ := f(ctx)
			mu.Lock()
			defer mu.Unlock()
			out[name] = got
		}()
	}
	for _, to := range fs.Args() {
		if a, err := netip.ParseAddr(to); err == nil {
			try("ping "+to, func(ctx context.Context) (string, error) {
				if err := ping(ctx, "", a.String()); err != nil {
					return "", err
				}
				return "answered", nil
			})
			continue
		}
		for _, proto := range []string{"tcp", "udp"} {
			try(proto+" "+to, func(ctx context.Context) (string, error) {
				c, err := dialer("").DialContext(ctx, proto, to)
				if err != nil {
					return "", err
				}
				defer c.Close()
				end, _ := ctx.Deadline()
				_ = c.SetDeadline(end)
				if proto == "udp" {
					if _, err := io.WriteString(c, "x"); err != nil {
						return "", err
					}
				}
				buf := make([]byte, 256)
				n, err := c.Read(buf)
				return strings.TrimSpace(string(buf[:n])), err
			})
		}
	}
	wg.Wait()
	return printJSON(out)
}
