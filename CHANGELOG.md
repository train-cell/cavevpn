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
- Home gateway for Ubuntu and Debian. Each group of devices gets a path of its own, through the house or through an exit, with its own name service and filters. A path that fails stays closed and never falls back to the house. Installing the package changes nothing on the network of the machine.
- Your own exit server from the same package. The app shows the command, both sides compare a fingerprint, and the private key never leaves your computer.
- `cavectl` in Greek and English for both roles. Setup shows every change first and goes back by itself when it is not confirmed from a new SSH connection. `cavectl doctor` works without a network and says what to do.
- Devices join a gateway only after both sides compared their codes. A revoked key stops at once and is not accepted again.
- Join and manage a gateway from the app, over your own SSH. Tried on Linux, not yet on macOS. On Windows the app cannot open the panel.
- The name service of a gateway runs under an AppArmor profile of its own, and `cavectl doctor` says when the profile is missing.
- Guides for a gateway and an exit server, in Greek and English.
- Admin panel of the gateway in Greek and English: where each group goes out, devices and invitations, paths and exits, filters and exceptions, local access, activity, settings and backups. Every change shows its effect first and waits for a confirmation with the gateway's own countdown. It works by keyboard and screen reader, in light, dark and high contrast colours.

### Changed
- The project is now called Cave VPN.
- The guard no longer lets all ICMP and ICMPv6 through. Only what finding neighbours needs may pass.

### Removed
- `install-gateway.sh` and `install-exit.sh`. `cavectl setup` and `cavectl exit init` replace them.
- `cavevpn-linux-agent` and the old adapters, which ran `wg`, `ip`, `nft`, `pfctl` and a Windows helper as separate programs.
- The Windows helper that reported a guard without adding a single filter.
