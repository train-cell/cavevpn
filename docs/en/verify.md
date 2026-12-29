# How to check Cave VPN

[Ελληνικά](../el/verify.md)

This page is for somebody who does not know the project and wants to see for themselves. Nothing here changes the network of your computer: every real tunnel, firewall and DNS change happens inside disposable containers.

## Before you start

You need Go, Rust, Node.js with pnpm, Python 3.9 or later, and Docker for the lab. `doctor` says what is missing and how to get it.

```bash
python3 tools/task.py doctor
pnpm install --frozen-lockfile
```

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

```bash
scripts/package.sh linux-desktop-arm64
python3 tools/secret_scan.py --packages dist
python3 tools/gen_sbom.py --check
```

The list of dependencies with their licences is in `reports/sbom.cdx.json`, the texts in [THIRD_PARTY_NOTICES.md](../../THIRD_PARTY_NOTICES.md).

## What these checks do not show

- Most of them ran on ARM computers. For Intel and AMD the network lab and the lab of the installed packages run on a hosted computer. The labs of the gateway and of the whole agent have not run there.
- macOS: the service and its tunnel have run on a hosted virtual Mac with macOS 26. When the exit died there, two packets of an application left beside the tunnel. This is open. A Mac on a desk, sleep and Wi-Fi are not tried.
- Windows: the setup and the guard have run on a hosted machine with Windows Server 2025. The tunnel has never run there. The limits are in [ADR 0004](../adr/0004-windows-wfp.md).
- Nobody outside the project has audited the code.
- Whether a website accepts your exit.

What is proven for each feature, with the name of its test, is in the [feature matrix](../feature-matrix.md). The limits of each system are in [adapter-conformance.md](../adapter-conformance.md). Found something? [SECURITY.md](../../SECURITY.md) says how to tell us.
