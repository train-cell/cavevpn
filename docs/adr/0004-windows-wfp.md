# ADR-0004 · The guard on Windows

Ελληνικά: [docs/el/adr/0004-windows-wfp.md](../el/adr/0004-windows-wfp.md)

Status: accepted. First version 2026-12-28, new implementation 2026-12-29.

## Decision

Only the Cave VPN service makes the guard, through the Windows Filtering Platform (WFP), with a provider and a sublayer of its own. These two are also the mark of ownership. A new process that knows nothing finds by them everything it has to remove.

## How it works

- **One transaction.** All filters change together, so no packet meets half a guard.
- **Three groups of filters.** The ones that count now stay after a crash of the service. In strict mode there are also the ones that count after a restart, and the ones that count before the filtering service of Windows starts.
- **Connections from outside.** Windows does not check the answers of the computer, so the decision is made when a connection arrives. Any connection that comes from the tunnel is blocked, in every profile and before every exception. Answers to connections of the computer, and the messages that path MTU discovery needs, do not go through this check, as the documentation of Microsoft says.
- **Virtual machines.** For packets that only pass through the computer there are filters in the forwarding layers. They let through only what leaves by the tunnel, and block what starts from it. For Hyper-V Windows did not ask these layers in a test. See the limits.
- **Who sends.** The filters recognize the program and the account. Until the tunnel is checked, only the service and the resolver as Local Service get through.
- **Connections from before.** Most filters decide when a connection begins. [Microsoft writes](https://learn.microsoft.com/en-us/windows/win32/fwp/ale-re-authorization) that Windows looks at an older one again at its next packet. On a real Windows one of them still sent data after the filters were complete. So the guard is repeated where Windows shows every single packet that leaves (`OUTBOUND_TRANSPORT`). The sender is unknown there, so what the rules allow one sender passes for all. A new connection still has to pass the first filters too. The filters for the next start do without this, because nothing is open before Windows starts.
- **How the guard is checked.** The service sends a datagram and asks for a connection, both to an address that is reserved for documentation, over the ordinary network card. What Windows answers is not enough. It says "sent" about a datagram that it throws away, and another firewall can refuse a connection too. So the service reads the list that Windows keeps of what it threw away. The guard counts as working only when both are on it with the number of one of our filters. If only the connection is there, the datagram left, and the guard does not work. In every other case the answer is `GUARD_NOT_CONFIRMED`.
- **DNS.** One rule of the Name Resolution Policy sends all names to our resolver. It has a registry key of its own, so it changes no setting of the person. The tunnel link gets the same DNS servers. If the Group Policy sets rules of its own, Windows ignores the local ones. The tunnel and the local filters then show as unavailable and name the missing requirement `name-resolution-not-set-by-group-policy`.
- **Talking to the app.** A named pipe, only for people who are signed in at this computer, with the right to read and write. The usual `GENERIC_WRITE` is refused, because it also allows a second pipe of the same name, which could answer in place of the service. The client asks for exactly what it needs with `windows.Dial`, and believes only a pipe that belongs to the system or to the administrators. Windows vouches for the account that calls, not the process number.
- **Who may use the app.** At first only the person who installed it. If that person had no administrator rights and typed the password of an administrator, the person counts and not the administrator. If it is not certain who it is, nobody is added, and the setup shows the command.
- **Program folder.** The service has every right there is, so nobody else may be able to change its programs. The setup copies them to `%ProgramFiles%\Cave VPN` and registers only that path. It copies only known names, because Windows first loads the libraries that lie next to a program. Before anything starts or loads, the owner and the rights of the file, its folder and all folders above are checked. If somebody who is no administrator can change them, the setup refuses, the service does not start, and `wireguard.dll` and `unbound.exe` are not used.
- **Upgrade.** The old programs stay next to the new ones until the new version has started. If it does not start, they come back.
- **Settings folder.** `Cave VPN` below ProgramData belongs to the system. Every account can create a folder there, so the setup takes it first, and refuses if it belongs to somebody else.

Windows does not list the filters for the time before its filtering service. So they have fixed keys and are always removed.

## Alternatives we rejected

- **`netsh advfirewall`.** It has no filters for the start of the computer, and it gets mixed up with the rules of the person.
- **The guard of `tunnel.dll`.** It is gone when the service crashes, and it needs a file with the private key.
- **Filters tied to the service.** Windows would switch them off when the service stops, exactly when they are needed.

## Limits

- WFP does not count what each filter blocked. The counter of blocked packets shows as unknown.
- **Older connections.** Before the filters for single packets, packets for connections from before the guard still left over the ordinary card. Most carried no data and ended a connection (RST). One carried data, at least half a second after the filters were complete. Such a packet shows the network provider and the server that this address has a connection there. With these filters a test closed the network six times under 80 connections to a peer of our own, and not one packet of them left. Without the filters it did so three times, and 964 packets without data left, but none with data. So the filters do stop packets of older connections. The one packet with data did not come back in the test, and for that one there is no direct proof. Microsoft [writes](https://learn.microsoft.com/en-us/windows/win32/fwp/tcp-packet-flows) that no filter sees the end of a TCP connection. In the test no such packet left either.
- **Without its list of drops Windows cannot confirm the guard.** The list was on without any change where we tried it. `netsh wfp set options netevents=off` turns it off. The guard holds all the same, but a strict profile is then not shown as protected. The service does not turn the list on, because the setting would stay after it.
- The name of the Wi-Fi network shows only if Windows allows access to the location.
- For packets that only pass through, WFP does not know which ones are answers. If Windows forwards the packets of a virtual machine without NAT, its answers are blocked.
- **WSL 2, Hyper-V and Windows Sandbox: strict mode does not hold them.** Mullvad [has written](https://mullvad.net/en/blog/linux-under-wsl2-can-be-leaking) that their packets reach WFP only as Ethernet frames, and that the usual filters do not see them. With an open tunnel they follow the default route and go through it. Without a tunnel, so while connecting, during the hold or after a break, they may leave by the normal connection. Windows 11 22H2 and later have a separate [Hyper-V firewall](https://learn.microsoft.com/en-us/windows/security/operating-system-security/network-security/windows-firewall/hyper-v-firewall) for this traffic. The adapter does not use it yet. On 2026-12-30 a test on Windows Server 2025 saw it happen. The network was closed and there was no tunnel, and the Windows inside a container of Hyper-V asked for two names. Both questions left over the ordinary card, with the address of the computer, and the answers came back. In the same seconds nothing of the computer itself left. So the filters in the forwarding layers do not see this traffic, and strict mode must promise nothing about it. WSL 2 and Windows Sandbox are not tried.
- **Windows containers on Windows Server are stopped like programs.** By default they [share the kernel](https://learn.microsoft.com/en-us/virtualization/windowscontainers/manage-containers/hyperv-container) of the computer. In a test on Windows Server 2025 one of them kept sending to an address that is reserved for documentation. While the network was open, all 29 of its packets left. Then the guard closed the network six times for about 4 seconds, and no packet of the container left. It did try: according to the list of drops, our filters refused between 45 and 51 of its attempts in each of the six rounds, before there was a packet. What a server outside sends to a container can still arrive. There was no tunnel in this test. It says nothing about whatever has a kernel of its own: WSL 2, Hyper-V, Windows Sandbox, and containers with Hyper-V isolation, which is the default on Windows 10 Pro and Enterprise. Those are not stopped, see the point above.
- **From the computer to WSL or a virtual machine.** The adapter does not recognize their networks. The address of the machine needs a LAN exception. For WSL, Windows also gives access through `localhost`, which is not blocked. This has not been tested.
- **Docker Desktop.** The traffic of the containers leaves from `com.docker.backend.exe`, [as its documentation says](https://docs.docker.com/desktop/features/networking/), so the same holds as for every program. This has not been tested.
- As long as the files have no signature, the setup cannot know whether somebody changed them in the download folder before it ran.

## What has been checked

The code builds for x64 and ARM64. The filters are compared with the shared policy on 300,000 random connections that leave and 120,000 that arrive. Of the leaving ones, the test skips those that cannot exist.

On 2026-12-29 the package ran for the first time on a real Windows, a hosted machine with Windows Server 2025. There the setup installed, updated and removed the service, and nothing was left. The guard was set without a tunnel, and a capture on the network card counted: none of 36 datagrams that had to be stopped left, and all 38 that may leave did. It held for ordinary programs, for the system and for Local Service. After a violent end the network stayed closed, and `cavevpn recover` opened it.

On 2026-12-30 the tunnel ran there for the first time, with the signed `wireguard.dll` of wireguard-nt 1.1. The exit was a computer of its own: a container of Hyper-V, because an ordinary container shares the filtering platform and the guard stops its answers as well. IPv4, IPv6 and names went through the tunnel, and the capture saw nothing beside it. Then the service was ended by force, the network offered a more specific route to a website, and the card to the exit went away and came back. Nothing left beside the tunnel, and the connection returned by itself each time. In strict mode the exit was then switched off, and again nothing left. Afterwards every route, address and rule was as before.

Windows 11, sleep, Wi-Fi and WSL 2 are not tried yet.

## Sources

Read on 2026-12-29:

- WFP: <https://learn.microsoft.com/en-us/windows/win32/fwp/windows-filtering-platform-start-page>
- How long each filter lives, persistent and boot-time filters: <https://learn.microsoft.com/en-us/windows/win32/fwp/object-management>
