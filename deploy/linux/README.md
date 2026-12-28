# Cave VPN Linux Gateway Deployment Guide (VM & Physical Host)

## Overview
This guide deploys the **Home Gateway** (`HOME_GATEWAY` + optional strict `GATEWAY_EXIT` network namespace) on a dedicated Linux machine or VM (Debian 12 / Ubuntu 24.04, `x86_64` or `arm64`).

## Security Invariants
- **Loopback-only Admin**: `gatewayd` binds exclusively to `127.0.0.1:7879` (refuses non-loopback addresses at startup). Access remotely ONLY via SSH local port-forwarding (`ssh -L 7879:127.0.0.1:7879 admin@gateway-lan`) or verified TLS pinning through the desktop admin window.
- **Privilege Separation**: `gatewayd` runs as unprivileged user `cavevpn`. Only `net-helper` holds `CAP_NET_ADMIN` and accepts an allowlisted command set over a root-checked Unix socket (`SO_PEERCRED`).
- **Peer-to-Peer Isolation**: `wg-home -> wg-home` forwarding is dropped by default in `nftables`.
- **No WAN Exposure**: DNS (`:53`), admin (`:7443`), and self-health (`:7880`) are dropped on the WAN interface.

## Prerequisites
- Linux kernel with `wireguard`, `nftables`, and `iproute2` (`ip netns`)
- `unbound` (for local DNS-over-TLS + RPZ category filtering)
- Compiled Cave VPN Linux bundle (`dist/cavevpn-linux-<arch>.tar.gz` or `.deb`)

## Installation (VM or Physical Host)
1. Verify package SHA-256 checksum against `SHA256SUMS.txt`.
2. Preview firewall and service layout (safe dry-run):
   ```bash
   sh deploy/linux/install-gateway.sh --lan-if=eth0 --wan-if=eth1 --wg-port=51822
   ```
3. Apply idempotently on the target Linux host:
   ```bash
   sudo sh deploy/linux/install-gateway.sh --apply --lan-if=eth0 --wan-if=eth1 --wg-port=51822
   ```
4. Initialize local gateway state & first admin OTP:
   ```bash
   sudo CAVEVPN_STATE_DIR=/var/lib/cavevpn cavectl setup
   ```
5. Enable systemd units:
   ```bash
   sudo systemctl enable --now cavevpn-net-helper cavevpn-gatewayd
   ```

## Local Console Recovery (Independent of Web UI)
If the admin panel is unreachable or a policy change locks out remote sessions, log into the VM/physical console directly:
```bash
sudo cavectl doctor
sudo cavectl recover
```
Every policy change automatically rolls back after 60 seconds if not confirmed.

## Clean Uninstall
```bash
sudo cavectl uninstall
```
Running uninstall a second time is safe and idempotent; unrelated WireGuard interfaces and system DNS settings are never touched.
