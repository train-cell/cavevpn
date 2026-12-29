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

## 3. Your own exit server
```bash
sudo apt install ./cavevpn-gateway_*.deb
sudo cavectl exit init --device-key <publicKey> --dry-run     # shows every change
sudo cavectl exit init --device-key <publicKey>
sudo cavectl exit confirm                                     # from a new SSH connection
```
The app shows these commands with your key in them. Without the confirmation the server goes back by itself after five minutes. Step by step: [exit server](exit.md).

## 4. A gateway at home
```bash
sudo apt install ./cavevpn-gateway_*.deb
sudo cavectl setup --dry-run
sudo cavectl setup
sudo cavectl confirm
```
The admin panel answers on the gateway only. Open an SSH tunnel with `ssh -L 7879:localhost:7879 you@gateway` and go to `http://localhost:7879`. Step by step, also for a virtual machine: [home gateway](gateway.md).

## 5. Combined Protection (`GATEWAY_EXIT`)
Select **Combined Protection** in the connection dock. Enforces strict fail-closed kill switch (`block`), active DNS filters, `lanAccess=false`, and zero app exclusions. If the exit tunnel drops, all protected traffic halts cleanly without WAN fallback (`T05`).

## 6. Movie Preset & Home Device Groups (TV / Casting)
- **Movie** locks the active exit and suspends non-essential probes. If a streaming service rejects the VPN IP, Cave VPN explains clearly without auto-switching country, DNS, or security policy (`E11-04`).
- TVs enrolled as `dns-only` display honest DNS-only coverage. Casting allows only a single RFC1918 `/32` host per enrolled device, never a global LAN exemption (`E11-05`).

## 7. Disconnect, Pause & Recovery
- Clicking **Disconnect** returns cleanly to `VPN off` and removes Cave VPN guard rules.
- Pause is strictly forbidden in lockdown mode and automatically cancels on wake after suspend (`E11-01`).
- When the app does not open or the network stays closed, `sudo cavevpn doctor` says what is in place and `sudo cavevpn recover` undoes it. On Windows, use `& "$env:ProgramFiles\Cave VPN\cavevpn.exe"` instead of `sudo cavevpn`, in a terminal with administrator rights. Both work without the app, without the service and without the Internet. [Details](../ipc.md#when-nobody-answers)
- On a gateway or exit server, also without a network: `sudo cavectl doctor` says what is wrong, `sudo cavectl recover` gives a code for a new password.

## 8. Remove a gateway or exit server
```bash
sudo apt remove cavevpn-gateway    # keeps keys, devices and settings
sudo apt purge cavevpn-gateway     # leaves nothing of the project
```
Other firewall tables, other WireGuard interfaces and the DNS of the machine are not touched.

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
