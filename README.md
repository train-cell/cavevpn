<div align="center">

<img src="packages/ui/src/brand/app-icon.svg" width="104" alt="">

# Cave VPN

**Your own WireGuard VPN. No account, no central server, and a window that shows only what it has checked.**

[![CI](https://github.com/train-cell/cavevpn/actions/workflows/ci.yml/badge.svg)](https://github.com/train-cell/cavevpn/actions/workflows/ci.yml)
[![License: Apache 2.0](https://img.shields.io/badge/license-Apache_2.0-2A6480)](LICENSE)
[![Status: in development](https://img.shields.io/badge/status-in_development-B26A00)](#status)
[![Linux, macOS, Windows](https://img.shields.io/badge/systems-Linux_%7C_macOS_%7C_Windows-18405C)](#status)
[![Pull requests welcome](https://img.shields.io/badge/pull_requests-welcome-1F7A5C)](#join-in)

**English** · [Ελληνικά](README.el.md)

<img src="docs/images/connect.webp" width="920" alt="Choosing Tokyo on the globe and connecting: the map steps back and the route rises from Athens to Tokyo. The purple line says that it is a simulation.">

</div>

> [!WARNING]
> **Cave VPN does not protect you yet.** There is no release. Do not rely on it for privacy or safety until the [status](#status) below says that your system is verified.

## Why

With most VPN services you trust one company with everything you do online. With plain WireGuard you trust nobody else, but you are alone with text files, DNS leaks and firewall rules.

Cave VPN is for the place between. You bring the exit: a small server that you rent, a computer of yours somewhere else, or a WireGuard file from a provider you trust. The app does the difficult part and shows you what it did.

## What you get

| | |
|---|---|
| **One button** | Connect, disconnect or pause. The map and the list offer the same places, in English and Greek. |
| **A block that holds** | On Linux, strict mode lets nothing out before the tunnel is up, when it drops, after a crash or while the computer starts. It is offered only [where a system can hold it](docs/adapter-conformance.md), which leaves out macOS. Two small gaps are known, and the [quick start](docs/en/quickstart.md#two-ways-to-be-protected) names them. |
| **Proof instead of promises** | Tunnel, DNS, IPv6, address and block are checked one by one. A check that runs out stops being green by itself. |
| **Filters on your computer** | Ads and trackers are stopped by name, also without a VPN. On macOS and Windows this has run only on hosted machines. For phishing and malware you first choose a list to download. "Why is it blocked?" names the list and the rule. |
| **Speed with and without the VPN** | Download, upload and response time through each exit, beside the ones of your line without a VPN. You choose the server, and nothing is measured until you press the button. |
| **A gateway at home, if you want one** | Groups for family, guests and TV, each with its own rules. A device joins with a key that never leaves it. |
| **A way back** | A change to a running connection shows its effect first and is undone if you do not confirm it. `cavevpn recover` works without the app and without the Internet. |
| **Nothing is sent to us** | There is no address it could go to. Measurements stay on your computer, and the history is off until you turn it on. |

<table>
<tr>
<td width="33%"><img src="docs/images/window.webp" alt="The main window with an active connection"></td>
<td width="33%"><img src="docs/images/filters.webp" alt="The page for DNS filters in light colors"></td>
<td width="33%"><img src="docs/images/metrics.webp" alt="The page with measurements"></td>
</tr>
</table>

## Look at it in two minutes

You need git, [Node.js](https://nodejs.org) 22 or later, [pnpm](https://pnpm.io) (`npm install -g pnpm@12`) and Python 3.9 or later. This opens the finished app in your browser, with made-up data, and nothing on your computer changes:

```bash
git clone https://github.com/train-cell/cavevpn.git
cd cavevpn
pnpm install --frozen-lockfile
python3 tools/task.py demo
```

With [Rust](https://rustup.rs) you can also make a program with an icon of it, in the folder `dist`. The first time takes some minutes, because it builds its own tool:

```bash
python3 tools/task.py demo-app
```

To install the real one, follow the [quick start](docs/en/quickstart.md). For an address in another country you also need a server there. The guide for [an exit of your own](docs/en/exit.md) sets it up step by step.

## Is it for you?

| | A VPN service | Cave VPN |
|---|---|---|
| Who runs the exit | A company | You, or a provider you choose |
| Account and subscription | Usually | None. A rented server or a provider may cost money. |
| Countries | Many, ready to use | Only where you have an exit |
| Who shares your address | Many customers | Often nobody, so it hides you less in a crowd |
| Who sees where you go | The service | Whoever runs your exit. Your DNS provider sees the names you look up |
| What the app does | Often closed source | All of it is in this repository, with its tests |
| Checked by outsiders | Some services are | Not yet |
| Phones | Yes | Only inside your home, as devices of a home gateway, with the WireGuard app |

It is not an anonymity network, not a tool against censorship, and it does not get around the rules of streaming services.

## Status

| System | State |
|---|---|
| Linux on ARM | Real tunnels, firewall, DNS and packages are tested in a lab of containers |
| Linux on Intel and AMD | The same labs pass on a hosted computer: the network, the service, the home gateway, and the installed packages on Ubuntu and Fedora |
| macOS on Apple silicon and Intel | Early. The package has run on hosted Macs, with macOS 26 and macOS 15 on Apple silicon and with macOS 15 on Intel. Nothing left beside the tunnel, also when the exit died. Nobody has tried macOS 14, an ordinary Mac, sleep or Wi-Fi yet, so do not use it on a Mac that you need |
| Windows | Early. The installer with the window, the guard and the tunnel have run on a hosted Windows Server 2025. One press on Connect in the window connected, and nothing left beside the tunnel, also when the exit died. You add the driver of the WireGuard project yourself. Nobody has tried Windows 11, sleep or Wi-Fi yet |

The [feature matrix](docs/feature-matrix.md) names, for each feature, the test that proves it and the system it ran on.

## How it works

```mermaid
flowchart LR
  subgraph computer [Your computer]
    window["Window<br/>no network rights"] -->|local socket| service["Service<br/>tunnel, DNS, firewall"]
    service --> filters["Names<br/>filters, encrypted DNS"]
  end
  service ==>|WireGuard| exit["Your exit"] --> internet((Internet))
  service -.->|"optional: WireGuard"| gateway["Gateway at home"] -.->|WireGuard| exit
```

The window can only ask. The service decides, writes every step down before it takes it, and reports what it has checked.

| Part | Made with | What it does |
|---|---|---|
| `apps/desktop` | Tauri 2, Rust, React, Three.js | The window, the tray and the globe |
| `cmd/cavevpn-agent` | Go | The service that owns tunnel, DNS and firewall |
| `cmd/gatewayd`, `cmd/net-helper`, `cmd/cavectl` | Go | The optional home gateway and your own exit server, on Linux |
| `apps/admin-web` | React | The panel of the gateway. It opens on the gateway itself, or in the app through SSH |
| `packages/contracts` | JSON Schema | The messages that all parts share |

Read more in the [architecture record](docs/adr/0001-architecture.md) and in the [map of all documents](docs/README.md).

## Join in

You do not have to write code. These help the most right now:

- **Try it on a computer that we do not have:** Windows 11, an Intel or AMD computer with Linux, or a Mac that you can spare for tests. Use a computer that you do not need. For Mac and Windows [there is a page](docs/en/testers.md) from the build to the removal.
- **Use it with a screen reader** or with the keyboard alone and tell us where you got stuck.
- **Look for a leak.** The lab shows packets on the wire outside the computer, and [this guide](docs/en/verify.md) shows how to repeat every test.
- **Read a text** in the app or in the documents and tell us what you did not understand.
- **Take something from the [roadmap](ROADMAP.md)**, such as a second protocol or a browser extension.

[Open an issue](https://github.com/train-cell/cavevpn/issues/new/choose) before a large change, so nobody works for nothing. [CONTRIBUTING.md](CONTRIBUTING.md) explains the first steps, and everybody follows the [Code of Conduct](CODE_OF_CONDUCT.md). You can write in English or in Greek.

To build and test everything you also need Go and Rust, and Docker for the lab. The lab changes no DNS, firewall or VPN setting of your computer. On Linux it needs [two commands first](docs/en/verify.md#on-a-linux-computer):

```bash
python3 tools/task.py doctor
```

```bash
python3 tools/task.py test
```

**Found a security problem?** Please do not open an issue. [SECURITY.md](SECURITY.md) says how to report it privately.

## License

[Apache License 2.0](LICENSE). The licenses of everything that ships with it are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The map is made from [Natural Earth](https://www.naturalearthdata.com).

WireGuard is a registered trademark of Jason A. Donenfeld. This project is not connected with WireGuard or with any VPN service.
