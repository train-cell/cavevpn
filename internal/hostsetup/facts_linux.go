//go:build linux

package hostsetup

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vishvananda/netlink"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Look collects the facts. It reads the kernel's own tables and sends nothing.
func Look() (Facts, error) {
	var f Facts
	for _, name := range []string{"nft", "unbound", "unbound-checkconf", "systemctl", "systemd-run"} {
		if _, err := exec.LookPath(name); err != nil {
			f.Missing = append(f.Missing, name)
		}
	}
	links, err := netlink.LinkList()
	if err != nil {
		return f, err
	}
	names := map[int]string{}
	for _, l := range links {
		a := l.Attrs()
		names[a.Index] = a.Name
		if a.Name == "lo" || strings.HasPrefix(a.Name, "cavevpn") {
			continue
		}
		i := Interface{Name: a.Name}
		list, err := netlink.AddrList(l, netlink.FAMILY_ALL)
		if err != nil {
			return f, err
		}
		for _, x := range list {
			p, ok := netip.AddrFromSlice(x.IP)
			ones, _ := x.Mask.Size()
			if ok && !p.Unmap().IsLinkLocalUnicast() {
				i.Addresses = append(i.Addresses, netip.PrefixFrom(p.Unmap(), ones))
			}
		}
		f.Interfaces = append(f.Interfaces, i)
	}
	for _, fam := range []int{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		routes, err := netlink.RouteList(nil, fam)
		if err != nil {
			return f, err
		}
		for _, r := range routes {
			whole := r.Dst == nil
			if r.Dst != nil {
				ones, _ := r.Dst.Mask.Size()
				whole = ones == 0
				if a, ok := netip.AddrFromSlice(r.Dst.IP); ok && !whole && !a.IsLinkLocalUnicast() && !a.IsMulticast() && !strings.HasPrefix(names[r.LinkIndex], "cavevpn") {
					f.Routes = append(f.Routes, netip.PrefixFrom(a.Unmap(), ones))
				}
			}
			if !whole {
				continue
			}
			at := r.LinkIndex
			if at == 0 && len(r.MultiPath) > 0 {
				at = r.MultiPath[0].LinkIndex
			}
			if to := &f.Default4; fam == netlink.FAMILY_V4 && *to == "" {
				*to = names[at]
			}
			if to := &f.Default6; fam == netlink.FAMILY_V6 && *to == "" {
				*to = names[at]
			}
		}
	}
	// Asking the kernel for a route sends no packet. The addresses are the
	// well-known ones of a public resolver.
	if f.Default4 != "" {
		f.Source4 = source("1.1.1.1")
	}
	if f.Default6 != "" {
		f.Source6 = source("2606:4700:4700::1111")
	}
	if f.Listening, err = listening(); err != nil {
		return f, err
	}
	f.SSH = session(os.Getpid())
	return f, nil
}

func source(to string) netip.Addr {
	routes, err := netlink.RouteGet(netip.MustParseAddr(to).AsSlice())
	if err != nil || len(routes) == 0 {
		return netip.Addr{}
	}
	a, _ := netip.AddrFromSlice(routes[0].Src)
	if a = a.Unmap(); !a.IsGlobalUnicast() {
		return netip.Addr{}
	}
	return a
}

type entry struct {
	local  netip.AddrPort
	inode  string
	listen bool
}

