//go:build linux

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ownNames are the only questions the agent and its resolver ask during a test.
// They count up while nobody answers. Every other packet that arrives through the
// tunnel belongs to an application.
var ownNames = regexp.MustCompile(`^(cavevpn-check\.invalid|(child|agent)[0-9]+\.ok\.test)$`)

// wakeUp is where the adapter sends one empty packet to start the handshake.
var wakeUp = netip.MustParseAddr("192.0.2.1")

type arrival struct {
	at   int64
	text string
}

// arrivals is the exit's view: what came out of the tunnel, and when.
func arrivals(args []string) error {
	fs := flag.NewFlagSet("arrivals", flag.ExitOnError)
	link := fs.String("link", "wg0", "tunnel link of the exit")
	_ = fs.Parse(args)
	ifi, err := net.InterfaceByName(*link)
	if err != nil {
		return err
	}
	all := int(binary.BigEndian.Uint16(binary.NativeEndian.AppendUint16(nil, unix.ETH_P_ALL)))
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, all)
	if err != nil {
		return err
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: uint16(all), Ifindex: ifi.Index}); err != nil {
		return err
	}
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, 64<<20)
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPNS, 1); err != nil {
		return err
	}

	var mu sync.Mutex
	var apps, own []arrival
	go func() {
		buf, oob := make([]byte, 65536), make([]byte, 256)
		for {
			n, on, _, from, err := unix.Recvmsg(fd, buf, oob, 0)
			if err != nil {
				time.Sleep(time.Millisecond)
				continue
			}
			if ll, ok := from.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING {
				continue
			}
			text, mine := describe(buf[:n])
			a := arrival{arrivalTime(oob[:on]).UnixNano(), text}
			mu.Lock()
			if mine {
				own = append(own, a)
			} else {
				apps = append(apps, a)
			}
			mu.Unlock()
		}
	}()

	// /between?from=&to= counts what arrived in a span of kernel time.
	http.HandleFunc("/between", func(rw http.ResponseWriter, r *http.Request) {
		from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
		to, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
		pick := func(in []arrival) (n int, first int64, last int64, samples []string) {
			samples = []string{}
			for _, a := range in {
				if a.at < from || to != 0 && a.at > to {
					continue
				}
				if n == 0 {
					first = a.at
				}
				n, last = n+1, a.at
				if len(samples) < 6 {
					samples = append(samples, fmt.Sprintf("+%.2fms %s", float64(a.at-from)/1e6, a.text))
				}
			}
			return
		}
		mu.Lock()
		defer mu.Unlock()
		an, af, al, as := pick(apps)
		on, _, _, os := pick(own)
		_ = json.NewEncoder(rw).Encode(map[string]any{"Applications": an, "First": af, "Last": al, "Samples": as, "Own": on, "OwnSamples": os, "Now": time.Now().UnixNano()})
	})
	return http.ListenAndServe(askAddr, nil)
}

func describe(b []byte) (text string, own bool) {
	if len(b) < 1 {
		return "empty", false
	}
	var src, dst netip.Addr
	var next byte
	body := b
	switch {
	case b[0]>>4 == 4 && len(b) >= 20:
		src, _ = netip.AddrFromSlice(b[12:16])
		dst, _ = netip.AddrFromSlice(b[16:20])
		next, body = b[9], b[int(b[0]&15)*4:]
	case b[0]>>4 == 6 && len(b) >= 40:
		src, _ = netip.AddrFromSlice(b[8:24])
		dst, _ = netip.AddrFromSlice(b[24:40])
		next, body = b[6], b[40:]
	default:
		return "unknown", false
	}
	port := uint16(0)
	if (next == unix.IPPROTO_UDP || next == unix.IPPROTO_TCP) && len(body) >= 4 {
		port = binary.BigEndian.Uint16(body[2:])
	}
	if dst == wakeUp {
		return "wake-up of the tunnel", true
	}
	if port == 53 && next == unix.IPPROTO_UDP && len(body) > 8 {
		name := question(body[8:])
		return "question for " + name, ownNames.MatchString(name)
	}
	return fmt.Sprintf("%s > %s:%d proto %d", src, dst, port, next), false
}

func question(b []byte) string {
	var labels []string
	for i := 12; i < len(b) && b[i] != 0; i += int(b[i]) + 1 {
		if i+1+int(b[i]) > len(b) {
			return "unreadable"
		}
		labels = append(labels, string(b[i+1:i+1+int(b[i])]))
	}
	return strings.ToLower(strings.Join(labels, "."))
}

// lookup asks one server for one name, to see whether an account may do that.
func lookup(args []string) error {
	fs := flag.NewFlagSet("lookup", flag.ExitOnError)
	server := fs.String("server", "", "name server, empty for the system's own")
	proto := fs.String("proto", "udp", "udp or tcp")
	_ = fs.Parse(args)
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	r := &net.Resolver{PreferGo: true}
	if *server != "" {
		r.Dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer("").DialContext(ctx, *proto, net.JoinHostPort(*server, "53"))
		}
	}
	got, err := r.LookupHost(ctx, strings.TrimSuffix(fs.Arg(0), ".")+".")
	if err != nil {
		return err
	}
	fmt.Println(strings.Join(got, " "))
	return nil
}
