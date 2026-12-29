# Quick Start & Third-Party Verification Guide (English)

This guide covers all 8 user workflows from Section 9 and provides a reproducible verification checklist for independent reviewers.

## 1. Local DNS Filters Only (Zero VPN Exit Required)
1. Launch the desktop app (`apps/desktop` or local package `dist/cavevpn-macos-arm64-desktop-unsigned.tar.gz`).
2. Complete the 4-step **Onboarding** wizard (`reports/screenshots/desktop-1440x900-onboarding.png`).
3. In **Filters** (`reports/screenshots/desktop-1440x900-filters.png`), explicitly select a DNS-over-TLS upstream (`Quad9`, `Mullvad`, or `Cloudflare`). No DNS changes occur until selected.
4. Small starter lists for `ads` and `trackers` work offline. The bundled `phishing` and `malware` files are placeholders, so download a real list for those categories. Use **Why Blocked?** to inspect any domain locally with zero network queries.
5. Status clearly displays `Local filters only (no VPN)` — your home IP remains visible.

More about providers, lists, limits and other DNS programs: [DNS and local filters](dns.md).

## 2. Import an Existing WireGuard `.conf`
1. On **Connect** (`reports/screenshots/desktop-1440x900-dark-en.png`), click **+ Add Exit**.
2. Paste or load a standard WireGuard `.conf`. Forbidden shell hooks (`PreUp`, `PostUp`, `PreDown`, `PostDown`, `SaveConfig`) are rejected (`E04-02`).
3. Search or pick the location on the offline 3D globe (pressing **Enter** previews only; it never initiates a connection), then click **Connect**.
4. Open **Details** to inspect local proof badges (`Tunnel`, `DNS`, `IPv6`, `Kill Switch`) and optionally trigger opt-in external exit verification.

## 3. Deploy a Self-Hosted Exit Server (Linux VPS)
```bash
sha256sum -c SHA256SUMS.txt --ignore-missing
sh usr/share/cavevpn/deploy/exit/install-exit.sh --wan-if=eth0 --wg-port=51820          # Dry-run
sudo sh usr/share/cavevpn/deploy/exit/install-exit.sh --apply --wan-if=eth0 --wg-port=51820
```
The firewall preserves existing SSH access, enforces a 60-second auto-rollback safety timer, and drops WAN DNS queries (`T19`).

## 4. Deploy the Home Linux Gateway (VM or Physical Host)
```bash
sh usr/share/cavevpn/deploy/linux/install-gateway.sh --lan-if=eth0 --wan-if=eth1        # Dry-run
sudo sh usr/share/cavevpn/deploy/linux/install-gateway.sh --apply --lan-if=eth0 --wan-if=eth1
sudo CAVEVPN_STATE_DIR=/var/lib/cavevpn cavectl setup
```
Access the Admin UI (`reports/screenshots/admin-web-1280x800.png`) exclusively over loopback or SSH tunnel (`ssh -L 7879:127.0.0.1:7879 admin@gateway-lan`, then open `http://localhost:7879`). Every policy change requires confirmation within 60 seconds or rolls back automatically.

## 5. Combined Protection (`GATEWAY_EXIT`)
Select **Combined Protection** in the connection dock. Enforces strict fail-closed kill switch (`block`), active DNS filters, `lanAccess=false`, and zero app exclusions. If the exit tunnel drops, all protected traffic halts cleanly without WAN fallback (`T05`).

## 6. Movie Preset & Home Device Groups (TV / Casting)
- **Movie** locks the active exit and suspends non-essential probes. If a streaming service rejects the VPN IP, Cave VPN explains clearly without auto-switching country, DNS, or security policy (`E11-04`).
- TVs enrolled as `dns-only` display honest DNS-only coverage. Casting allows only a single RFC1918 `/32` host per enrolled device, never a global LAN exemption (`E11-05`).

## 7. Disconnect, Pause & Recovery
- Clicking **Disconnect** returns cleanly to `VPN off` and removes Cave VPN guard rules.
- Pause is strictly forbidden in lockdown mode and automatically cancels on wake after suspend (`E11-01`).
- When the app does not open or the network stays closed, `sudo cavevpn doctor` says what is in place and `sudo cavevpn recover` undoes it. On Windows, use `& "$env:ProgramFiles\Cave VPN\cavevpn.exe"` instead of `sudo cavevpn`, in a terminal with administrator rights. Both work without the app, without the service and without the Internet. [Details](../ipc.md#when-nobody-answers)

## 8. Clean Idempotent Uninstall
```bash
sudo CAVEVPN_CONFIRM_ACTIVE=1 cavevpn-uninstall.sh /var/lib/cavevpn
```
Running uninstall without confirmation while a connection is active warns and aborts (`E13-03`). Running uninstall twice is safe and leaves unrelated WireGuard interfaces and system DNS intact (`E13-04`).

---

## Independent Third-Party Verification Guide
Reviewers can reproduce every local & isolated-lab verification check without modifying host networking:
```bash
python3 tools/task.py doctor
python3 tools/task.py test
python3 tools/task.py test-ui
python3 tools/task.py lab-up && python3 tools/task.py lab-test && python3 tools/task.py lab-down
python3 tools/secret_scan.py --packages dist
sh scripts/lifecycle_test.sh
python3 tools/task.py verify
```
Inspect `reports/verification.md`, `reports/lab-report.json`, `reports/perf-report.md`, `reports/ui-report.json`, `reports/sbom.cdx.json`, and `dist/SHA256SUMS.txt`.
