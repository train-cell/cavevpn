#!/usr/bin/env bash
set -euo pipefail
mkdir -p /lab/shared

# Generate ephemeral client WireGuard keypair (private key NEVER goes into /lab/shared)
if [ ! -f "/etc/wireguard-${CLIENT_NAME}.key" ]; then
  wg genkey > "/etc/wireguard-${CLIENT_NAME}.key"
  chmod 600 "/etc/wireguard-${CLIENT_NAME}.key"
  wg pubkey < "/etc/wireguard-${CLIENT_NAME}.key" > "/lab/shared/${CLIENT_NAME}.pub"
fi

# Wait for ISP
i=0; while [ ! -f /lab/shared/isp.ready ] && [ $i -lt 60 ]; do sleep 0.5; i=$((i+1)); done

# Default / simulated-WAN routes via cvpn-isp (10.77.10.254 / fd77:10::254)
ip route replace 10.77.20.0/24 via 10.77.10.254
ip route replace 10.77.99.0/24 via 10.77.10.254
ip -6 route replace fd77:20::/64 via fd77:10::254
ip -6 route replace fd77:99::/64 via fd77:10::254

touch "/lab/shared/${CLIENT_NAME}.ready"
echo "${CLIENT_NAME} ready"
exec tail -f /dev/null
