# ADR-0003 · WireGuard on each operating system

Ελληνικά: [docs/el/adr/0003-wireguard-library.md](../el/adr/0003-wireguard-library.md)

Status: accepted. First version 2026-12-28, new implementation 2026-12-29.

## Decision

| System | Implementation | How we drive it | License |
|---|---|---|---|
| Linux | The kernel | netlink (`wgctrl`, `vishvananda/netlink`), or NetworkManager where it manages the connection | GPL-2.0 for the kernel, MIT and Apache-2.0 for the libraries |
| macOS | `wireguard-go` inside the service | A Go library, with a UDP socket of our own that is bound to the network card | MIT |
| Windows | `wireguard-nt` through `wireguard.dll` | The `driver` package of WireGuard for Windows | MIT for the package. The DLL is passed on unchanged, under the terms of WireGuard. |

We write no cryptography and do not change the protocol. The preshared key is used only when the profile has one.

## Why no external programs

On a Linux desktop the service does not use `wg`, `wg-quick`, `ip` or `nft`. With netlink the guard changes in one transaction, keys never pass through arguments, and an error is a number instead of text. On a gateway or an exit server, `net-helper` starts `/usr/sbin/nft` to load its firewall rules. It writes them itself and passes them through standard input.

On macOS `route`, `ifconfig`, `pfctl` and `scutil` are the supported way. The service calls them by their full path, and no secret is ever an argument.

## What we learned in the lab

- **WireGuard keeps packets.** As long as the exit server does not answer, the packets of applications wait inside the tunnel and leave with the first answer. With the hold until the check is done, they would pass without permission. So the adapter empties this queue.
- **The kernel keeps packets.** A packet that waits for the hardware address of the router has already passed the guard. The adapter empties this queue too.
- **NetworkManager** keeps the private key in `/run/NetworkManager`, readable for the administrator only and in memory only, until the VPN disconnects.
- **The reverse path check** drops the first answer of the exit server when the tunnel has no route yet. So where the network card checks reverse paths, the adapter sets `src_valid_mark` while the VPN is on, and afterwards puts the old value back.

## Loading the DLL on Windows

`wireguard.dll` is loaded only from the folder of the service, and only with a valid signature of WireGuard LLC. The file stays locked while it is checked and loaded. When it is missing, the tunnel shows as unavailable and names the missing requirement `signed-wireguard-driver`.

## Alternatives we rejected

- **WireGuardKit on macOS.** It needs the Network Extension, and so an Apple Developer account. See [ADR-0002](0002-macos-path.md).
- **`embeddable-dll-service` on Windows.** It makes a ready service, but its guard is gone when the service stops, and the profile with the private key stays in a file. See [ADR-0004](0004-windows-wfp.md).
- **`wireguard-go` on Linux too.** The kernel does it already. Where it is missing, the connection does not start and the app shows the reason.

## Sources

Read on 2026-12-29: <https://www.wireguard.com/embedding/>, <https://git.zx2c4.com/wireguard-go/about/>, <https://git.zx2c4.com/wireguard-nt/about/>

On Linux this choice has run in the lab, and on macOS on a hosted virtual Mac. Whether it works on a real Windows is still open.
