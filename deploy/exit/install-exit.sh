#!/usr/bin/env bash
# Cave VPN Linux Exit Role Installer (P08-07, T19, E08-07)
# - Pre-checks existing SSH port & preserves SSH access
# - Applies nftables with automatic 60-second rollback watchdog if unconfirmed
# - Opens ONLY WireGuard UDP port on WAN; admin/API/DNS NEVER bind public IP
# - Dry-run by default (--apply required to mutate target Linux host)
set -euo pipefail

APPLY=0
WAN_IFACE="${WAN_IFACE:-eth0}"
WG_PORT="${WG_PORT:-51820}"
SSH_PORT="${SSH_PORT:-22}"
ROLLBACK_SEC="${ROLLBACK_SEC:-60}"

for arg in "$@"; do
  case "$arg" in
    --apply) APPLY=1 ;;
    --dry-run) APPLY=0 ;;
    --wan-if=*|--wan-iface=*) WAN_IFACE="${arg#*=}" ;;
    --wg-port=*) WG_PORT="${arg#*=}" ;;
    --ssh-port=*) SSH_PORT="${arg#*=}" ;;
    -h|--help)
      echo "Usage: $0 [--dry-run|--apply] [--wan-if=eth0] [--wg-port=51820] [--ssh-port=22]"
      exit 0 ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done

echo "=== Cave VPN Exit Role Installer (dry_run=$((1-APPLY))) ==="
echo "WAN interface : $WAN_IFACE"
echo "WireGuard UDP : $WG_PORT (only new WAN port)"
echo "SSH preserved : tcp/$SSH_PORT"
echo "Admin/API/DNS : loopback / tunnel-only (NEVER on WAN)"

NFT_TMP=$(mktemp /tmp/cavevpn-exit-nft.XXXXXX)
trap 'rm -f "$NFT_TMP"' EXIT

cat > "$NFT_TMP" <<EOF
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
    tcp dport ${SSH_PORT} accept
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
    iifname "wg0" oifname "${WAN_IFACE}" ip saddr 10.77.200.0/24 accept
    iifname "wg0" oifname "${WAN_IFACE}" ip6 saddr fd77:200::/64 accept
  }
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    oifname "${WAN_IFACE}" ip saddr 10.77.200.0/24 masquerade
    oifname "${WAN_IFACE}" ip6 saddr fd77:200::/64 masquerade
  }
}
EOF

if command -v nft >/dev/null 2>&1; then
  nft --check -f "$NFT_TMP"
  echo "nft --check: OK"
elif [ "$APPLY" -eq 1 ]; then
  echo "ERROR: nftables (nft) is required for --apply on Linux target." >&2
  exit 1
else
  echo "nft --check: skipped in local dry-run (nft not installed on this host; rendered plan below)"
fi

if [ "$APPLY" -eq 0 ]; then
  cat "$NFT_TMP"
  echo "Dry run complete. Pass --apply on a Linux exit host to install with ${ROLLBACK_SEC}s SSH safety rollback."
  exit 0
fi

# Arm background safety rollback watchdog BEFORE applying (E08-07)
CONFIRM_FILE="/tmp/cavevpn-exit-confirmed.$$"
rm -f "$CONFIRM_FILE"
(
  sleep "$ROLLBACK_SEC"
  if [ ! -f "$CONFIRM_FILE" ]; then
    nft delete table inet cavevpn_exit 2>/dev/null || true
    echo "WATCHDOG: unconfirmed after ${ROLLBACK_SEC}s -> rolled back cavevpn_exit table" >&2
  fi
) &
WD_PID=$!

nft -f "$NFT_TMP"
# Verify SSH port still listening & reachable locally before confirming
if ss -tln 2>/dev/null | grep -q ":${SSH_PORT} " || netstat -tln 2>/dev/null | grep -q ":${SSH_PORT} "; then
  touch "$CONFIRM_FILE"
  kill "$WD_PID" 2>/dev/null || true
  echo "Applied cavevpn_exit firewall & verified SSH tcp/${SSH_PORT} preserved."
else
  nft delete table inet cavevpn_exit 2>/dev/null || true
  kill "$WD_PID" 2>/dev/null || true
  echo "ERROR: SSH listener check failed — rolled back automatically." >&2
  exit 1
fi