// table reads one of the kernel's socket tables.
func table(name string) ([]entry, error) {
	f, err := os.Open("/proc/net/" + name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // the machine has no IPv6
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []entry
	r := bufio.NewScanner(f)
	r.Scan() // headings
	for r.Scan() {
		c := strings.Fields(r.Text())
		if len(c) < 10 {
			continue
		}
		local, ok := socketAddress(c[1])
		if !ok {
			continue
		}
		listen := c[3] == "0A"
		if strings.HasPrefix(name, "udp") {
			listen = strings.HasSuffix(c[2], ":0000")
		}
		out = append(out, entry{local, c[9], listen})
	}
	return out, r.Err()
}

func socketAddress(s string) (netip.AddrPort, bool) {
	host, port, _ := strings.Cut(s, ":")
	raw, err := hex.DecodeString(host)
	n, err2 := strconv.ParseUint(port, 16, 16)
	if err != nil || err2 != nil || len(raw)%4 != 0 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 { // each word is in the order of this machine
		binary.NativeEndian.PutUint32(raw[i:], binary.BigEndian.Uint32(raw[i:]))
	}
	a, ok := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(a.Unmap(), uint16(n)), ok
}

func listening() ([]Socket, error) {
	owners := map[string]string{}
	var out []Socket
	for _, name := range []string{"tcp", "tcp6", "udp", "udp6"} {
		list, err := table(name)
		if err != nil {
			return nil, err
		}
		for _, e := range list {
			if !e.listen || e.local.Addr().IsLoopback() {
				continue
			}
			if len(owners) == 0 {
				owners = programs()
			}
			out = append(out, Socket{netstate.Port{Protocol: name[:3], Port: e.local.Port()}, e.local.Addr(), owners[e.inode]})
		}
	}
	return out, nil
}

// programs maps sockets to the names of the programs that hold them.
func programs() map[string]string {
	out := map[string]string{"": ""}
	links, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, l := range links {
		to, err := os.Readlink(l)
		if err != nil {
			continue
		}
		if inode, ok := strings.CutPrefix(to, "socket:["); ok {
			dir := filepath.Dir(filepath.Dir(l))
			name, _ := os.ReadFile(dir + "/comm")
			inode = strings.TrimSuffix(inode, "]")
			// A service that systemd listens for has two holders. The real one
			// says more.
			if n := strings.TrimSpace(string(name)); out[inode] == "" || out[inode] == "systemd" {
				out[inode] = n
			}
		}
	}
	return out
}

// session finds the SSH connection that a process belongs to. The environment
// of this process is no help, because sudo clears it. The ones above still
// have theirs, which also finds a session inside tmux or screen. Such a one
// has no start time, so it never counts as new.
func session(pid int) *Session {
	var s *Session
	for range 64 {
		name, parent, started, ok := process(pid)
		if !ok || pid <= 1 {
			break
		}
		if name == "sshd" || name == "sshd-session" {
			if port := connected(pid); port != 0 {
				return &Session{Port: port, Started: uint64(started)}
			}
			s = &Session{}
		}
		if s == nil {
			env, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
			for _, v := range strings.Split(string(env), "\x00") {
				if c, ok := strings.CutPrefix(v, "SSH_CONNECTION="); ok {
					f := append([]string{""}, strings.Fields(c)...)
					n, _ := strconv.ParseUint(f[len(f)-1], 10, 16)
					s = &Session{Port: uint16(n)}
				}
			}
		}
		pid = parent
	}
	return s
}

func process(pid int) (name string, parent int, started int64, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0, 0, false
	}
	s := string(b)
	from, to := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if from < 0 || to < from {
		return "", 0, 0, false
	}
	c := strings.Fields(s[to+1:])
	if len(c) < 20 {
		return "", 0, 0, false
	}
	parent, err = strconv.Atoi(c[1])
	started, err2 := strconv.ParseInt(c[19], 10, 64)
	return s[from+1 : to], parent, started, err == nil && err2 == nil
}

// connected returns the local port of the TCP connection a process holds.
func connected(pid int) uint16 {
	links, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/fd/*")
	var mine []string
	for _, l := range links {
		if to, err := os.Readlink(l); err == nil && strings.HasPrefix(to, "socket:[") {
			mine = append(mine, strings.TrimSuffix(strings.TrimPrefix(to, "socket:["), "]"))
		}
	}
	for _, name := range []string{"tcp", "tcp6"} {
		list, _ := table(name)
		for _, e := range list {
			if !e.listen && slices.Contains(mine, e.inode) {
				return e.local.Port()
			}
		}
	}
	return 0
}

// ticks is the time since the machine started, in the unit of process starts.
func ticks() (uint64, error) {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	up, _, _ := strings.Cut(string(b), " ")
	s, err := strconv.ParseFloat(up, 64)
	return uint64(s * 100), err // USER_HZ is 100 on every Linux of today
}

func bootID() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b))
}
