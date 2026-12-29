// Command exit plays the rest of the world for the tests on a real macOS and a
// real Windows: a router, a web server and an exit server that is reached like
// one on the Internet. It is never part of a package.
//
// On macOS it sits at the far end of a pair of fake network cards (feth). The
// computer sends its packets out through the near end like through any other
// card, and this program answers them with an IP stack of its own. The addresses
// below therefore belong to somebody else, as those of a real server do. An
// address of the computer itself would not do: macOS sends those over lo0, where
// the guard lets everything through.
//
// With -plain it uses the ordinary sockets of the system it runs on, for a
// second computer or a container. With -sink it is only a place that many
// connections can send to, and with -call it sends to somewhere outside as well.
package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// The addresses are reserved for documentation or for private use.
var (
	routerV4 = netip.MustParseAddr("172.31.77.1")
	routerV6 = netip.MustParseAddr("fd77::1")
	exitV4   = netip.MustParseAddr("203.0.113.1")

	// Web servers with the same addresses on both sides. What they answer tells
	// which way a program went.
	webV4 = netip.MustParseAddr("198.51.100.10")
	webV6 = netip.MustParseAddr("2001:db8:100::10")
	dnsV4 = netip.MustParseAddr("198.51.100.53") // a name server that nobody chose

	insideV4 = netip.MustParseAddr("10.77.201.1")
	insideV6 = netip.MustParseAddr("fd77:0:201::1")
	clientV4 = netip.MustParsePrefix("10.77.201.2/32")
	clientV6 = netip.MustParsePrefix("fd77:0:201::2/128")
)

const tunnelMTU = 1420

func main() {
	if err := refuse(os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	card := flag.String("card", "", "network card to read and write whole frames on")
	plain := flag.Bool("plain", false, "use the ordinary sockets of this system")
	endpoint := flag.String("endpoint", exitV4.String()+":51820", "where the client finds the exit")
	dir := flag.String("dir", "", "folder for the keys and the file of the client")
	control := flag.String("control", "127.0.0.1:47177", "where the test asks what was seen")
	sink := flag.String("sink", "", "only take what comes at this address, over TCP and UDP")
	call := flag.String("call", "", "with -sink: keep sending to this address, which is reserved for documentation")
	flag.Parse()
	if *sink != "" {
		if *call != "" {
			go func() {
				if err := callOut(context.Background(), *call, 100*time.Millisecond); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
			}()
		}
		if err := serveSink(context.Background(), *sink, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(*card, *plain, *endpoint, *dir, *control); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// refuse keeps this program away from a computer that somebody uses.
func refuse(env func(string) string) error {
	if env("GITHUB_ACTIONS") != "true" || env("RUNNER_ENVIRONMENT") != "github-hosted" {
		return errors.New("refused: this only runs on a hosted machine of GitHub that is thrown away afterwards (GITHUB_ACTIONS=true and RUNNER_ENVIRONMENT=github-hosted)")
	}
	return nil
}

func run(card string, plain bool, endpoint, dir, control string) error {
	if (card == "") == !plain || dir == "" {
		return errors.New("usage: exit -dir FOLDER (-card NAME | -plain)")
	}
	at, err := netip.ParseAddrPort(endpoint)
	if err != nil {
		return err
	}
	k, err := keysIn(dir, at)
	if err != nil {
		return err
	}
	seen := newRecord()
	var bind conn.Bind = conn.NewDefaultBind()
	if plain {
		l, err := net.Listen("tcp", ":80")
		if err != nil {
			return err
		}
		go serveWeb("outside", l)
	} else {
		w, err := openCard(card)
		if err != nil {
			return err
		}
		o, err := newOutside(w, at)
		if err != nil {
			return err
		}
		bind = o.bind()
	}
	dev, err := startExit(bind, k, at.Port(), seen)
	if err != nil {
		return err
	}
	defer dev.Close()

	l, err := net.Listen("tcp", control)
	if err != nil {
		return err
	}
	defer l.Close()
	go func() { _ = http.Serve(l, seen) }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Println("ready") // the test waits for this line
	<-ctx.Done()
	return nil
}

// startExit is the exit server: the WireGuard side and what lies behind it.
func startExit(bind conn.Bind, k keys, port uint16, seen *record) (*device.Device, error) {
	t, behind, err := netstack.CreateNetTUN([]netip.Addr{insideV4, insideV6, webV4, webV6, dnsV4}, nil, tunnelMTU)
	if err != nil {
		return nil, err
	}
	if err := serveInside(behind, seen); err != nil {
		return nil, err
	}
	dev := device.NewDevice(&watched{Device: t, seen: seen}, bind, device.NewLogger(device.LogLevelSilent, ""))
	var b strings.Builder
	set := func(key, value string) { b.WriteString(key + "=" + value + "\n") }
	set("private_key", hex.EncodeToString(k.Server))
	set("listen_port", fmt.Sprint(port))
	set("public_key", hex.EncodeToString(public(k.Client)))
	set("preshared_key", hex.EncodeToString(k.Shared))
	set("allowed_ip", clientV4.String())
	set("allowed_ip", clientV6.String())
	if err := dev.IpcSet(b.String()); err != nil {
		return nil, err
	}
	return dev, dev.Up()
}

// keys stay the same when the exit is stopped and started again, as they would
// for a server that restarts.
type keys struct{ Server, Client, Shared []byte }

func keysIn(dir string, at netip.AddrPort) (keys, error) {
	var k keys
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return k, err
	}
	file := filepath.Join(dir, "keys.json")
	if b, err := os.ReadFile(file); err == nil {
		return k, json.Unmarshal(b, &k)
	}
	for _, to := range []*[]byte{&k.Server, &k.Client, &k.Shared} {
		*to = make([]byte, 32)
		_, _ = rand.Read(*to)
	}
	for _, private := range [][]byte{k.Server, k.Client} {
		private[0] &= 248
		private[31] = private[31]&127 | 64
	}
	b, err := json.Marshal(k)
	if err != nil {
		return k, err
	}
	return k, errors.Join(os.WriteFile(file, b, 0o600), os.WriteFile(filepath.Join(dir, "client.conf"), []byte(clientFile(k, at)), 0o600))
}

func public(private []byte) []byte {
	p, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		panic(err) // the length is always right
	}
	return p.PublicKey().Bytes()
}

// clientFile is what somebody who runs a WireGuard server hands over.
func clientFile(k keys, at netip.AddrPort) string {
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s, %s
DNS = %s, %s

[Peer]
PublicKey = %s
PresharedKey = %s
Endpoint = %s
AllowedIPs = 0.0.0.0/0, ::/0
PersistentKeepalive = 15
`, b64(k.Client), clientV4, clientV6, insideV4, insideV6, b64(public(k.Server)), b64(k.Shared), at)
}
