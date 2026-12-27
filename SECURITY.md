# Security Policy

## Scope & Security Model
Cave VPN is a local-first, self-hosted WireGuard & DNS filtering suite. Its architecture and threat model (`T-01`..`T-10`) are documented in [docs/adr/0001-architecture.md](docs/adr/0001-architecture.md).

Cave VPN has no release yet. These are the security rules every change must keep. The README says which platforms have been verified.
1. **Fail-Closed Strict Protection**: Denied egress by default before tunnel bring-up; IPv4, IPv6, and DNS leak prevention on drop (`T05`), TunnelVision (`/25` hostile route) defense (`T20`), and TunnelCrack (public CIDR LAN allow) rejection (`E09-08`).
2. **Loopback-Only Administration**: `gatewayd` refuses non-loopback bind addresses (`127.0.0.1` / `::1` only), uses per-install self-signed TLS with strict SHA-256 fingerprint pinning (no OS CA root installation, no bypass on identity change `E08-08`), Argon2id passwords, HttpOnly/SameSite=Strict cookies, and CSRF tokens.
3. **Strict Privilege Separation**: `gatewayd` runs unprivileged; `net-helper` verifies OS peer credentials (`SO_PEERCRED` / `LOCAL_PEERCRED`), enforces a closed command allowlist, and invokes OS tools via argument arrays without a shell.
4. **Zero Shell Hooks in Imported Configs**: `PreUp`, `PostUp`, `PreDown`, `PostDown`, and `SaveConfig` are unconditionally rejected (`E04-02`).
5. **Zero Unsolicited Telemetry**: Offline Natural Earth maps, bundled local Inter fonts, RAM-only session telemetry, opt-in 32 MiB history with privacy allowlist canary tests (`T10` / `E10-05`), and strictly opt-in external exit verification (`E12-06`).

## Non-Goals
- Cave VPN is NOT a censorship-circumvention/obfuscation tool, Tor/anonymity mixnet, or commercial exit provider.
- Do not use Cave VPN against third-party networks or endpoints you do not own or hold explicit authorization to operate.

## Reporting a Vulnerability
Please do **not** open public GitHub issues for unpatched security vulnerabilities.
- Report privately through GitHub Security Advisories ("Report a vulnerability" in the Security tab). Include a minimal reproduction, the affected component and version, and the impact.
- Do not include real private keys, live IPs, or personal user data in reports.
- Every confirmed security fix receives a permanent regression test prior to release.
