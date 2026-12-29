// Command panel-gateway runs the real gateway daemon and the real network
// engine above a simulated kernel, so that the admin panel can be used and
// tested on any computer without touching its network. It is never shipped.
//
// It prints the address as one JSON line and then answers one JSON command per
// line, until its input ends.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/train-cell/cavevpn/internal/gatewaydaemon"
	"github.com/train-cell/cavevpn/internal/invite"
	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
	"github.com/train-cell/cavevpn/internal/netstate"
)

type command struct {
	Do     string `json:"do"`
	On     bool   `json:"on"`
	Invite string `json:"invite"`
	ID     string `json:"id"`
}

func main() {
	panel := flag.String("panel", "apps/admin-web/dist", "the built panel")
	port := flag.Int("port", 0, "port on localhost, 0 for any")
	lists := flag.Bool("lists", true, "put a small example list behind every filter")
	flag.Parse()
	if err := run(*panel, *port, *lists); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// tunnel gives its connections the inner address of a device, which only a
// real tunnel can do otherwise.
type tunnel struct {
	net.Listener
	mu   sync.Mutex
	addr netip.Addr
}

type inner struct {
	net.Conn
	from net.Addr
}

func (c inner) RemoteAddr() net.Addr { return c.from }

func (t *tunnel) Accept() (net.Conn, error) {
	c, err := t.Listener.Accept()
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return inner{c, net.TCPAddrFromAddrPort(netip.AddrPortFrom(t.addr, 40000))}, nil
}

func run(panel string, port int, lists bool) error {
	dir, err := os.MkdirTemp("", "cvp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	filters := filepath.Join(dir, "filters")
	for _, d := range []string{"net", "data", "filters"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			return err
		}
	}
	if lists {
		for _, c := range netstate.Categories {
			if err := os.WriteFile(filepath.Join(filters, netstate.ZoneFile(c)), []byte(netstate.FilterZone(c, []string{c + ".example.com"})), 0o600); err != nil {
				return err
			}
		}
	}
	k := nettest.NewKernel()
	h, err := nettest.Start(filepath.Join(dir, "net"), k)
	if err != nil {
		return err
	}
	defer h.Stop()
	d, err := gatewaydaemon.New(context.Background(), gatewaydaemon.Options{
		Dir: filepath.Join(dir, "data"), Filters: filters, Version: "0.1.0-test", Host: nettest.Host(), Helper: h.Client, Panel: os.DirFS(panel),
	})
	if err != nil {
		return err
	}
	browser, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	desktop, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	self, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	inside := &tunnel{Listener: self, addr: netip.MustParseAddr("127.0.0.1")}
	sock := filepath.Join(dir, "c")
	console, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- d.Run(ctx, gatewaydaemon.Listeners{Browser: []net.Listener{browser}, Desktop: []net.Listener{desktop}, Console: console, Self: []net.Listener{inside}})
	}()

	out := json.NewEncoder(os.Stdout)
	if err := out.Encode(map[string]any{"url": fmt.Sprintf("http://localhost:%d/", browser.Addr().(*net.TCPAddr).Port)}); err != nil {
		return err
	}
	root := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		var c command
		answer := map[string]any{}
		err := json.Unmarshal(in.Bytes(), &c)
		if err == nil {
			switch c.Do {
			case "code":
				err = post(root, "http://console/v1/console/code", nil, &answer)
			case "exit":
				e := nettest.Exit("ex-1")
				e.Label = "Frankfurt"
				_, err = h.Root.SaveExit(ctx, nethelper.ExitSaveArgs{Exit: e, PrivateKey: make([]byte, 32)})
			case "exit-lost":
				k.Health(func(p netstate.Profile) nethelper.Health {
					r := nettest.Good(p)
					if c.On && p.Mode == netstate.ModeExit {
						r.Tunnel = nethelper.Finding{Status: "fail", At: time.Now().UTC()}
					}
					return r
				})
			case "provider-silent":
				k.Health(func(p netstate.Profile) nethelper.Health {
					r := nettest.Good(p)
					if c.On {
						r.Upstream = nethelper.Finding{Status: "fail", Code: "DNS_UNAVAILABLE", At: time.Now().UTC()}
					}
					return r
				})
			case "refuse": // a step of the kernel fails
				k.Fail(c.ID, c.On)
			case "join": // the device's side of an invitation
				var i invite.Invite
				if i, err = invite.Parse(c.Invite); err == nil {
					inside.mu.Lock()
					inside.addr = i.Addresses[0]
					inside.mu.Unlock()
					err = post(&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}, "http://"+self.Addr().String()+"/v1/self/confirm", map[string]string{"code": i.Code()}, &answer)
				}
			case "traffic":
				k.Traffic(c.ID, 48_000_000, 2_100_000)
			case "path": // how the kernel would send the packets of a device
				answer["path"] = k.Path(c.ID)
			case "key":
				answer["key"] = nettest.Key(byte(len(c.ID) + 20))
			case "helper-gone":
				h.Client.Close()
			default:
				err = errors.New("unknown command")
			}
		}
		if err != nil {
			answer = map[string]any{"error": err.Error()}
		}
		if err := out.Encode(answer); err != nil {
			break
		}
	}
	cancel()
	return <-done
}

func post(c *http.Client, url string, body, into any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	if body == nil {
		raw = nil
	}
	q, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if body != nil {
		q.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", res.Status, answer)
	}
	return json.Unmarshal(answer, into)
}
