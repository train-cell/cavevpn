# The network lab

Ελληνικά: [docs/el/lab-topology.md](el/lab-topology.md)

The lab runs the real Linux adapter inside containers and measures leaks from the side of the provider. All its networks are internal. Nothing goes out to the real network, and nothing changes on the computer that hosts it.

```mermaid
flowchart LR
    subgraph LAN["cvplt-lan, cvplt-lan2"]
        PC["Computer under test\nubuntu, ubuntu-nm, fedora, ubuntu-bare"]
    end
    ISP["cvplt-isp\nprovider, DHCP,\nrecording of packets"]
    subgraph WAN["cvplt-wan"]
        E1["cvplt-exit1\n203.0.113.1"]
        E2["cvplt-exit2\n203.0.113.2"]
        NET["cvplt-inet\nsimulated Internet\n198.51.100.10, 2001:db8:100::10"]
    end
    PC --- ISP
    ISP --- E1
    ISP --- E2
    ISP --- NET
```

## Computers under test

| Name | What it has | What it shows |
|---|---|---|
| `ubuntu` | Ubuntu 24.04, systemd-networkd, systemd-resolved | The adapter makes the connection by itself |
| `ubuntu-nm` | Ubuntu 24.04, NetworkManager, systemd-resolved | The connection belongs to NetworkManager |
| `fedora` | Fedora 44, NetworkManager, systemd-resolved, firewalld | Living together with another firewall |
| `ubuntu-bare` | Ubuntu 24.04 without a DNS manager | The adapter refuses and says what is missing. It runs only the scenario `bare_computer`. |

All four have systemd as the first process, so that a restart can be tested too.

## Addresses

| Network | IPv4 | IPv6 |
|---|---|---|
| `cvplt-lan` | `10.82.10.0/24` | `fd82:0:10::/64` |
| `cvplt-lan2`, for a change of network | `10.82.11.0/24` | `fd82:0:11::/64` |
| `cvplt-wan` | `10.82.20.0/24` | `fd82:0:20::/64` |
| Tunnel to the first exit server | `10.82.201.0/24` | `fd82:0:201::/64` |
| Tunnel to the second one | `10.82.202.0/24` | `fd82:0:202::/64` |

The addresses of the "Internet" and of the exit servers are reserved for documentation. They belong to nobody.

## How to use it

```sh
python3 tests/lab/host_guard.py                      # checks that the addresses are free
python3 tools/lab/run_lab_tests.py                   # all scenarios on all computers
python3 tools/lab/run_lab_tests.py fedora -k restart # some scenarios
python3 tools/lab/run_lab_tests.py --bench           # timing and throughput
python3 tools/task.py lab-down                       # removes everything
```

The keys are made when the lab starts, and are gone with it.

## How a leak is measured

The provider records every packet that the computer under test sends. Only these are allowed:

- encrypted packets to the address and port of the chosen exit server
- what a network needs to exist: ARP, DHCP, neighbor discovery, multicast membership.

Everything else counts as a leak. During the measurement, programs send TCP, UDP, ICMP and DNS all the time, over IPv4 and IPv6, with new and old sockets, and also with sockets bound to the network card. Every scenario first checks that these programs really tried.

**The test can fail.** The scenario `leak_test_can_fail` runs the same traffic without a VPN, and then with a tunnel without a guard. It passes only if leaks are found in both cases.

For the hold until the check is done, the recording happens on the exit server, inside the tunnel. There it shows whether a packet of an application got through before it was allowed.

## What it cannot show

- Wi-Fi, sleep, a change of user, and battery. A container has none of these.
- The loading of the kernel and the initramfs. A restart begins at systemd.
- Real line speeds. Everything runs in the same kernel.
- macOS and Windows.

The images have the processor of the computer that builds them. `.github/workflows/linux-lab.yml` runs the same scenarios on a hosted computer with an Intel or AMD processor and Ubuntu 26.04, and there also builds the packages and runs their lab, the lab of the service, and the lab of the gateway. There every computer of the lab uses that newer kernel.

With the kernel come its AppArmor rules for programs. Ubuntu 26.04 has rules for `wg`, `dig`, `nc` and `tcpdump`, by their path, and they apply inside the containers as well. The lab of the gateway keeps these four at another path. It checks at the start that no rule holds them, because a recording that may not be written looks like one without a leak.

Ubuntu 24.04 has no rule for `bwrap` and forbids what it does. Fedora reads its icons through `bwrap`, so on such a host the Fedora of the packages' lab ends the app as soon as a window with icons opens. A Fedora with its own kernel has no AppArmor. On a disposable host `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` lifts the limit until the next start.

On OrbStack, the networks of the lab show as routes on the host while the lab is up. OrbStack adds them by itself, and they go away with `lab-down`.

## Other labs

This lab tests the adapter. Five others use the same idea and have their own commands:

| Lab | What it tests |
|---|---|
| `tools/lab-engine/agent_lab.py` | The whole agent with a real resolver |
| `tools/lab-gateway/run.py` | The gateway and the exit server |
| `scripts/desktop/linux/lab/lab.py` | The Linux packages of the desktop app: install, update, remove |
| `tools/real-systems/macos.py` | The macOS package on a real macOS, see below |
| `tools/real-systems/windows.py` | The Windows package on a real Windows, see below |

## Real systems

A container cannot be a Mac, and not a Windows computer with its own firewall. `.github/workflows/real-systems.yml` therefore uses hosted machines of GitHub, which are thrown away after each run. On macOS the package is installed with the installer of the system, and the service of launchd connects, loses its exit, is killed, and is removed. Routes, DNS, PF and network cards are compared before and after. The scripts refuse to run on any other computer, because they change its network.

The exit is a small program with an IP stack of its own (`tools/real-systems/exit`). It sits behind a pair of virtual network cards, so for macOS it is a foreign computer at the other end of a cable. `tcpdump` counts leaks on both ways out, below the firewall. One phase removes the guard on purpose, and the counter has to see leaks then.

On both systems one phase turns on the filters without a VPN. It looks up a name on the list for ads and one that is on no list, and the counter may not see a question without encryption. It also ends Unbound by force and waits for a new one. The questions go to the real provider, because there is no other with a certificate that Unbound accepts.

What this does not show: Wi-Fi, a lid that closes, a login window for a captive network, the app window on the screen, other VPN programs on the same Mac, and an exit that is really far away.

On Windows the package has no `wireguard.dll`, so without it the service cannot connect. The test checks that it says so and changes nothing. The guard needs no driver: the code of the product puts it into the filtering platform of Windows, and `pktmon` counts on the network card what still gets out, for an ordinary program, for the system and for connections from before. One phase closes the network several times under more than 50 connections that go on sending, some of them without an answer. They go to a peer of our own: a Windows container behind the virtual switch, so every packet still passes the TCP stack and a network card. The phase first looks whether the peer and the counter see them. It does the same without the filters for single packets, and has to see a leak then. Then the process is ended by force, the network stays closed, and `cavevpn recover` has to open it. A run that is started by hand can fetch the driver with a pinned hash, which is off by default. Then the service also connects, to an exit in a container of Hyper-V with a Windows of its own. It is ended by force there, is offered a more specific route, loses the card to the exit for a while, and in strict mode loses the exit itself. The sleep of a computer stays unproven on Windows.
