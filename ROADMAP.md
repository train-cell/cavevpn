# Roadmap

None of this is in the first version, and the app does not show or promise it.

- **Phones.** Android and iOS need apps of their own on top of the VPN service of each system.
- **Windows on ARM and more Linux distributions.** Only after tests on real computers with them.
- **Virtual machines on Windows.** The block does not hold them yet. Windows 11 has a firewall of its own for Hyper-V and WSL 2 that could.
- **TVs and routers.** A gateway chosen for each device, or a separate Wi-Fi network for them. Never by taking over the whole home network.
- **A browser extension** that shows what WebRTC gives away, with as few permissions as possible and a security review of its own.
- **A second protocol**, such as OpenVPN, once it passes the same leak tests as WireGuard.
- **Mesh networks** such as Headscale or NetBird, as an option, without opening a port at home.

Not planned: an antivirus, a password manager, cloud backup, or servers run by this project.
