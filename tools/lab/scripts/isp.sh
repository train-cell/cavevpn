#!/usr/bin/env bash
set -euo pipefail
mkdir -p /lab/shared

# ISP leak-observation table: counts ANY packets forwarded directly from client LAN
# (10.77.10.0/24, fd77:10::/64) to simulated Internet (10.77.99.0/24, fd77:99::/64).
nft -f - <<'EOF'
table inet isp_watch {
  counter client_direct_inet_v4 {}
  counter client_direct_inet_v6 {}
  counter client_wg_udp {}

  chain forward {
    type filter hook forward priority 0; policy accept;
    ip saddr 10.77.10.0/24 ip daddr 10.77.99.0/24 counter name client_direct_inet_v4
    ip6 saddr fd77:10::/64 ip6 daddr fd77:99::/64 counter name client_direct_inet_v6
    udp dport { 51820, 51821, 51822 } counter name client_wg_udp
  }
}
EOF

touch /lab/shared/isp.ready
echo "isp router ready (v4+v6 forwarding + leak counters)"
exec tail -f /dev/null
