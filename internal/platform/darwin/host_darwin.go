package darwin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/policy"
)

// New returns the adapter for this Mac. Nothing happens until a method is called.
func New(o Options) *Adapter { return newAdapter(o, system{}) }

type system struct{}

// run starts one of the tools of the system by its full path, with an empty
// environment. Nothing secret is ever an argument: arguments are visible to
// everybody on the computer.
func (system) run(ctx context.Context, stdin, tool string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, tool, args...)
	c.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	c.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	c.Stdout = &out
	if err := c.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", errors.New("a system tool failed") // its text may name addresses
		}
		return "", err
	}
	return out.String(), nil
}

func (system) openTunnel(mtu int) (wire, error) { return openTunnel(mtu) }

func (system) linkExists(name string) bool {
	_, err := net.InterfaceByName(name)
	return err == nil
}

func (system) card(name string) (uplink, error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return uplink{}, err
	}
	return uplink{index: i.Index, mtu: i.MTU, name: i.Name}, nil
}

func (system) nets() []policy.LocalNet {
	var out []policy.LocalNet
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 || i.Name == tunnelLink {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(n.IP)
			ones, _ := n.Mask.Size()
			if ok {
				out = append(out, policy.LocalNet{Prefix: netip.PrefixFrom(ip.Unmap(), ones)})
			}
		}
	}
	return out
}

func (system) account(name string) (uint32, bool) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, false
	}
	id, err := strconv.ParseUint(u.Uid, 10, 32)
	return uint32(id), err == nil
}

func (system) admin() bool { return os.Geteuid() == 0 }

// probe sends one empty packet to an address reserved for documentation, tied
// to the network card. Nobody can receive it.
func (system) probe(card int, v6 bool) error {
	network, to, level, option := "udp4", "192.0.2.1:9", unix.IPPROTO_IP, unix.IP_BOUND_IF
	if v6 {
		network, to, level, option = "udp6", "[2001:db8::1]:9", unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF
	}
	d := net.Dialer{Timeout: time.Second, Control: func(_, _ string, c syscall.RawConn) error {
		var e error
		if err := c.Control(func(fd uintptr) { e = unix.SetsockoptInt(int(fd), level, option, card) }); err != nil {
			return err
		}
		return e
	}}
	c, err := d.Dial(network, to)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Write([]byte{0})
	return err
}

// ask sends one question for the root zone and waits for the matching answer.
func (system) ask(ctx context.Context, server netip.Addr) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: uint16(time.Now().UnixNano()), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeNS, Class: dnsmessage.ClassINET}}}
	msg, err := q.Pack()
	if err != nil {
		return false
	}
	for ctx.Err() == nil {
		var d net.Dialer
		c, err := d.DialContext(ctx, "udp", netip.AddrPortFrom(server, 53).String())
		if err == nil {
			_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
			buf := make([]byte, 4096)
			if _, err = c.Write(msg); err == nil {
				var n int
				if n, err = c.Read(buf); err == nil {
					var h dnsmessage.Parser
					if head, e := h.Start(buf[:n]); e == nil && head.ID == q.ID && head.Response {
						_ = c.Close()
						return true
					}
				}
			}
			_ = c.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond): // a refusal comes back at once
		}
	}
	return false
}

// routeChanges wakes on every message of the kernel about changed links,
// addresses and routes. It only listens.
func (system) routeChanges(ctx context.Context) (<-chan struct{}, error) {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "route")
	out := make(chan struct{}, 1)
	context.AfterFunc(ctx, func() { _ = f.Close() })
	go func() {
		defer close(out)
		buf := make([]byte, 8192)
		for {
			n, err := f.Read(buf)
			if err != nil {
				if ctx.Err() != nil || errors.Is(err, os.ErrClosed) {
					return
				}
				time.Sleep(settle) // a full buffer only means that a lot changed
			} else if !tellsChange(buf[:n]) {
				continue
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out, nil
}

// powerChanges lets a small tool of the system wait for the notification that
// IOKit posts when the power source changes.
func (system) powerChanges(ctx context.Context) <-chan struct{} {
	out := make(chan struct{}, 1)
	c := exec.CommandContext(ctx, "/usr/bin/notifyutil", "-w", "com.apple.system.powersources.source")
	c.Env = []string{"LC_ALL=C"}
	pipe, err := c.StdoutPipe()
	if err == nil {
		err = c.Start()
	}
	if err != nil {
		close(out)
		return out
	}
	go func() {
		defer close(out)
		for s := bufio.NewScanner(pipe); s.Scan(); {
			select {
			case out <- struct{}{}:
			default:
			}
		}
		_ = c.Wait()
	}()
	return out
}

func (system) wakeTime() int64 {
	tv, err := unix.SysctlTimeval("kern.waketime")
	if err != nil {
		return 0
	}
	return tv.Nano()
}

func (system) consoleUser() uint32 {
	var st unix.Stat_t
	if unix.Stat("/dev/console", &st) != nil {
		return 0
	}
	return st.Uid
}
