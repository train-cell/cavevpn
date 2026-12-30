# What is built, where, and with which tools

Ελληνικά: [docs/el/build-matrix.md](el/build-matrix.md)

Last check: 2026-12-30, on macOS 26.6 arm64 with OrbStack (Linux kernel 7.2.9).

A successful build does not mean that the program works on that system. What has really run is in [adapter-conformance.md](adapter-conformance.md).

## Targets

The table is about the desktop app and its service. What a gateway or an exit server needs is in [the guide for the gateway](en/gateway.md) and [the one for the exit](en/exit.md).

| Target | Versions | Built from here | Has run | What is still needed |
|---|---|---|---|---|
| Linux x86_64 | Ubuntu 22.04 and later, Debian 12 and later, Fedora 44 | Everything, under emulation. A hosted computer builds and tries it as well | The labs of the network, the service and the home gateway, and the packages on Ubuntu 24.04 and Fedora 44: installation, connection, update, way back, removal | A computer with a real screen, Wi-Fi and sleep |
| Linux arm64 | Ubuntu 22.04 and later, Debian 12 and later, Fedora 44 | Everything | The packages on Ubuntu 24.04 and Fedora 44, in the lab: installation, connection from the window, update, way back, removal | A computer with a real screen, Wi-Fi and sleep |
| macOS arm64 | 14 and later | Everything, without a signature | The installer, the service and its tunnel, on hosted virtual Macs with macOS 26 and macOS 15. macOS 14 has never been tried. [What has not been tried there](en/verify.md#what-these-checks-do-not-show) | A test Mac, an Apple Developer account for the signature |
| macOS x86_64 | 14 and later | Everything, without a signature | The installer, the service and its tunnel, on a hosted Mac with Intel | A test Mac with Intel, an Apple Developer account for the signature |
| Windows x64 | 11 | The Go programs. The window and its installer need Windows, and a hosted computer builds them. | The installer with the window, the guard and the tunnel, on a hosted Windows Server 2025. Nothing on Windows 11 | Windows 11 x64, a signing certificate, `wireguard.dll` |

A virtual machine with Windows ARM64 helps with development, but it proves nothing about x64. Android and iOS are not part of the first version.

To check the Go code for all targets:

```sh
for os in linux darwin windows; do GOOS=$os CGO_ENABLED=0 go vet ./...; done
```

## What the computer of the user needs

| System | Requirement | When it is missing |
|---|---|---|
| Linux | A kernel with WireGuard and nftables | The connection does not start and the app shows the reason |
| Linux | systemd-resolved, or a NetworkManager that manages the DNS | DNS shows as unavailable. Cave VPN never changes `/etc/resolv.conf`. |
| Linux | The account `cavevpn-dns` | No hold until the check is done, and no local filters |
| Linux | The service `cavevpn-guard`, enabled | No strict mode |
| macOS | The stock `/etc/pf.conf` | The connection does not start |
| macOS | The account `_cavevpndns`, which the installer creates | No hold until the check is done, and no local filters |
| Windows | The signed `wireguard.dll` next to the service | The connection does not start |
| Windows | No name resolution rules from the Group Policy | The connection does not start |

## Tools

The exact versions and hashes are in `go.sum`, `Cargo.lock` and `pnpm-lock.yaml`.

| Tool | Version | License |
|---|---|---|
| Go | 1.27.2 | BSD-3-Clause |
| Rust | 1.100.1 | MIT or Apache-2.0 |
| Node.js, pnpm | 26.14 (22 in CI), 12.14 | MIT |
| TypeScript, React, Vite, Three.js | 5.8, 19.3, 6.4, 0.172 | Apache-2.0 for TypeScript, MIT for the others |

Libraries of the adapters:

| Library | Used for | License |
|---|---|---|
| `golang.zx2c4.com/wireguard` and `wgctrl` | WireGuard on macOS, its settings on Linux | MIT |
| `golang.zx2c4.com/wireguard/windows` | The WireGuard driver and the network settings on Windows | MIT |
| `github.com/google/nftables` | The guard on Linux | Apache-2.0 |
| `github.com/vishvananda/netlink`, `github.com/mdlayher/netlink`, `genetlink` | Routes and events on Linux | Apache-2.0, MIT |
| `github.com/godbus/dbus` | systemd-resolved and NetworkManager | BSD-2-Clause |
| `github.com/tailscale/wf` | The guard on Windows | BSD-3-Clause |
| `github.com/Microsoft/go-winio` | The named pipe on Windows | MIT |
| `go4.org/netipx` | Sets of addresses | BSD-3-Clause |
