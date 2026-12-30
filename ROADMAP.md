# Roadmap

None of this is in the first version, and the app does not show or promise it. Where each idea was seen, and what has to come first, is in the [feature matrix](docs/feature-matrix.md#later).

## Before a first release

- **Windows 11.** The installer and the window have run only on a hosted Windows Server 2025.
- **An ordinary Mac**, with sleep and Wi-Fi.
- **An exit server that is really rented**, in another country.
- **Signatures** for macOS and Windows, and a key for updates.

## Later

- **Phones.** Android and iOS need apps of their own on top of the VPN service of each system. Until then the app of WireGuard works with a gateway. It scans a QR code, and nobody types a key.
- **Split tunneling.** Chosen programs outside the tunnel, or only chosen ones inside. It needs leak tests of its own, because every exception is a way out.
- **Virtual machines on Windows.** The block does not hold them yet. Windows 11 has a firewall of its own for Hyper-V and WSL 2 that could.
- **Windows on ARM and more Linux distributions.** Only after tests on real computers with them.
- **Start a program after connecting**, with the rights of the person and never as administrator.
- **Protection against quantum computers.** Only with a published method that both ends speak. A preshared key is not the same.
- **A browser extension** that shows what WebRTC gives away and has rules for single websites, with as few permissions as possible and a security review of its own.
- **A second protocol**, such as OpenVPN, once it passes the same leak tests as WireGuard.
- **TVs and routers.** A gateway chosen for each device, or a separate Wi-Fi network for them. Never by taking over the whole home network.
- **Mesh networks** such as Headscale or NetBird, as an option, without opening a port at home.
- **A review by somebody outside the project.** Nobody has done one yet.

## Not planned

| What | Why not |
|---|---|
| Servers run by this project, or addresses that keep changing | You bring an exit of your own. That is the idea of the project |
| Protection of an exit against floods of traffic (DDoS) | Only the network in front of a server can do that. Some providers include it |
| Dark web monitoring and identity services | You would have to give somebody your addresses and accounts |
| An antivirus, a password manager, cloud backup | They need your files and passwords, which do not belong in a program that changes the network |
| Hiding that a VPN is used, or a false GPS position | WireGuard can be recognized, and we do not promise otherwise. A false position protects no traffic |
| Ports that open your computer to the Internet | Nothing can reach you through the exit, and that stays so |
| Servers without disks, protocols of one company | On a rented server nobody can promise the first. Nobody else can check the second |
