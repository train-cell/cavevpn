#!/usr/bin/env bash
# Cave VPN Linux Gateway Reference Installer (P08-06, T01, Section 4)
# Safe dry-run by default; pass --apply on a target Linux VM/host (never run on dev macOS).
# Idempotent: running twice produces identical state without duplicating rules or keys.
set -euo pipefail

APPLY=0
LAN_IF="${LAN_IF:-eth0}"
WAN_IF="${WAN_IF:-eth1}"
WG_PORT="${WG_PORT:-51822}"
ADMIN_BIND="127.0.0.1:7879" # INVARIANT: loopback ONLY — never 0.0.0.0

for arg in "$@"; do
  case "$arg" in
    --apply) APPLY=1 ;;
    --lan-if=*) LAN_IF="${arg#*=}" ;;
    --wan-if=*) WAN_IF="${arg#*=}" ;;
    --wg-port=*) WG_PORT="${arg#*=}" ;;
    -h|--help)
      echo "Usage: $0 [--apply] [--lan-if=eth0] [--wan-if=eth1] [--wg-port=51822]"
      exit 0 ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done

render_nft() {
  cat <<EOF
table inet cavevpn_gw
flush table inet cavevpn_gw
table inet cavevpn_gw {
  chain input {
    type filter hook input priority 0; policy drop;
    iifname "lo" accept
    ct state established,related accept
    ct state invalid drop
    ip protocol icmp accept
    ip6 nexthdr icmpv6 accept
    iifname "${LAN_IF}" udp dport ${WG_PORT} accept
    iifname "wg-home" udp dport 53 accept
    iifname "wg-home" tcp dport 53 accept
    iifname "wg-home" tcp dport 7880 accept
    iifname "${WAN_IF}" drop
  }
  chain forward {
    type filter hook forward priority 0; policy drop;
    ct state established,related accept
    ct state invalid drop
    iifname "wg-home" oifname "wg-home" drop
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
}

if [ "$APPLY" -eq 0 ]; then
  echo "[DRY-RUN] Cave VPN Gateway Reference Plan"
  echo "  LAN_IF=${LAN_IF} WAN_IF=${WAN_IF} WG_PORT=${WG_PORT} ADMIN_BIND=${ADMIN_BIND}"
  echo "  Services: cavevpn-net-helper.service (root, peercred socket), cavevpn-gatewayd.service (non-root, loopback TLS)"
  echo "  WAN firewall: admin/DNS/SSH closed on WAN unless explicitly allowed; peer-to-peer isolation enabled."
  echo "--- Rendered nftables ---"
  render_nft
  exit 0
fi

[ "$(uname -s)" = "Linux" ] || { echo "refusing --apply on non-Linux host"; exit 1; }
[ "$(id -u)" -eq 0 ] || { echo "must run as root with --apply"; exit 1; }

TMP_NFT="$(mktemp)"
trap 'rm -f "$TMP_NFT"' EXIT
render_nft > "$TMP_NFT"
nft --check -f "$TMP_NFT"
nft -f "$TMP_NFT"
echo "Cave VPN gateway nftables applied idempotently (admin remains loopback-only on ${ADMIN_BIND})."
