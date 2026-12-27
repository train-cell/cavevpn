# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Libraries for WireGuard profile parsing, policy rendering, DNS rules, SQLite storage, recovery journal and gateway enrollment, with unit tests.
- Versioned JSON Schema contracts shared by Rust, Go and TypeScript.
- Offline globe with bundled Natural Earth data, in Greek and English.
- Linux: real tunnels, routes, resolver settings and a firewall guard, with NetworkManager or systemd-resolved. The guard survives a crash and loads before the network after a restart.
- Linux: a new tunnel is checked before applications may use it, and no packet of theirs leaves in the meantime.
- macOS: WireGuard inside the agent and a guard in a firewall anchor of its own. It has not been tested on a real Mac yet.
- Windows: a service, a tunnel through the signed WireGuard driver, and a guard in the Windows Filtering Platform that also holds while Windows starts. It has not been tested on a real computer yet.
- Keys are stored encrypted with a key of the operating system. A locked store is reported, and keys are never written in the clear.
- A lab that runs the real Linux adapter on Ubuntu and Fedora and captures packets on the provider's side.

### Changed
- The project is now called Cave VPN.
- The guard no longer lets all ICMP and ICMPv6 through. Only what finding neighbours needs may pass.

### Removed
- `cavevpn-linux-agent` and the old adapters, which only printed commands.
- The Windows helper that reported a guard without adding a single filter.
