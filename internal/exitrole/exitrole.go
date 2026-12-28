// Package exitrole implements the self-hosted Linux `exit` server role (P08-07,
// T19, E08-07): generates verified nftables rules opening ONLY the WireGuard
// UDP port + preserving existing SSH, blocks admin/API/DNS on WAN (IPv4 &
// IPv6), configures dual-stack NAT + tunnel-only Unbound resolver, and outputs
// a desktop import pack WITHOUT any client private key plus expected egress IP.
package exitrole

import (
	"fmt"
	"net"
	"strings"
)

type Spec struct {
	WANIface   string
	WGPort     int
	SSHPort    int
	PublicIPv4 string
	PublicIPv6 string
	ExitPubKey string
	DryRun     bool
}

type DesktopImport struct {
	SchemaVersion    int      `json:"schemaVersion"`
	Role             string   `json:"role"`
	Endpoint         string   `json:"endpoint"`
	ExitPublicKey    string   `json:"exitPublicKey"`
	TunnelDNS        []string `json:"tunnelDns"`
	AllowedIPs       []string `json:"allowedIps"`
	ExpectedEgressV4 string   `json:"expectedEgressV4,omitempty"`
	ExpectedEgressV6 string   `json:"expectedEgressV6,omitempty"`
	ContainsPrivKey  bool     `json:"containsPrivateKey"`
	TrustNotice      string   `json:"trustNotice"`
}

type Plan struct {
	DryRun          bool          `json:"dryRun"`
	OpenWANPorts    []string      `json:"openWanPorts"`
	SSHPreserved    int           `json:"sshPortPreserved"`
	RollbackSeconds int           `json:"autoRollbackSeconds"`
	NftablesScript  string        `json:"nftablesScript"`
	UnboundConfig   string        `json:"unboundConfig"`
	DesktopImport   DesktopImport `json:"desktopImport"`
}

func BuildPlan(s Spec) (Plan, error) {
	if s.WANIface == "" || strings.ContainsAny(s.WANIface, " \t\n;\"'") {
		return Plan{}, fmt.Errorf("invalid WAN interface %q", s.WANIface)
	}
	if s.WGPort < 1 || s.WGPort > 65535 {
		return Plan{}, fmt.Errorf("invalid WireGuard port %d", s.WGPort)
	}
	if s.SSHPort < 1 || s.SSHPort > 65535 {
		s.SSHPort = 22
	}
	if s.PublicIPv4 != "" && net.ParseIP(s.PublicIPv4) == nil {
		return Plan{}, fmt.Errorf("invalid PublicIPv4 %q", s.PublicIPv4)
	}
	if s.PublicIPv6 != "" && net.ParseIP(s.PublicIPv6) == nil {
		return Plan{}, fmt.Errorf("invalid PublicIPv6 %q", s.PublicIPv6)
	}

	nft := fmt.Sprintf(`table inet cavevpn_exit
flush table inet cavevpn_exit
table inet cavevpn_exit {
  counter wan_drops {}
  counter p2p_drops {}

  chain input {
    type filter hook input priority 0; policy drop;
    iifname "lo" accept
    ct state established,related accept
    ct state invalid drop
    ip protocol icmp accept
    ip6 nexthdr icmpv6 accept
    tcp dport %d accept
    udp dport %d accept
    iifname "wg0" udp dport 53 accept
    iifname "wg0" tcp dport 53 accept
    counter name wan_drops drop
  }

  chain forward {
    type filter hook forward priority 0; policy drop;
    ct state established,related accept
    ct state invalid drop
    iifname "wg0" oifname "wg0" counter name p2p_drops drop
    iifname "wg0" oifname "%s" ip saddr 10.77.200.0/24 accept
    iifname "wg0" oifname "%s" ip6 saddr fd77:200::/64 accept
  }

  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "%s" ip saddr 10.77.200.0/24 masquerade
    oifname "%s" ip6 saddr fd77:200::/64 masquerade
  }
}
`, s.SSHPort, s.WGPort, s.WANIface, s.WANIface, s.WANIface, s.WANIface)

	unbound := `server:
  interface: 10.77.200.1
  interface: fd77:200::1
  port: 53
  do-ip4: yes
  do-ip6: yes
  access-control: 10.77.200.0/24 allow
  access-control: fd77:200::/64 allow
  access-control: 0.0.0.0/0 refuse
  access-control: ::/0 refuse
  log-queries: no
  log-replies: no
  module-config: "respip validator iterator"
  val-permissive-mode: no
`

	endpoint := fmt.Sprintf("%s:%d", s.PublicIPv4, s.WGPort)
	if s.PublicIPv4 == "" && s.PublicIPv6 != "" {
		endpoint = fmt.Sprintf("[%s]:%d", s.PublicIPv6, s.WGPort)
	}
	return Plan{
		DryRun:          s.DryRun,
		OpenWANPorts:    []string{fmt.Sprintf("udp/%d (WireGuard)", s.WGPort), fmt.Sprintf("tcp/%d (existing SSH preserved)", s.SSHPort)},
		SSHPreserved:    s.SSHPort,
		RollbackSeconds: 60,
		NftablesScript:  nft,
		UnboundConfig:   unbound,
		DesktopImport: DesktopImport{
			SchemaVersion:    1,
			Role:             "exit",
			Endpoint:         endpoint,
			ExitPublicKey:    s.ExitPubKey,
			TunnelDNS:        []string{"10.77.200.1", "fd77:200::1"},
			AllowedIPs:       []string{"0.0.0.0/0", "::/0"},
			ExpectedEgressV4: s.PublicIPv4,
			ExpectedEgressV6: s.PublicIPv6,
			ContainsPrivKey:  false,
			TrustNotice:      "Ο πάροχος του server εξόδου βλέπει την κίνηση που βγαίνει από αυτόν και η IP του συνδέεται με τον λογαριασμό σου.",
		},
	}, nil
}
