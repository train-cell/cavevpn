# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Desktop app with a real window, a tray icon that shows the state at a glance, and one notification per problem. It opens with the last known state marked as not confirmed, survives a restart of the service, and never changes the VPN when it closes.
- Libraries for WireGuard profile parsing, policy rendering, DNS rules, SQLite storage, recovery journal and gateway enrollment, with unit tests.
- Versioned JSON Schema contracts shared by Rust, Go and TypeScript.
- Offline globe with bundled Natural Earth data, in Greek and English.
- Linux: real tunnels, routes, resolver settings and a firewall guard, with NetworkManager or systemd-resolved. The guard survives a crash and loads before the network after a restart.
- Linux: a new tunnel is checked before applications may use it, and no packet of theirs leaves in the meantime.
- macOS: WireGuard inside the agent and a guard in a firewall anchor of its own. It has not been tested on a real Mac yet.
- Windows: a service, a tunnel through the signed WireGuard driver, and a guard in the Windows Filtering Platform that also holds while Windows starts. It has not been tested on a real computer yet.
- macOS and Windows: only the person who installs Cave VPN may use the app at first, not everybody on the computer. When it is not clear who that is, nobody is let in and the installer prints the command.
- Keys are stored encrypted with a key of the operating system. A locked store is reported, and keys are never written in the clear.
- A lab that runs the real Linux adapter on Ubuntu and Fedora and captures packets on the provider's side.
- A background service that owns the connection. It writes down every change before making it, so after a crash at any step it knows what to undo or go on with. It says "protected" only after it checked the tunnel, the routes, DNS and the guard, and goes back to "checking" when a check gets old.
- `cavevpn doctor` shows what is in place, and `cavevpn recover` gives the network back. Both work without the app, without the service and without the Internet, in Greek and English.
- Local filters for ads, trackers, phishing, malware and your own names, answered on this computer. Other questions go encrypted to the DNS provider you choose. "Why blocked?" names the list and the rule without asking anybody.
- Filter lists you can download, with their source, licence and date. A damaged or shrunken list never replaces the one that works.
- Local filters work beside another DNS program on the same computer. If the port is taken, the app says so and changes nothing.
- WireGuard files can be checked before they are saved. Commands inside them are refused.
- Exits can be compared by the time of a real WireGuard handshake, measured only when you ask.
- Rules per network, exceptions for devices next to you that end by themselves, and changes that are taken back when you do not confirm them within 60 seconds.
- Every reason and every missing requirement has a text in both languages that says what is wrong and what helps.
- Disposable container lab for WireGuard, nftables and Unbound tests.
- Measurements of the running connection that never leave the computer: traffic, latency, DNS questions, health checks and the agent's own use. History is off until you turn it on and stays under 32 MiB. You can stop it and delete it separately. A diagnostics report is shown in full before you save it.
- Updates that are signed, installed next to the running version and taken back when they do not work. They stay off until the project has a signing key.
- Third-party notices now carry the full licence texts and copyright lines, read from the locked sources. A check fails when a dependency brings a licence that is not allowed, and another one searches the finished packages for build tools that must stay behind.

- Admin panel of the gateway in Greek and English: where each group goes out, devices and invitations, paths and exits, filters and exceptions, local access, activity, settings and backups. Every change shows its effect first and waits for a confirmation with the gateway's own countdown. It works by keyboard and screen reader, in light, dark and high contrast colours.
- Linux: a resolver of our own, Unbound 1.26.3 with OpenSSL 3.5.10, built from Debian's sources. The packages do not touch the DNS service of the system. Its security updates come with Cave VPN.
- Somebody who may not use the service yet sees the line an administrator has to run, and gets in by itself afterwards.

### Changed
- The project is now called Cave VPN.
- An exit that carries only one address family no longer looks as if it carried both. The check names the family that has not answered yet.
- An exit with two DNS servers works when one of them is silent.
- An exit that stops answering is noticed after about 15 seconds instead of up to a minute. This adds no traffic, and an idle tunnel is left alone.
- Local filters start in about half a second also where IPv6 leads nowhere.
- macOS and Windows: a trusted network is recognised also when its router answers late. Neither system announces that answer, so the service looks again.
- macOS: the service no longer takes the answers to its own questions about routes for changes of the network, which kept it busy without end.
- The guard no longer lets all ICMP and ICMPv6 through. Only what finding neighbours needs may pass.

### Fixed
- Linux: containers and virtual machines keep their connection while the VPN is on. They go out through the tunnel, the computer reaches them, and published ports work, without an exception. Before, not even two containers of the same Docker network reached each other. A bridge with a real card in it still counts as the local network.

### Security
- An exit can no longer open a connection to this computer. Before, it reached every program that listens on all addresses, such as a development server or a shared folder, also when the local network could not. This holds in every profile, for IPv4 and IPv6, and covers containers, virtual machines and the local network behind the computer. Answers still come in, and so do the messages that find the right packet size.
- Windows: the setup copies the programs to the program folder of Windows and the service runs only from there. Before, a service with every right ran from the folder it was unpacked in, where any program of the person could exchange it.

### Removed
- `cavevpn-linux-agent` and the old adapters, which ran `wg`, `ip`, `nft`, `pfctl` and a Windows helper as separate programs.
- The Windows helper that reported a guard without adding a single filter.
