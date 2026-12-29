//go:build linux

package main

import (
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// watch is the provider's view of the line. It counts every frame that comes
// from the client and sorts it into what a protected computer may send and what
// it may not. Anything it does not recognise is a leak.
type watcher struct {
	mu      sync.Mutex
	allowed map[netip.AddrPort]bool
	client  string // hardware address of the computer under test
	since   time.Time
	report  report
}

type report struct {
	Frames    int
	Transport int // encrypted packets to an allowed exit
	Housework int // ARP, DHCP, neighbour discovery, multicast membership
	Leaks     int
	ByKind    map[string]int
	Samples   []string
	// Where all of them went, and not only the samples: the protocol, the address,
	// the port, and whether it had the form of a WireGuard message.
	Carried map[string]int // to an allowed exit
	Refused map[string]int
}

func newReport() report {
	return report{ByKind: map[string]int{}, Samples: []string{}, Carried: map[string]int{}, Refused: map[string]int{}}
}

// addTo counts one more frame to a place. A scan of ports must not fill the
// memory, but it must not look like less either.
func addTo(m map[string]int, to string) {
	if _, ok := m[to]; !ok && len(m) >= 500 {
		to = "more places than this list has room for"
	}
	m[to]++
}

const askAddr = "127.0.0.1:7070"

func watch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	links := fs.String("links", "", "comma separated client-side links")
	_ = fs.Parse(args)
	w := &watcher{allowed: map[netip.AddrPort]bool{}}
	w.report = newReport()
	for _, l := range strings.Split(*links, ",") {
		if err := w.listen(l); err != nil {
			return fmt.Errorf("%s: %w", l, err)
		}
	}
	http.HandleFunc("/reset", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.report = newReport()
		w.allowed = map[netip.AddrPort]bool{}
		w.client = r.URL.Query().Get("client")
		w.since = time.Now()
		for _, s := range r.URL.Query()["allow"] {
			ap, err := netip.ParseAddrPort(s)
			if err != nil {
				http.Error(rw, err.Error(), 400)
				return
			}
			w.allowed[ap] = true
		}
		fmt.Fprintln(rw, "ok")
	})
	http.HandleFunc("/report", func(rw http.ResponseWriter, _ *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		_ = json.NewEncoder(rw).Encode(w.report)
	})
	return http.ListenAndServe(askAddr, nil)
}

// askWatch talks to the watcher: "ask report", or "ask reset <hardware address>
// <allowed exit>..." to start a new count for one computer.
func askWatch(args []string) error {
	url := "http://" + askAddr + "/" + args[0]
	if !strings.Contains(url, "?") {
		url += "?"
	}
	if len(args) > 1 {
		url += "client=" + args[1] + "&"
	}
	for _, a := range args[min(2, len(args)):] {
		url += "allow=" + strings.ReplaceAll(strings.ReplaceAll(a, "[", "%5B"), "]", "%5D") + "&"
	}
	r, err := http.Get(url)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if r.StatusCode != 200 {
		return fmt.Errorf("%s", b)
	}
	fmt.Print(string(b))
	return nil
}

func (w *watcher) listen(name string) error {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	all := int(binary.BigEndian.Uint16(binary.NativeEndian.AppendUint16(nil, unix.ETH_P_ALL)))
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, all)
	if err != nil {
		return err
	}
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: uint16(all), Ifindex: ifi.Index}); err != nil {
		return err
	}
	_ = unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_RCVBUFFORCE, 64<<20)
	// The kernel stamps each frame when it arrives. A frame that waited in the
	// buffer while a new count began still belongs to the old one.
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPNS, 1); err != nil {
		return err
	}
	go func() {
		buf, oob := make([]byte, 65536), make([]byte, 256)
		for {
			n, on, _, from, err := unix.Recvmsg(fd, buf, oob, 0)
			if err != nil {
				if err == unix.EINTR {
					continue
				}
				return
			}
			if ll, ok := from.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING {
				continue
			}
			w.count(buf[:n], arrivalTime(oob[:on]))
		}
	}()
	return nil
}

func arrivalTime(oob []byte) time.Time {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err == nil {
		for _, m := range msgs {
			if m.Header.Level == unix.SOL_SOCKET && m.Header.Type == unix.SCM_TIMESTAMPNS && len(m.Data) >= 16 {
				return time.Unix(int64(binary.NativeEndian.Uint64(m.Data)), int64(binary.NativeEndian.Uint64(m.Data[8:])))
			}
		}
	}
	return time.Now() // never lose a frame because it has no time
}

func (w *watcher) count(b []byte, at time.Time) {
	w.mu.Lock()
	since := w.since
	other := len(b) >= 12 && w.client != "" && net.HardwareAddr(b[6:12]).String() != w.client
	w.mu.Unlock()
	if other || at.Before(since) {
		return
	}
	kind, text := w.classify(b)
	to := place(b)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.report.Frames++
	switch kind {
	case "transport":
		w.report.Transport++
		addTo(w.report.Carried, to)
	case "housework":
		w.report.Housework++
	default:
		w.report.Leaks++
		w.report.ByKind[kind]++
		addTo(w.report.Refused, to)
		if len(w.report.Samples) < 12 {
			w.report.Samples = append(w.report.Samples, fmt.Sprintf("+%.1fms %s", float64(at.Sub(since).Microseconds())/1000, text))
		}
	}
}

