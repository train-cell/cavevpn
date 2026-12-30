# How to check Cave VPN

[Ελληνικά](../el/verify.md)

This page is for somebody who does not know the project and wants to see for themselves. The tests change no DNS, firewall or VPN setting of your computer: every real tunnel, firewall and DNS change happens inside disposable containers. Only on Linux the labs need [two commands first](#on-a-linux-computer), and one of them changes a setting until the next start.

## Before you start

You need Go, Rust, Node.js with pnpm, Python 3.9 or later, and Docker for the lab. `doctor` says what is missing and how to get it.

```bash
python3 tools/task.py doctor
pnpm install --frozen-lockfile
```

The tests of the pages need their browsers once:

```bash
pnpm --filter @cavevpn/desktop exec playwright install chromium webkit
```

On Debian and Ubuntu the window also needs these libraries:

```bash
sudo apt-get install libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev
```

### On a Linux computer

The labs use modules of your kernel. Load them first. With the last of them your computer would send the traffic between the containers through Docker's own firewall, and no container would get an address, so the second line turns that off:

```bash
sudo modprobe -a wireguard nf_tables nft_ct nft_fib_inet sch_netem br_netfilter
sudo sysctl -w net.bridge.bridge-nf-call-iptables=0 net.bridge.bridge-nf-call-ip6tables=0
```

Both last until the next start. Until then Docker does not filter between containers on the same bridge either, so take a computer for tests. On macOS with OrbStack, where we run the labs, you need neither line.

## 1. Everything that needs no lab

```bash
python3 tools/task.py verify
```

It runs the tests of every part, the finished pages in two browsers, the contract between the parts, the licences of all dependencies and a search for secrets. The result is in `reports/verification.md`, with the commit it belongs to.

## 2. Does anything leak?

The lab builds a computer, a router, a provider and exits. The provider records every packet, and the test counts those that should not be there.

```bash
python3 tools/task.py lab-up
python3 tools/task.py lab-test
python3 tools/task.py lab-down
```

A test that finds no leak proves nothing if it cannot find one. `leak_test_can_fail` takes the block away and has to see the packets. `tests/lab/agent_scenarios.py` does the same with the whole service: it stops the service, removes the block, and counts.

## 3. The service with a real resolver

```bash
python3 tools/lab-engine/agent_lab.py up
python3 tools/lab-engine/agent_lab.py test
python3 tools/lab-engine/agent_lab.py down
```

The service runs as it does on a computer: it connects, loses the exit, is killed, changes networks and finds another DNS program on its port.

## 4. The gateway and the exit server

These commands are for ARM. On an Intel or AMD computer write `linux-x64` and `_amd64.deb`.

```bash
scripts/package.sh linux-arm64
python3 tools/lab-gateway/run.py --deb dist/cavevpn-gateway_*_arm64.deb
```

It installs the package on clean systems, lets devices join and leave, upgrades and removes it.

One test runs only when you name it, because it takes half an hour. Every path plays videos at the same time, beside a device without the VPN. Meanwhile the line fails for two seconds, a filter list changes and other exits are measured.

```bash
python3 tools/lab-gateway/run.py --deb dist/cavevpn-gateway_*_arm64.deb video
```

The report is in `reports/video.md`: stalls with their causes, speed, delay, processor time and memory. The numbers describe a lab on one computer and say nothing about your line.

## 5. What is inside a package

On an Intel or AMD computer write `linux-desktop-x64`.

```bash
scripts/package.sh linux-desktop-arm64
python3 tools/secret_scan.py --packages dist
python3 tools/gen_sbom.py --check
```

The list of dependencies with their licences is in `reports/sbom.cdx.json`, the texts in [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md).

## What these checks do not show

- Most of them ran on ARM computers. For Intel and AMD the labs of the network, the service, the gateway and the installed packages run on a hosted computer.
- macOS: the package has run only on hosted Macs, with macOS 26 and macOS 15 on Apple silicon and with macOS 15 on Intel. In three earlier runs on macOS 26 a few packets left beside the tunnel while the exit was dead. At least in the last of them they came from the name service of macOS, on a connection from before the installation. The service now ends such connections of the name service, and says so while another program has one. In every complete run since then no packet of any program left beside the tunnel, although the exit died at least seven times in each. They count every packet on both cards for as long as the guard is on. On Intel that was 614 seconds. On macOS 15 the service first ended with every attempt to connect. That is repaired, and it connects there in every run since then. The name service had no such connection there, so nobody has seen the service end one. All of these are virtual machines. The test exit had a route of its own, so an ordinary Mac with one card and an exit on the Internet is not tried. Neither are sleep and Wi-Fi. The app is meant for macOS 14 and later, but nothing of it has ever run on macOS 14, because GitHub gave no machine with it.
- Windows: the installer, the window, the guard and the tunnel have run only on hosted machines with Windows Server 2025, never on Windows 11. A test pressed the buttons of the window there and read what it says. The limits are in [ADR 0004](../adr/0004-windows-wfp.md).
- Nobody outside the project has audited the code.
- Whether a website accepts your exit.

What is proven for each feature, with the name of its test, is in the [feature matrix](../feature-matrix.md). The limits of each system are in [adapter-conformance.md](../adapter-conformance.md). Found something? [SECURITY.md](../../SECURITY.md) says how to tell us.
