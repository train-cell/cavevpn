# ADR-0001 · Architecture, trust boundaries, data flows and threat model

Ελληνικά: [docs/el/adr/0001-architecture.md](../el/adr/0001-architecture.md)

Status: accepted. Date: 2026-12-28, updated 2026-12-29 so that it describes the code that exists.

## 1. The decision, and five trust boundaries

Cave VPN keeps five parts strictly apart. A part that fails or is broken into must not take the network guarantees away from the others, and must not reach their secrets.

| Boundary | Built with | Rights | May talk to |
|---|---|---|---|
| **Window (WebView, browser)** | React and strict TypeScript (`apps/desktop`, `apps/admin-web`), Three.js for the globe | None. Strict CSP, no shell, no sockets, no secrets | The shell of the desktop app, through typed messages. The panel of the gateway talks to `http://localhost` |
| **Desktop app** | Rust (`apps/desktop/src-tauri`, `crates/core`, Tauri 2) | An ordinary user. Holds no keys and no profiles. It remembers the place of the window, the language, the theme, whether it has shown its one-time hint, and the last known state, which it never shows as confirmed | The window, and the service through a Unix socket or a named pipe |
| **System service** | Go (`cmd/cavevpn-agent`, `internal/engine`, `internal/platform`) | Rights of the system. The only owner of the tunnel, routes, DNS, firewall, settings and keys. Answers only accounts that were allowed | The app (the service checks who is at the other end), the network of the system, the two DNS programs |
| **DNS on the desktop** | A relay (`internal/dns/relay`) and Unbound, as child processes | An account of its own without rights | Loopback only towards the computer, and DNS over TLS to the chosen provider |
| **Gateway and exit server** | Go (`cmd/gatewayd`, `cmd/net-helper`, `cmd/cavectl`) | `gatewayd`: an ordinary account. `net-helper`: network rights, a Unix socket that checks the other end, and a closed list of actions | Administration only on loopback. Inside the tunnel only what the devices need. Never an administration port towards the Internet |

### What Cave VPN is for

- Cave VPN is a tool for privacy and for the protection of a home network. It is **not** a platform for attacks, for hiding where tests come from, or for getting around the rules of others.
- Authorized penetration tests belong in a separate, isolated lab or virtual machine. That needs credentials of its own, an approved source address, a written scope, and no secret in common with the home VPN or its administration.
- No feature of the first version needs a central backend run by the authors, a cloud account, a subscription or telemetry.

## 2. Data flow diagram

```mermaid
flowchart LR
    subgraph Desktop["Computer"]
        UI["Window\n[no rights]"]
        Core["Desktop app\n[ordinary user, no keys]"]
        Agent["cavevpn-agent\n[tunnel, guard, routes, SQLite, journal]"]
        Sec["Keys, encrypted with\na key of the system"]
        LocalDNS["Relay and Unbound on loopback\n[filters, DNSSEC, DoT]"]
    end

    subgraph HomeGW["Optional home gateway (Linux)"]
        GWApi["gatewayd (administration on loopback)\n[Argon2id, CSRF, sessions]"]
        NetH["net-helper (Unix socket, SO_PEERCRED)\n[nftables, WireGuard, namespaces]"]
        GWDNS["Unbound with RPZ (tunnel address only)"]
        SelfH["/v1/self/health (tunnel address only)"]
    end

    subgraph ExitSrv["Your own exit server (role exit, VPS)"]
        ExitWG["WireGuard UDP (the only port Cave VPN opens to the Internet)"]
        ExitDNS["Unbound (tunnel address only)"]
        ExitNAT["nftables NAT, IPv4 and IPv6"]
    end

    UI -->|"Typed messages, no secrets"| Core
    Core -->|"Local channel, the caller is checked"| Agent
    Agent <--> Sec
    Agent -->|"DNS questions (loopback)"| LocalDNS
    Agent ==>|"Encrypted WireGuard UDP"| ExitWG
    Agent ==>|"Encrypted WireGuard UDP in the LAN"| HomeGW
    GWApi -->|"Unix socket, the caller is checked"| NetH
    HomeGW ==>|"Encrypted WireGuard (its own namespace)"| ExitWG
    ExitWG --> ExitDNS
    ExitWG --> ExitNAT
    ExitNAT -->|"Internet (with the address of the exit)"| Net["Internet, HTTPS address check (opt-in)"]
```

### Classes of data

1. **Plain operational data**: profiles, public details of exits, the atlas, preferences, a short record of administrative changes (at most 7 days), and totals of measurements. The history of measurements is opt-in, off by default, and has a database of its own, `history.db`.
2. **Secrets**: WireGuard private keys and preshared keys are never in SQLite, the DOM, logs, QR codes or backups.
   - On the desktop only the service keeps them. Each one is an encrypted file. The key that opens these files belongs to the operating system: a systemd credential on Linux, an item of the system keychain on macOS, DPAPI on Windows. The app sends the file of an import once and never sees the keys again.
   - On the gateway and on an exit server only `net-helper` keeps them, in files that only root can read. They are not encrypted, so a copy of the disk holds them. `gatewayd` stores the password of the administrator as an Argon2id hash, and session secrets and one-time codes as SHA-256 hashes. None of these is part of a backup.
