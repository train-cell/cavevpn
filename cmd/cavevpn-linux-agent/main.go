// cavevpn-linux-agent is the real Linux platform-agent binary (P07-02) executed
// inside the isolated Docker lab container to prove our own Go adapter code
// establishes real kernel WireGuard, atomic nftables guard, tunnel DNS
// verification, and clean restore.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/train-cell/cavevpn/internal/adapter"
)

func main() {
	action := flag.String("action", "caps", "caps|connect|verify|restore")
	iface := flag.String("iface", "wg0", "wireguard interface")
	endpointIP := flag.String("endpoint-ip", "", "endpoint IP")
	endpointPort := flag.Int("endpoint-port", 51820, "endpoint UDP port")
	keyFile := flag.String("key-file", "", "client private key path")
	peerPubFile := flag.String("peer-pub-file", "", "peer public key path")
	addrV4 := flag.String("addr-v4", "10.77.200.2/24", "tunnel IPv4 CIDR")
	addrV6 := flag.String("addr-v6", "fd77:200::2/64", "tunnel IPv6 CIDR")
	routeV4 := flag.String("route-v4", "10.77.99.0/24", "protected IPv4 route")
	routeV6 := flag.String("route-v6", "fd77:99::/64", "protected IPv6 route")
	dnsServer := flag.String("dns", "10.77.200.1", "tunnel DNS server")
	flag.Parse()

	la := adapter.NewLinux(nil)
	cfg := map[string]string{
		"iface":         *iface,
		"endpoint_ip":   *endpointIP,
		"endpoint_port": fmt.Sprintf("%d", *endpointPort),
		"addr_v4":       *addrV4,
		"addr_v6":       *addrV6,
		"route_v4":      *routeV4,
		"route_v6":      *routeV6,
		"dns_server":    *dnsServer,
		"require_guard": "true",
	}

	switch *action {
	case "caps":
		out, _ := json.MarshalIndent(la.DetectCapabilities(), "", "  ")
		fmt.Println(string(out))
	case "connect":
		priv, err := os.ReadFile(*keyFile)
		if err != nil {
			fatal(err)
		}
		pub, err := os.ReadFile(*peerPubFile)
		if err != nil {
			fatal(err)
		}
		cfg["wgconf"] = fmt.Sprintf(
			"[Interface]\nPrivateKey = %s\nFwMark = 51820\n\n[Peer]\nPublicKey = %s\nEndpoint = %s:%d\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 15\n",
			trim(priv), trim(pub), *endpointIP, *endpointPort,
		)
		if err := la.Prepare(cfg); err != nil {
			fatal(err)
		}
		if err := la.Guard(cfg); err != nil {
			fatal(err)
		}
		if err := la.Activate(cfg); err != nil {
			fatal(err)
		}
		fmt.Println("linux-agent: connected")
	case "verify":
		res, err := la.Verify(cfg)
		out, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(out))
		if err != nil {
			fatal(err)
		}
	case "restore":
		if err := la.RemoveOwnedResources(); err != nil {
			fatal(err)
		}
		fmt.Println("linux-agent: restored")
	default:
		fatal(fmt.Errorf("unknown action %q", *action))
	}
}

func trim(b []byte) string {
	s := string(b)
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "ERR:", err)
	os.Exit(1)
}
