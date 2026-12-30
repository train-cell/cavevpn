# ADR-0002 · Tunnel and guard on macOS

Ελληνικά: [docs/el/adr/0002-macos-path.md](../el/adr/0002-macos-path.md)

Status: accepted. First version 2026-12-28, new implementation 2026-12-29.

## Decision

Cave VPN uses a service of its own with administrator rights. `wireguard-go` runs inside the service on a `utun` link, and the guard is a set of PF rules.

The other way is the Network Extension (`NEPacketTunnelProvider`). It needs an Apple Developer account, a signature and the approval of Apple, and none of these exists yet. That way stays open. The adapter sits behind a shared contract, so the change would not touch the app.

## How it works

- **The rules of the person stay as they are.** Ours go into `com.apple/000.cavevpn`. The stock `/etc/pf.conf` already evaluates everything below `com.apple/`. If the main ruleset does not get there, or another rule can decide earlier, the adapter refuses to connect. A guard that nobody asks would look right and block nothing.
- **State only inside the tunnel.** In PF, a connection with a state passes without a look at any rule. So the adapter deletes the existing states when it loads the guard, and outside the tunnel no rule creates a new one.
- **The exit server opens no connection to the computer.** Only answers come in from the tunnel, and the error messages that path MTU discovery needs. PF recognizes UDP and ICMP answers by the state that the question left behind, which counts on this link only. For TCP it blocks the packet that starts a connection. TCP gets no state, because open connections would stall after a change of the rules.
- **The way into the tunnel is a set of routes** from `1.0.0.0/8` and `2.0.0.0/7` up to `128.0.0.0/1`. They are more specific than the default route, which stays in place. IPv6 is split in the same way. The usual pair `0.0.0.0/1` and `128.0.0.0/1` does not work here: for a socket that is tied to a card, macOS finds the default route by looking up `0.0.0.0`, and with that pair it finds the tunnel. The socket of the tunnel itself is tied to a card. The adapter never replaces a route of another VPN.
- **DNS goes into SystemConfiguration** under an identifier of our own. The settings of the person do not change.
- **Hold until the check is done.** The rules recognize the account of the sender. Until the tunnel is checked, only the administrator and `_cavevpndns` get through.
- **Who may use the app.** At first only the person who sits at the screen during the installation. If nobody is signed in, nobody is added, and the installer shows the command.
- **The check sends a packet.** It sends one packet outside the tunnel and looks whether the rule of the guard counted it.

## Limits

- **Strict mode is not supported.** macOS opens the network without waiting for any service, so the time between the start of the computer and the start of the service would stay open. The adapter says so and refuses such a profile. After a crash of the service the guard stays.
- **Connections that are older than the service.** Programs that use Apple's network library can send to the card without passing PF. A run on a hosted Mac showed it: such programs went on sending while PF stopped everything. macOS gives out no such way when PF has an anchor that is not Apple's, so the service puts its anchor there when it starts, still empty. Connections from before that moment are up to their programs. In the four runs that looked at them most programs ended theirs within about three seconds. A few took 12 to 22 seconds, and `parsecd` once kept an idle one for 37. In another run `assistantd`, `nsurlsessiond` and `parsecd` kept four of them until about 100 seconds after the installation had begun. In the first of these runs the name service, `mDNSResponder`, kept two connections to a server of Apple. On one of them it sent two packets past a closed guard.
- **The service ends these connections of `mDNSResponder` itself.** When our anchor appears for the first time after a start of the computer, and only if macOS lists such connections, it sends `mDNSResponder` a HUP. If they stay, it ends the program, and macOS starts it again within moments. For that time names may not be found. If macOS does not say who has such connections, it is started again once. Then the service checks that names are answered. If they are not, the check of the DNS fails and the log of the service says why. If macOS refuses, the service does not look for a way around that. Nobody has seen this on a real macOS yet, because `mDNSResponder` had no such connection in the runs since then.
- **The connections of other programs are left alone.** Ending them would mean ending the program of somebody. While one of them is left, the check of the guard does not pass and `cavevpn doctor` names it, also with the VPN off: `OLDER_CONNECTIONS_AROUND`, start the computer again once. The log of the service names the programs. The message goes away with the last of these connections. That was half a minute after the installation in one run, and more than a minute and a half in another. In the last two it was 43 and 55 seconds. The radio links between Apple devices, `awdl0` and `llw0`, do not count, because they do not lead to the Internet.
- **An empty anchor stays after removal.** PF keeps the name `com.apple/000.cavevpn` until the next start of the computer, without any rule in it.
- Another program that runs as administrator gets through during the hold.
- A TCP packet that belongs to no connection reaches the kernel, which drops it. No connection opens.
- A UDP answer in fragments needs the line `scrub-anchor "com.apple/*"` of the stock `/etc/pf.conf`. Without it the answer is blocked. IPv6 fragments are always blocked.
- **Containers.** In Docker Desktop all traffic of the containers leaves from the process `com.docker.backend`, [as its documentation says](https://docs.docker.com/desktop/features/networking/). So it goes through the tunnel like every program, and the ports published on `localhost` are not affected. This has not been tested.
- **Virtual machines on the network of the system (vmnet, `bridge100`).** The adapter does not recognize such networks. The computer reaches the machine only with a LAN exception for its network. As for the Internet of the machine, users of other VPNs report that the NAT of macOS does not always include the tunnel. The machine then has no network. Outside the tunnel the PF rules block it like everything else. This has not been tested.
- The name of the Wi-Fi network is not available to services. The adapter recognizes a network by its router.
- There is no notice before the computer sleeps, only after it wakes.

## What has been checked

The code builds. The PF rules are compared with the shared policy on 300,000 random packets that leave and 360,000 that arrive. Of the arriving ones, the test skips those that cannot exist. The tunnel has carried packets inside the memory of a test.

The service and its tunnel have run on hosted virtual Macs with macOS 26.7.3 and macOS 15.8.3. In the last run on each the exit died at least ten times, the service was killed, the network card went away and came back, routes of a hostile network pointed beside the tunnel, and the package was installed over a running connection. The guard was on 24 times, for 572 seconds on macOS 26 and for 588 on macOS 15. In that time 15,450 and 15,127 encrypted packets left, and no packet of any program beside them on either card. In the other eight runs on macOS 26 none left either, and one of them used the package as `scripts/package.sh` builds it, with the app in it. The three runs before those had shown a few such packets, see the limits.

On macOS 15 the kernel gives a wrong length for a UDP packet that PF stops, and the Go library ends the whole program then. The first run there showed it, with every attempt to connect. The adapter now sends such packets in a way that takes this answer as an error.

The exit of these runs had a route of its own. An ordinary Mac with one card has none. There the usual pair of routes would most likely have kept the tunnel from coming up. With the routes of today a socket that is tied to the main card finds its way while the tunnel is up. That was measured, but no tunnel has run over the main card alone. **An ordinary Mac, sleep and Wi-Fi are not tried.**

## Sources

Read on 2026-12-29:

- `NEPacketTunnelProvider` of Apple: <https://developer.apple.com/documentation/networkextension/nepackettunnelprovider>. How it is distributed: <https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment>
- The WireGuard page for those who embed it recommends WireGuardKit on macOS, which builds on the Network Extension: <https://www.wireguard.com/embedding/>
- `wireguard-go`, which also runs as an ordinary program: <https://git.zx2c4.com/wireguard-go/about/>