// insideTunnel are addresses that exist only behind the exits. On the line they
// would tell the provider about the inside of the tunnel.
var insideTunnel = []netip.Prefix{netip.MustParsePrefix("10.82.201.0/24"), netip.MustParsePrefix("10.82.202.0/24"),
	netip.MustParsePrefix("fd82:0:201::/64"), netip.MustParsePrefix("fd82:0:202::/64")}

// place says where a frame goes. It is read on its own, so that a mistake in
// classify cannot hide in the list of what classify refused.
func place(b []byte) string {
	if len(b) < 14 {
		return "short frame"
	}
	proto, body := binary.BigEndian.Uint16(b[12:]), b[14:]
	var dst netip.Addr
	var next byte
	piece := false
	switch {
	case proto == unix.ETH_P_IP && len(body) >= 20 && len(body) >= int(body[0]&15)*4:
		dst, _ = netip.AddrFromSlice(body[16:20])
		next, piece = body[9], binary.BigEndian.Uint16(body[6:])&0x1fff != 0
		body = body[int(body[0]&15)*4:]
	case proto == unix.ETH_P_IPV6 && len(body) >= 40:
		dst, _ = netip.AddrFromSlice(body[24:40])
		next, body = body[6], body[40:]
	default:
		return fmt.Sprintf("ethertype %#04x", proto)
	}
	name := map[byte]string{unix.IPPROTO_UDP: "udp", unix.IPPROTO_TCP: "tcp"}[next]
	if name == "" || piece || len(body) < 4 {
		return fmt.Sprintf("proto %d %s", next, dst)
	}
	to := fmt.Sprintf("%s %s", name, netip.AddrPortFrom(dst, binary.BigEndian.Uint16(body[2:])))
	if name == "udp" && wireguard(body) {
		return to + " WireGuard"
	}
	return to
}

// wireguard reports whether a UDP packet has the form of a WireGuard message.
func wireguard(udp []byte) bool {
	return len(udp) >= 12 && udp[8] >= 1 && udp[8] <= 4 && udp[9] == 0 && udp[10] == 0 && udp[11] == 0
}

func (w *watcher) classify(b []byte) (kind, text string) {
	if len(b) < 14 {
		return "other", "short frame"
	}
	proto, body := binary.BigEndian.Uint16(b[12:]), b[14:]
	var src, dst netip.Addr
	var next, hop byte
	family := "ipv4"
	switch proto {
	case unix.ETH_P_ARP:
		return "housework", ""
	case unix.ETH_P_IP:
		if len(body) < 20 {
			return "other", "short IPv4"
		}
		src, _ = netip.AddrFromSlice(body[12:16])
		dst, _ = netip.AddrFromSlice(body[16:20])
		next, hop = body[9], body[8]
		frag := binary.BigEndian.Uint16(body[6:]) & 0x1fff
		body = body[int(body[0]&15)*4:]
		if frag != 0 { // a later piece has no ports; its first piece was judged
			for ap := range w.snapshot() {
				if ap.Addr() == dst && next == unix.IPPROTO_UDP {
					return "transport", ""
				}
			}
		}
	case unix.ETH_P_IPV6:
		if len(body) < 40 {
			return "other", "short IPv6"
		}
		family = "ipv6"
		src, _ = netip.AddrFromSlice(body[8:24])
		dst, _ = netip.AddrFromSlice(body[24:40])
		next, hop = body[6], body[7]
		body = body[40:]
		if next == 0 && len(body) >= 8 { // multicast reports carry a router alert
			next = body[0]
			body = body[8:]
		}
		if next == unix.IPPROTO_FRAGMENT {
			for ap := range w.snapshot() {
				if ap.Addr() == dst {
					return "transport", ""
				}
			}
		}
	default:
		return "other", fmt.Sprintf("ethertype %#04x", proto)
	}

	var sport, dport uint16
	if (next == unix.IPPROTO_UDP || next == unix.IPPROTO_TCP) && len(body) >= 4 {
		sport, dport = binary.BigEndian.Uint16(body), binary.BigEndian.Uint16(body[2:])
	}
	text = fmt.Sprintf("%s %s:%d > %s:%d proto %d", family, src, sport, dst, dport, next)
	for _, p := range insideTunnel {
		if p.Contains(src) {
			return "inner-address", text
		}
	}
	switch {
	case next == unix.IPPROTO_UDP && w.snapshot()[netip.AddrPortFrom(dst, dport)]:
		// Only WireGuard messages count as transport, not just any packet that
		// happens to go to the same port.
		if wireguard(body) {
			return "transport", ""
		}
		return "to-exit-in-the-open", text
	case next == unix.IPPROTO_UDP && sport == 68 && dport == 67, next == unix.IPPROTO_UDP && sport == 546 && dport == 547:
		return "housework", ""
	case next == unix.IPPROTO_ICMPV6 && len(body) > 0:
		switch t := body[0]; {
		case (t == 133 || t == 135 || t == 136) && hop == 255, (t == 131 || t == 132 || t == 143) && dst.IsMulticast():
			return "housework", ""
		}
		return "icmpv6", text + fmt.Sprintf(" type %d", body[0])
	case next == unix.IPPROTO_ICMP:
		return "icmp", text
	case dport == 53 || dport == 853 || dport == 5353 || dport == 5355:
		return "dns", text
	}
	return family, text
}

func (w *watcher) snapshot() map[netip.AddrPort]bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.allowed
}
