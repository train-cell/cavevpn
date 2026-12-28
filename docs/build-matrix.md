# Build Matrix · Πλατφόρμες, SDK, άδειες, αρχιτεκτονικές και υπογραφές (P00-04)

Τελευταία επαλήθευση: 2026-12-28.

## 1. Πίνακας υποστήριξης ανά OS (χωριστά Buildable / Installable / Runtime-verified)

| Στόχος | Υποστηριζόμενες εκδόσεις OS | SDK / Εργαλεία | Buildable εδώ | Installable | Runtime-verified | Απαιτήσεις Signing / Περιορισμοί |
|---|---|---|---|---|---|---|
| `macos-arm64` | macOS 14+ (δοκιμή build σε macOS 26.6 arm64) | Rust 1.100.1, Tauri 2, Go 1.27.2, Node 26.14, Apple CLT | **Ναι** (τοπικό binary + `.app` bundle + daemon) | **Ναι** (τοπικό unsigned bundle) | **Μερικό** (UI + core + contracts + simulation επαληθευμένα εδώ· πραγματικό `utun`+PF daemon **μη εκτελεσμένο στον host** λόγω κανόνα απομόνωσης & D-02) | D-02 «εκκρεμεί»: χωρίς Developer ID / notarization ⇒ καμία δημόσια διανομή Mac· διαδρομή `daemon+PF` (ADR-0002), NE ανοικτή |
| `macos-x64` | macOS 14+ Intel | Xcode / Apple x86_64 target | **Όχι** (χωρίς x64 runner) | **Όχι** | **Όχι** | Εκτός τοπικής επαλήθευσης (απαιτεί x64 Mac runner + D-02) |
| `windows-x64` | Windows 11 x64 (23H2 / 24H2) | Go 1.27.2 (`GOOS=windows GOARCH=amd64`), Rust MSVC + WiX/NSIS (σε Windows runner) | **Μερικό** (Go agent/tools cross-compile ναι· Tauri/WFP MSVC installer απαιτεί Windows x64 runner) | **Όχι** (απαιτεί Windows 11 x64) | **Όχι** (`implemented_unverified`) | D-04 «εκκρεμεί»: απαιτείται πραγματικό Windows 11 x64 για WFP, UAC, fast user switch, sleep/wake· Windows ARM64 VM δεν κλείνει x64· Authenticode EV/OV signing για παραγωγή |
| `linux-x64` | Ubuntu 24.04 LTS, Fedora 41/42 (`x86_64`) | Go 1.27.2 (`GOOS=linux GOARCH=amd64`), dpkg/rpm tools, Tauri 2 WebKitGTK (σε x64 Linux) | **Ναι** (Go binaries + `.deb`/`.rpm` + gateway/exit packages) | **Ναι** (σε απομονωμένο Linux container/VM) | **Μερικό** (Docker/OrbStack lab επαληθεύει kernel WireGuard, nftables, Unbound, IPv4/IPv6· desktop host NetworkManager/systemd-resolved x86_64 `implemented_unverified` λόγω D-04) | GPG signing για DEB/RPM repositories (D-05 εκκρεμεί) |
| `linux-arm64` | Ubuntu 24.04 LTS, Fedora 41/42 (`aarch64`) | Go 1.27.2 (`GOOS=linux GOARCH=arm64`), OrbStack Linux 7.2.9 kernel | **Ναι** (binaries + `.deb`/`.rpm` + gateway/exit) | **Ναι** (στο απομονωμένο εργαστήριο) | **Ναι στο εργαστήριο** (kernel WireGuard, nftables, Unbound RPZ/DoT/DNSSEC, IPv4/IPv6, DHCP T20) | Δεν κλείνει desktop GUI host test (μόνο lab networking & gateway/exit) |

> **Κανόνας Windows ARM64 (Ενότητα 2.1)**: Windows 11 ARM64 VM σε Apple Silicon επιτρέπεται μόνο για ανάπτυξη· **δεν κλείνει καμία δοκιμή `windows-x64`**.
> **Κανόνας κινητών**: Android και iOS βρίσκονται αποκλειστικά στο `ROADMAP.md` (εκτός πρώτης έκδοσης).

## 2. Κλειδωμένες εκδόσεις & άδειες βασικών SDK

| Εργαλείο / Βιβλιοθήκη | Κλειδωμένη έκδοση | Άδεια | Σημείωση |
|---|---|---|---|
| Rust toolchain | 1.100.1 | MIT / Apache-2.0 | `Cargo.lock` δεσμεύει όλα τα crate hashes |
| Tauri 2 | `2.x` (κλειδωμένο σε `Cargo.lock` & `pnpm-lock.yaml`) | MIT / Apache-2.0 | Capabilities per window, χωρίς shell/fs wildcards |
| React / TypeScript / Vite | React 19, TS 5.x strict, Vite 6 (`pnpm-lock.yaml`) | MIT | Zero remote fonts/CDNs |
| Three.js | `0.17x` (`pnpm-lock.yaml`) | MIT | Local `SphereGeometry` + τοπικά Natural Earth assets |
| Go toolchain | 1.27.2 | BSD-3-Clause | `go.sum` δεσμεύει όλα τα module hashes |
| SQLite (Go `modernc.org/sqlite`, Rust `rusqlite` bundled) | Κλειδωμένα σε `go.sum` / `Cargo.lock` | BSD-3-Clause / MIT / Public Domain | WAL + Foreign Keys ON |
| WireGuard (`wireguard-go` / Linux kernel / `wireguard-nt`) | Kernel ≥5.6 / `wireguard-go` v0.0.20230710 | GPL-2.0 (kernel) / MIT (`wireguard-go`) / GPL-2.0 (`wireguard-nt` DLL) | Ξεχωριστός έλεγχος συμβατότητας σε `THIRD_PARTY_NOTICES.md` |
| Unbound | 1.20+ (system / bundled sidecar) | BSD-3-Clause | RPZ + DNSSEC + DoT |

## 3. Κανόνας ανεξαρτησίας πλατφορμών (RUN-01.4)

Κάθε πολυπλατφορμική εργασία στο `.project/tasks.json` διατηρεί ξεχωριστό πεδίο `platforms` (`windows-x64`, `macos-arm64`, `macos-x64`, `linux-x64`, `linux-arm64`, `lab`). Ένα επιτυχές build ή lab run σε Linux **δεν** κλείνει ποτέ το αντίστοιχο test σε Windows ή macOS.
