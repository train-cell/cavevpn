# Documents

Ελληνικά: [docs/el/README.md](el/README.md)

There is no release yet. What has been proven, and on which system, is in the [feature matrix](feature-matrix.md).

## You want to use Cave VPN

| Document | What it tells you |
|---|---|
| [Quick start](en/quickstart.md) | Look at the app without risk, install it, connect, and remove it again |
| [Try it on a Mac or on Windows](en/testers.md) | For testers: how to build, install and remove it there, and what nobody has tried |
| [When it does not work](en/trouble.md) | From what the window says to what you do: wait, try again, disconnect or recover |
| [Everyday use](en/everyday.md) | A film evening, unknown Wi-Fi, trying a filter, changing a key, looking after it |
| [DNS and local filters](en/dns.md) | What the filters block, what they cannot do, and what to do when names fail |
| [Measurements and privacy](telemetry.md) | Which numbers stay on your computer, for how long, and which calls go out |
| [Updates](updates.md) | How an update is checked and installed, and how the old version comes back |
| [Performance](en/performance.md) | Speed, delay, memory and a video of 30 minutes, with what was not measured |
| [Feature matrix](feature-matrix.md) | Every feature, and the test that proved it |

## You want to run a gateway or an exit server

| Document | What it tells you |
|---|---|
| [Set up a home gateway](en/gateway.md) | From an empty machine to the first device, with backup, update and removal |
| [Set up your own exit server](en/exit.md) | From a rented server to the file that the app imports |
| [The package on a Linux server](../deploy/linux/README.md) | How it is installed and removed, its commands, and what runs with which rights |
| [The package as an exit](../deploy/exit/README.md) | In short: which ports are open on an exit, and what it does not hide |
| [ADR-0007](adr/0007-gateway-channel.md) | Who may administer a gateway, where it listens, and how a change goes back by itself |

## You want to check it or change the code

Start with [CONTRIBUTING.md](../CONTRIBUTING.md). Report a security problem as [SECURITY.md](../SECURITY.md) says, not in a public issue.

| Document | What it tells you |
|---|---|
| [How to check Cave VPN](en/verify.md) | The commands that test everything, with and without the lab |
| [ADR-0001: Architecture](adr/0001-architecture.md) | The parts, what each one may do, and the threats. Read this first. |
| [ADR-0002: macOS](adr/0002-macos-path.md) | The tunnel and the guard with `utun` and PF |
| [ADR-0003: WireGuard](adr/0003-wireguard-library.md) | Which WireGuard runs on which system |
| [ADR-0004: Windows](adr/0004-windows-wfp.md) | The guard with the Windows Filtering Platform |
| [ADR-0005: Resolver](adr/0005-desktop-resolver.md) | Why a small relay stands in front of Unbound, with measurements |
| [ADR-0006: Filter lists](adr/0006-filter-lists.md) | Where the lists come from, and their licenses |
| [Adapter conformance](adapter-conformance.md) | What each system adapter does, and what has been proven |
| [Local channel](ipc.md) | The protocol between the app and the service, with all reason codes |
| [Build matrix](build-matrix.md) | What is built for which system, and with which tools |
| [The network lab](lab-topology.md) | How leaks are measured in containers |
| [Making a release](../RELEASING.md) | What must be true before a version is published |
| [Roadmap](../ROADMAP.md) | What may come later, and what will not |
