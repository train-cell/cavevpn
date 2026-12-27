#!/usr/bin/env bash
set -euo pipefail
mkdir -p /lab/shared

# Wait for verifier CA and ISP
for f in /lab/shared/verifier.ready /lab/shared/isp.ready; do
  i=0; while [ ! -f "$f" ] && [ $i -lt 60 ]; do sleep 0.5; i=$((i+1)); done
done

# Find interface names by IP
WAN_IF=$(ip -o -4 addr show | awk -v ip="$EXIT_WAN_V4" '$4 ~ "^"ip"/" {print $2; exit}')
INET_IF=$(ip -o -4 addr show | awk -v ip="$EXIT_INET_V4" '$4 ~ "^"ip"/" {print $2; exit}')

# Route client LAN via ISP on lab_wan so WireGuard handshake packets reach clients
ip route replace 10.77.10.0/24 via 10.77.20.254 dev "$WAN_IF"
ip -6 route replace fd77:10::/64 via fd77:20::254 dev "$WAN_IF"

# Generate ephemeral WireGuard keypair for this exit
if [ ! -f "/etc/wireguard-${EXIT_NAME}.key" ]; then
  wg genkey > "/etc/wireguard-${EXIT_NAME}.key"
  chmod 600 "/etc/wireguard-${EXIT_NAME}.key"
  wg pubkey < "/etc/wireguard-${EXIT_NAME}.key" > "/lab/shared/${EXIT_NAME}.pub"
fi

# Wait for client1, client2, and gateway public keys
for k in client1 client2 gateway; do
  i=0; while [ ! -f "/lab/shared/${k}.pub" ] && [ $i -lt 60 ]; do sleep 0.5; i=$((i+1)); done
done

# Create real kernel WireGuard interface
ip link del wg0 2>/dev/null || true
ip link add wg0 type wireguard
cat > /tmp/wg-exit.conf <<EOF
[Interface]
PrivateKey = $(cat "/etc/wireguard-${EXIT_NAME}.key")
ListenPort = ${WG_PORT}

[Peer]
PublicKey = $(cat /lab/shared/client1.pub)
AllowedIPs = ${CLIENT1_WG_V4}, ${CLIENT1_WG_V6}

[Peer]
PublicKey = $(cat /lab/shared/client2.pub)
AllowedIPs = ${CLIENT2_WG_V4}, ${CLIENT2_WG_V6}

[Peer]
PublicKey = $(cat /lab/shared/gateway.pub)
AllowedIPs = ${GW_WG_V4}, ${GW_WG_V6}, 10.77.100.0/24, fd77:100::/64
EOF
chmod 600 /tmp/wg-exit.conf
wg setconf wg0 /tmp/wg-exit.conf
rm -f /tmp/wg-exit.conf
ip addr add "${EXIT_WG_V4}" dev wg0
ip addr add "${EXIT_WG_V6}" dev wg0
ip link set wg0 mtu 1420 up

# Start sshd on port 22 (for T19 / E08-07 SSH preservation checks)
ssh-keygen -A >/dev/null 2>&1 || true
/usr/sbin/sshd || true

# Apply real exit-role nftables (T19):
# - WAN allows ONLY WireGuard UDP + existing SSH 22 + ICMP/NDP
# - DNS 53 accepted ONLY inside wg0
# - Peer-to-peer forwarding on wg0 DENIED (T08)
# - NAT masquerade ONLY for tunnel subnets going out INET_IF
nft -f - <<EOF
table inet cavevpn_exit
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
    tcp dport 22 accept
    udp dport ${WG_PORT} accept
    iifname "wg0" udp dport 53 accept
    iifname "wg0" tcp dport 53 accept
    counter name wan_drops drop
  }

  chain forward {
    type filter hook forward priority 0; policy drop;
    ct state established,related accept
    ct state invalid drop
    iifname "wg0" oifname "wg0" counter name p2p_drops drop
    iifname "wg0" oifname "${INET_IF}" ip saddr { ${EXIT_WG_V4_SUBNET}, 10.77.100.0/24 } accept
    iifname "wg0" oifname "${INET_IF}" ip6 saddr { ${EXIT_WG_V6_SUBNET}, fd77:100::/64 } accept
  }

  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "${INET_IF}" ip saddr { ${EXIT_WG_V4_SUBNET}, 10.77.100.0/24 } masquerade
    oifname "${INET_IF}" ip6 saddr { ${EXIT_WG_V6_SUBNET}, fd77:100::/64 } masquerade
  }
}
EOF

# Render and start Unbound listening ONLY on wg0 tunnel IPs
sed \
  -e "s|__WG_V4__|${EXIT_WG_V4_IP}|g" \
  -e "s|__WG_V6__|${EXIT_WG_V6_IP}|g" \
  -e "s|__WG_V4_SUBNET__|${EXIT_WG_V4_SUBNET}|g" \
  -e "s|__WG_V6_SUBNET__|${EXIT_WG_V6_SUBNET}|g" \
  /lab/unbound-exit.conf > /tmp/unbound-exit.conf
unbound-checkconf /tmp/unbound-exit.conf
unbound -d -c /tmp/unbound-exit.conf &

touch "/lab/shared/${EXIT_NAME}.ready"
echo "${EXIT_NAME} ready (WG :${WG_PORT}, NAT out ${INET_IF}, Unbound on ${EXIT_WG_V4_IP}/${EXIT_WG_V6_IP})"
wait
