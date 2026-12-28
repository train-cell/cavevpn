#!/usr/bin/env bash
set -euo pipefail
mkdir -p /lab/shared

# Generate gateway ephemeral WG keypair
if [ ! -f /etc/wireguard-gateway.key ]; then
  wg genkey > /etc/wireguard-gateway.key
  chmod 600 /etc/wireguard-gateway.key
  wg pubkey < /etc/wireguard-gateway.key > /lab/shared/gateway.pub
fi

for f in /lab/shared/verifier.ready /lab/shared/isp.ready /lab/shared/client1.pub /lab/shared/client2.pub /lab/shared/exit1.pub; do
  i=0; while [ ! -f "$f" ] && [ $i -lt 60 ]; do sleep 0.5; i=$((i+1)); done
done

LAN_IF=$(ip -o -4 addr show | awk '$4 ~ "^10\\.77\\.10\\.2/" {print $2; exit}')
WAN_IF=$(ip -o -4 addr show | awk '$4 ~ "^10\\.77\\.20\\.2/" {print $2; exit}')

# Route simulated Internet via ISP on lab_wan
ip route replace 10.77.99.0/24 via 10.77.20.254 dev "$WAN_IF"
ip -6 route replace fd77:99::/64 via fd77:20::254 dev "$WAN_IF"

# Home WireGuard interface (wg-home) for LAN clients
ip link del wg-home 2>/dev/null || true
ip link add wg-home type wireguard
cat > /tmp/wg-home.conf <<EOF
[Interface]
PrivateKey = $(cat /etc/wireguard-gateway.key)
ListenPort = 51822

[Peer]
PublicKey = $(cat /lab/shared/client1.pub)
AllowedIPs = 10.77.100.2/32, fd77:100::2/128

[Peer]
PublicKey = $(cat /lab/shared/client2.pub)
AllowedIPs = 10.77.100.3/32, fd77:100::3/128
EOF
chmod 600 /tmp/wg-home.conf
wg setconf wg-home /tmp/wg-home.conf
rm -f /tmp/wg-home.conf
ip addr add 10.77.100.1/24 dev wg-home
ip addr add fd77:100::1/64 dev wg-home
ip link set wg-home mtu 1420 up

# Gateway nftables:
# - WAN -> admin/DNS/WG DROPPED (section 4)
# - LAN -> WG UDP 51822 allowed
# - Peer-to-peer DROPPED
# - HOME_GATEWAY NAT masquerade out WAN_IF
nft -f - <<EOF
table inet cavevpn_gw
flush table inet cavevpn_gw
table inet cavevpn_gw {
  counter wan_drops {}
  counter p2p_drops {}

  chain input {
    type filter hook input priority 0; policy drop;
    iifname "lo" accept
    ct state established,related accept
    ct state invalid drop
    ip protocol icmp accept
    ip6 nexthdr icmpv6 accept
    iifname "${LAN_IF}" udp dport 51822 accept
    iifname "wg-home" udp dport 53 accept
    iifname "wg-home" tcp dport 53 accept
    iifname "wg-home" tcp dport 7880 accept
    iifname "${WAN_IF}" counter name wan_drops drop
  }

  chain forward {
    type filter hook forward priority 0; policy drop;
    ct state established,related accept
    ct state invalid drop
    iifname "wg-home" oifname "wg-home" counter name p2p_drops drop
    iifname "wg-home" oifname "${WAN_IF}" ip saddr 10.77.100.0/24 accept
    iifname "wg-home" oifname "${WAN_IF}" ip6 saddr fd77:100::/64 accept
  }

  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "${WAN_IF}" ip saddr 10.77.100.0/24 masquerade
    oifname "${WAN_IF}" ip6 saddr fd77:100::/64 masquerade
  }
}
EOF

unbound-checkconf /lab/unbound-gateway.conf
unbound -d -c /lab/unbound-gateway.conf &

touch /lab/shared/gateway.ready
echo "gateway ready (wg-home :51822 on ${LAN_IF}, WAN ${WAN_IF}, Unbound RPZ on 10.77.100.1)"
wait
