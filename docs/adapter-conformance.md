# What each adapter does, and what has been proven

Ελληνικά: [docs/el/adapter-conformance.md](el/adapter-conformance.md)

The adapter is the part that changes the operating system. It makes the tunnel, sets routes and DNS, puts the guard in place, and takes all of it back. The contract is in `internal/platform/platform.go`.

An operating system counts as verified only when the same code has run there. A build, or a test with a fake computer, is not enough.

| System | Code | State | What is missing |
|---|---|---|---|
| Linux arm64 | `internal/platform/linux`, `native/linux` | **Verified in the lab** with Ubuntu 24.04 and Fedora 44 | A real computer with Wi-Fi, sleep and a battery |
| Linux x86_64 | the same | **Verified in the lab** on a hosted computer, the same scenarios | A real computer, as above |
| macOS | `internal/platform/darwin` | Has run on hosted Macs with Apple silicon (macOS 26 and macOS 15) and with Intel (macOS 15), never on an ordinary one | A Mac for tests |
| Windows | `internal/platform/windows`, `native/windows` | The installer with the window, the guard, the tunnel and the filters, on a hosted Windows Server 2025 | Windows 11 x64, sleep and Wi-Fi |

## Capabilities

For Linux the table says what the lab has shown. For macOS and Windows it says what the code does. Only a part of that has been seen on a real system, and [what these checks do not show](en/verify.md#what-these-checks-do-not-show) names the gaps.

| Capability | Linux | macOS | Windows |
|---|---|---|---|
| Tunnel | The kernel | `wireguard-go` inside the service | `wireguard-nt` |
| Guard | nftables, a table of our own | PF, an anchor of our own | WFP, a sublayer of our own |
| Stays after a crash | Yes | Yes | Yes |
| Stays after a restart | Yes | No, it refuses to promise that | Yes |
| Hold until verified | By account | By account | By program and account |
| DNS | systemd-resolved or NetworkManager | SystemConfiguration | Name Resolution Policy |
| Local resolver | Any loopback address | Any loopback address | Any loopback address |
| Counter of blocked packets | Yes | Yes | Unknown |
| Name of the Wi-Fi network | Yes | No | If access to the location is allowed |

## Shared policy

What may pass is decided in one place, `internal/policy`. Each adapter translates the same list into its own firewall. For macOS and Windows, a test compares the translation with the policy on thousands of random packets. On Linux, the real kernel compares them in the lab.

With a tunnel, or in strict mode, only these pass outside the tunnel:

- encrypted packets to the chosen exit server, and only from WireGuard itself
- DHCP, neighbor discovery and multicast membership. All other ICMP is blocked.
- the local exceptions that the person chose, only to private addresses and until they end
- the addresses that are needed to start the connection, only from the service and the resolver.

DNS to the router is blocked even with a local exception.

From the tunnel, only answers to connections that began here come in, and error messages about those connections, as path MTU discovery needs. The exit server cannot open a connection to a program on the computer, to a container or a virtual machine, or to the local network through the computer. This does not depend on the profile or on strict mode.

On Linux, containers and virtual machines reach the Internet through the tunnel. The computer reaches them without an exception, because that traffic never leaves it.

- A network counts as internal only by what it is made of: a bridge or a pair of virtual cards, without a real card, without a cable to another network, without a route that leads further, and without an address from DHCP. Its name and its addresses do not count.
- If it covers the address of the exit server, of the exit's DNS or of the local network, it gets no route.
- DNS questions of containers go to the resolver of the exit server.
- On macOS and Windows such networks are not recognized yet. What that means is in [ADR-0002](adr/0002-macos-path.md) and [ADR-0004](adr/0004-windows-wfp.md).

## Scenarios on Linux

The lab is described in [lab-topology.md](lab-topology.md). Every scenario runs with constant traffic and counts packets from the side of the provider.

Last full run: 2026-12-29, kernel 7.2.9-orbstack-00391-g2b298d05fbd4, arm64. 126 of 127 tests passed. In `recover_after_a_restart` on `ubuntu-nm` the computer had no address yet when the time limit of the lab ran out. The scenario then passed 20 times out of 20, and the limit is longer now. Every scenario runs on `ubuntu`, `ubuntu-nm` and `fedora`, except `bare_computer`.

```sh
python3 tools/lab/run_lab_tests.py
```

| Case | Scenarios | Passed |
|---|---|---|
| The test finds a leak when there is one | `leak_test_can_fail` | 3 of 3 |
| Connect, verify, and the same settings a second time | `connect_and_verify`, `same_plan_twice` | 6 of 6 |
| The exit server or the link disappears | `exit_disappears`, `link_removed`, `tunnel_lost_then_filters` | 9 of 9 |
| The service stops, and stops again during the repair | `agent_killed`, `crash_at_every_step`, `hold_survives_a_crash` | 9 of 9 |
| Restart | `restart_computer`, `manual_does_not_survive_restart` | 6 of 6 |
| Hostile network | `hostile_dhcp`, `public_addresses_as_lan`, `overlapping_network` | 9 of 9 |
| IPv6 | `ipv6_only_network`, `exit_without_ipv6` | 6 of 6 |
| Containers: Internet through the tunnel, names, ports, hold | `containers`, `containers_wait` | 6 of 6 |
| Containers: networks that come, go or get a real card, and a hostile network | `containers_come_and_go`, `containers_beside_real_networks` | 6 of 6 |
| Change of network, MTU or exit server | `change_network`, `smaller_mtu`, `smaller_path_behind_exit`, `switch_exit`, `distant_exit` | 15 of 15 |
| The exit server opens a connection to the computer or through it | `exit_starts_a_connection`, `exit_reaches_through` | 6 of 6 |
| Hold until verified | `held_until_checked`, `held_on_a_running_tunnel`, `held_packets_queued_earlier`, `held_local_resolver`, `hold_needs_the_account` | 15 of 15 |
| Packets that wait in a queue | `packets_waiting_for_the_router` | 3 of 3 |
| A local exception that ends | `lan_exception` | 3 of 3 |
| Local filters without a tunnel | `local_filters_only` | 3 of 3 |
| Another firewall on the same computer | `foreign_firewall`, `strict_reverse_path` | 6 of 6 |
| Recovery without a network and without the journal | `recover_without_a_journal`, `recover_after_a_restart`, `recover_beside_foreign_changes` | 8 of 9 |
| Events of the system | `observe_events` | 3 of 3 |
| Complete removal | `remove_everything` | 3 of 3 |
| A computer without a DNS manager | `bare_computer` | 1 of 1 |

What it printed on `ubuntu`:

```text
PASS leak_test_can_fail (3.4s): without VPN: 2118 leaks {'dns': 936, 'icmp': 190, 'icmpv6': 35, 'ipv4': 926, 'ipv6': 31}; tunnel without guard: 304 leaks {'dns': 285, 'icmpv6': 7, 'ipv6': 12}
PASS connect_and_verify (2.9s): verified in 50 ms, 2290 tunnel packets, 0 leaks, 6 checks
PASS same_plan_twice (0.3s): 84 lines of rules, routes and session state identical
PASS exit_disappears (8.0s): 0 leaks in 2988 frames with open TCP, UDP and DNS
PASS link_removed (2.8s): 0 leaks, reported as tunnel down with the block still in place, then reconnected
PASS agent_killed (2.2s): 0 leaks, 7 resources recognised by the next process
PASS crash_at_every_step (22.0s): 8 crash points while connecting and 10 while changing the exit, each followed by a second crash: 0 leaks, nothing left behind
PASS restart_computer (7.0s): 0 leaks in 22 frames from the first moment, guard loaded before the network
PASS manual_does_not_survive_restart (5.6s): 0 leaks while connected, open again after a restart (2938 unprotected packets seen)
PASS hostile_dhcp (5.8s): 0 leaks in 2254 frames, strict passes with a warning, manual shows unconfirmed
PASS public_addresses_as_lan (9.0s): 0 leaks, public exception refused, wrong server gets no handshake and opens nothing
PASS ipv6_only_network (9.0s): IPv4 exit refused as unsupported, IPv6 exit carries both families, also through NAT64; 0 leaks in 2313 frames
PASS exit_without_ipv6 (2.7s): IPv6 blocked and reported, IPv4 works, 0 leaks
PASS change_network (9.4s): tunnel back 3.2 s after the move began, 0 leaks on either network, two network identities
PASS foreign_firewall (7.3s): 0 leaks beside foreign tables, flushed guard repaired and reported
PASS lan_exception (5.3s): the allowed port worked, its neighbour did not, and it closed by itself without a process running
PASS local_filters_only (5.9s): 127.0.0.1 and 127.0.77.1 both answer for the whole system, 0 plain DNS packets, web stays open
PASS tunnel_lost_then_filters (5.6s): no rule or route of the lost tunnel is left
PASS packets_waiting_for_the_router (4.0s): 0 leaks after the router answered
PASS held_until_checked (6.6s): 0 application packets at the exit in 3.0 s of hold, 5 of the agent and its resolver, first application packet 36.3 ms after the second call began
PASS held_on_a_running_tunnel (7.9s): 0 application packets during the hold, the open download finished afterwards
PASS held_packets_queued_earlier (12.7s): tunnel came up, 0 of the queued application packets left
PASS hold_survives_a_crash (5.0s): 0 application packets at the exit without an agent and with the next one
PASS held_local_resolver (4.4s): the agent's question got through, those of applications did not, also not through the system resolver
PASS hold_needs_the_account (0.4s): refused before any change, capability names the missing account
PASS exit_starts_a_connection (10.5s): refused with every kind of profile, TCP, UDP and ping over both families; without the rule 6 of 6 got through
PASS exit_reaches_through (3.2s): published port, direct address and a neighbour with an exception: refused; without the rule 11 of 11 got through; the container's own connections work
PASS containers (8.0s): IPv4, IPv6, names, a download, published ports and the computer itself, strict and manual; 0 leaks in 11817 frames
PASS containers_wait (7.2s): 0 packets of a container at the exit in 3.0 s, 2031 afterwards
PASS containers_come_and_go (3.9s): a new network works after 0.0 s, one that is gone leaves nothing; when a real card joined, 1 of the 645 packets sent there in 1.5 s got out
PASS containers_beside_real_networks (8.8s): a route from DHCP for the containers changes nothing, 0 leaks in 1977 frames; no route for a bridge with a real card, or for the addresses of the exit, its resolver or the local network
PASS switch_exit (5.2s): longest gap 9 ms, 0 leaks in 2757 frames, old exit closed afterwards
PASS distant_exit (7.4s): 10 connections and 10 changes with one handshake each, the slowest took 202 and 107 ms
PASS smaller_mtu (1.1s): tunnel follows to 1320 bytes, 64 MiB download complete, 0 leaks
PASS smaller_path_behind_exit (6.6s): learned 1300 bytes over both families, uploads complete; without the messages they hang
PASS strict_reverse_path (0.7s): works and puts the setting back
PASS overlapping_network (0.2s): refused before any change
PASS recover_without_a_journal (1.3s): 7 resources found by their marks, removed twice, nothing left
PASS recover_after_a_restart (11.5s): recovered offline in 0.1 s, stays open after the next start, armed again by the next connection
PASS recover_beside_foreign_changes (1.1s): network open again, the foreign rule, route and link untouched and named
PASS observe_events (8.2s): first event after 0 ms, change within 26 ms, tunnel loss reported
PASS remove_everything (1.6s): 57 lines of system state identical before and after
```

## Scenarios on macOS and Windows

These run on hosted machines that are thrown away afterwards: virtual Macs with macOS 26 and macOS 15, a Mac with Intel and macOS 15, and Windows Server 2025. The exit is a computer of our own beside them. How they work is in [lab-topology.md](lab-topology.md). Last full run: 2026-12-30. Every scenario in the table passed, and none of them saw a packet beside the tunnel.

| Case | macOS | Windows |
|---|---|---|
| IPv4, IPv6 and names go through the tunnel | `connected`, `every_packet` | `connected` |
| The exit server disappears | `exit_dies` | `strict_holds` |
| The service is ended by force while it is connected | `service_killed` | `killed_connected` |
| The service is ended while it changes the guard | `killed_in_between` | `killed_in_between` |
| Hostile network: more specific routes | `hostile_routes` | `other_ways` |
| The network card goes away and comes back | `network_moves` | `network_moves` |
| Connections from before the guard | `older` | `guard`, `older` |
| Local filters without a VPN | `filters` | `filters` |
| Recovery without the service, removal | `recover`, `uninstall` | `recover`, `uninstall` |

What may still get out on each system is in [ADR 0002](adr/0002-macos-path.md) and [ADR 0004](adr/0004-windows-wfp.md): on macOS some connections of programs that were open before the installation, on Windows what runs in Hyper-V, and perhaps in WSL 2 and Windows Sandbox.

## Known limits

- On Linux and macOS, every program that runs as administrator gets through during the hold.
- What the network card already has when the guard goes up cannot be called back.
- Local exceptions also count during the hold, because they do not use the tunnel.
- If the network announces a more specific route on macOS or Windows, those destinations are blocked instead of going through the tunnel. On Linux they go through it as usual.
- When a real card joins a bridge with containers, the guard closes as soon as the message of the kernel arrives. Until then, packets that were on their way to the network of the containers may leave, but never traffic to the Internet. In the lab 1 of 645, 1 of 643 and 2 of 623 packets left on the three systems, with about one packet every two milliseconds. The most we have seen in another run was 5 of 560.
- A container with an address of its own on the real card (Docker `macvlan` or `ipvlan`) does not pass through the computer. Neither the tunnel nor the guard affects it. In the lab it went out with its own address while the computer was behind the exit server.
- With local filters, containers on the default network of Docker cannot look up names. The [DNS](en/dns.md) page says what helps.
- Bridges of Open vSwitch, and networks that span several computers, do not count as internal.

## Timing on Linux

Measured in the same lab, with all safety steps and with the journal of the service on the disk. The computer did other work at the same time, with a load of 10.58 at the start and 20.89 at the end. Everything runs in the same kernel. So the numbers compare ways with each other and say nothing about a real line.

```sh
python3 tools/lab/run_lab_tests.py --bench
```

Median, and the 95th percentile in parentheses:

| In milliseconds | ubuntu | ubuntu-nm | fedora |
|---|---|---|---|
| Connect, until the guard is in place | 25.1 (44.1) | 35.1 (174) | 13.2 (23.9) |
| Connect, until the tunnel is verified | 31.4 (49.8) | 57.2 (296) | 38.4 (49.8) |
| Connect, until applications get through | 36.4 (55.0) | 63.5 (306) | 44.7 (57.9) |
| Change of the exit server, until it is verified | 26.7 (39.7) | 27.8 (45.7) | 36.0 (58.2) |
| Change of the exit server, until applications get through | 33.8 (48.6) | 34.3 (51.8) | 42.8 (66.3) |
| Longest pause in the traffic when the server changes | 7.1 (9.5) | 14.3 (23.8) | 17.9 (27.6) |

A power cut must not find a change that was not written down. So a connection waits for the disk 5 times, and a change of the server 4 times. Changes that are known in advance are written together, in one record that is there completely or not at all after a power cut. With one record for each change it was 10 and 7. On `ubuntu`, taking turns on the same computer, the median until the tunnel is verified fell from 44.1 to 35.7 ms, with 80 measurements each. With three programs that wrote to the disk all the time it fell from 196 to 114 ms, with 40 measurements. The slowest connections did not clearly change.

The guard that is there from the start of the computer does not make the network come later. On `ubuntu-nm`, in 20 restarts with it and 20 without it, taking turns, NetworkManager had a usable IPv4 address 0.48 and 0.46 seconds after its own start on average, and the guard stopped no DHCP or router message.

Median, lowest and highest value of 5 measurements:

| Gigabits per second, one TCP connection | ubuntu | ubuntu-nm | fedora |
|---|---|---|---|
| Without a tunnel, sending | 74.29 (57.60 to 87.31) | 69.91 (52.62 to 80.51) | 50.76 (44.20 to 74.68) |
| Without a tunnel, receiving | 66.88 (62.03 to 84.95) | 75.25 (55.09 to 86.44) | 53.40 (43.22 to 71.65) |
| Plain WireGuard, sending | 1.60 (1.56 to 1.89) | 1.90 (1.79 to 1.94) | 1.82 (1.74 to 1.90) |
| Plain WireGuard, receiving | 2.02 (1.73 to 2.26) | 2.14 (1.86 to 2.26) | 2.22 (2.08 to 2.34) |
| Cave VPN, sending | 1.81 (1.65 to 1.84) | 1.88 (1.68 to 1.88) | 1.77 (1.68 to 1.94) |
| Cave VPN, receiving | 1.98 (1.73 to 2.07) | 2.09 (1.87 to 2.12) | 2.18 (2.00 to 2.40) |

| Connected without traffic, 30 seconds | ubuntu | ubuntu-nm | fedora |
|---|---|---|---|
| Processor time | 14.0 ms | 35.0 ms | 37.9 ms |
| Wake-ups | 497 | 950 | 674 |
| Memory | 13.8 MB | 15.8 MB | 14.6 MB |
