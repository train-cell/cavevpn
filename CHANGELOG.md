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
- Disposable container lab for WireGuard, nftables and Unbound tests.
- Measurements of the running connection that never leave the computer: traffic, latency, DNS questions, health checks and the agent's own use. History is off until you turn it on and stays under 32 MiB. You can stop it and delete it separately. A diagnostics report is shown in full before you save it.
- Updates that are signed, installed next to the running version and taken back when they do not work. They stay off until the project has a signing key.
- Third-party notices now carry the full licence texts and copyright lines, read from the locked sources. A check fails when a dependency brings a licence that is not allowed, and another one searches the finished packages for build tools that must stay behind.

- Admin panel of the gateway in Greek and English: where each group goes out, devices and invitations, paths and exits, filters and exceptions, local access, activity, settings and backups. Every change shows its effect first and waits for a confirmation with the gateway's own countdown. It works by keyboard and screen reader, in light, dark and high contrast colours.
- Linux: a resolver of our own, Unbound 1.26.3 with OpenSSL 3.5.10, built from Debian's sources. The packages do not touch the DNS service of the system. Its security updates come with Cave VPN.
- Somebody who may not use the service yet sees the line an administrator has to run, and gets in by itself afterwards.

### Changed
- The project is now called Cave VPN.
- The guard no longer lets all ICMP and ICMPv6 through. Only what finding neighbours needs may pass.

### Removed
- `cavevpn-linux-agent` and the old adapters, which ran `wg`, `ip`, `nft`, `pfctl` and a Windows helper as separate programs.
- The Windows helper that reported a guard without adding a single filter.