3. **Encrypted network traffic**: WireGuard packets (Noise_IKpsk2, ChaCha20-Poly1305, Curve25519), and DNS over TLS to the provider (port 853, with a check of the certificate and its name).
4. **Forbidden data**: packets of users, SNI, logs of DNS questions, browsing history, hashes of visited domains, and metrics with a label that names a peer, an IP address, an SSID or a host.

## 3. Threat model

| # | Threat | Where | What stops or limits it | What remains |
|---|---|---|---|---|
| T-01 | A malicious local network sends special DHCP routes (**TunnelVision**, CVE-2024-3661) | The network card of the client | The guard decides by link and by sender (`nftables`, WFP, PF). Outside the tunnel it lets through only WireGuard's own UDP to the endpoint, DHCP, neighbor discovery, and what the person allowed. Routes around the tunnel are found and reported | Without strict mode the app shows "Limited protection" with the reason `BYPASS_ROUTE`. It never accepts such routes in silence. |
| T-02 | A fake LAN with public addresses (**TunnelCrack**) | Local network, LAN exceptions | LAN access is limited to private and link-local ranges (RFC 1918, ULA, `169.254.0.0/16`, `fe80::/10`). It counts only on the network where it was allowed, or on trusted networks, and stays closed on unknown ones | No public range becomes an exception by itself, not even one that the network announces as its own. |
| T-03 | A stolen computer, or a second user on the same computer | The client device | Keys are encrypted with a key of the operating system, and only the service reads them. The local channel has a list of allowed accounts and checks the other end. The gateway revokes a peer at once, and that survives a rollback and a restart | A fully compromised operating system, or physical access to an unlocked session, is outside the trust model. On a Mac, another account of the same computer can ask for the key of the store, but it cannot open the folder with the encrypted keys; whoever has an account there and a copy of that folder can read them. |
| T-04 | A compromised peer, or a key that is used twice | Home gateway, exit server | Each peer has its own `AllowedIPs`, `nftables` lets no peer reach another, both sides compare a fingerprint, and a pending enrollment ends after 5 minutes | A compromised active peer can do what its own policy allows until it is revoked. |
| T-05 | An exit that cannot be trusted | VPS, provider of the exit | The help in the app says what the provider of an exit sees. HTTPS stays necessary. An opt-in check over HTTPS compares the public address and reports `EXIT_MISMATCH` | The provider of the exit sees the traffic and addresses after the tunnel, and can connect the address with the account of the person. |
| T-06 | DNS, DNSSEC or DoT fails, or an app uses its own DoH | Resolver and apps | Unbound with DNSSEC and DoT (it checks the certificate and its name), no fallback to plain DNS, ports 53 and 853 to anybody else are blocked, no cache is shared between profiles | An app such as a browser can hide DoH inside HTTPS and so pass the DNS filter. The documents say so. There is no TLS interception. |
| T-07 | The tunnel drops, or the power fails in the middle of a policy change | Client and gateway | The safe order `GUARDED -> TUNNELING -> VERIFYING -> COMMITTING`, a durable journal, changes that go back after 60 seconds without a confirmation, `BLOCKED` only with a proof, and on the gateway a namespace for each exit that has no other way out | On macOS nothing loads the guard before the network, so strict mode is not offered there. On Linux and macOS, while a new connection is being checked, other programs that run as root can use it too. |
| T-08 | A malicious update, or a downgrade | Updater and filter lists | A separate Ed25519 signing key, no version older than one seen before, the previous valid list or package stays, and an update interrupts an active connection only when the person agrees | As long as the project has no signing key, updates inside the app stay off, and the app says so. |
| T-09 | Data leaks through logs, metrics, backups or crash dumps | Observability | A list of allowed fields and fixed labels, no log of DNS questions, no secrets in backups and exports, and a test that feeds made-up names into every input and looks for them in every output (`TestE10_05NothingPersonalCanEnter` in `internal/telemetry`) | Nobody promises that an SSD physically erases its blocks. |
| T-10 | Attacks on the administration API, CSRF, SSRF, command injection | `gatewayd` and `net-helper` | Loopback only, checks of `Host` and `Origin`, a CSRF secret, Argon2id, cookies with `HttpOnly`, `SameSite` and `Secure`, `If-Match` against two writers, no shell, and no rule or command accepted as text | Administration from another computer needs an SSH tunnel with a confirmed host key. |

## 4. Outside the trust model

- A fully compromised operating system or kernel, on the client or on the gateway.
- What the home ISP can observe: where the tunnel ends, when it is used, and how much traffic goes through it.
- Recognizing a person by website accounts, cookies, browser fingerprints or the GPS of apps.
- High-risk anonymity, or protection against a state.
