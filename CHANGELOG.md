# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Desktop app with a real window, a tray icon that shows the state at a glance, and one notification per problem. It opens with the last known state marked as not confirmed, survives a restart of the service, and never changes the VPN when it closes.
- A new interface in Greek and English, in dark, light and high contrast colours. The main window says in words and signs what is protected right now, and it shows nothing green that the service has not confirmed. When the service does not answer, it says that it cannot confirm the protection.
- Connecting to the last or preferred exit takes one press from the start of the app. Choosing another exit first shows both, the active one and the chosen one.
- A globe with 250 countries and territories and 5,508 cities that works without the Internet, with a flat map and a list that offer the same. Places are found in Greek and English, with or without accents. It draws only when something changes.
- Pages for profiles, filters, firewall, devices and gateway, measurements, recovery, settings and help. A change of protection shows its effect before it is applied and goes back by itself when nobody confirms it.
- Joining a home gateway and managing its devices from the app. The gateway asks for the password again before a critical action, and the app never stores it.
- Everything works by keyboard and screen reader, at 400% zoom, with reduced motion and with the colours of the system.
- A demo build that plays every state without touching the network. It always says that it is a simulation, and its code cannot get into a release.
- Strict and combined protection are offered only on a computer that can keep them. Elsewhere the app says why, also before connecting with a profile that asks for them, and never chooses something weaker by itself.
- Libraries for WireGuard profile parsing, policy rendering, DNS rules, SQLite storage, recovery journal and gateway enrollment, with unit tests.
- Versioned JSON Schema contracts shared by Rust, Go and TypeScript.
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

### Changed
- The project is now called Cave VPN.
- The guard no longer lets all ICMP and ICMPv6 through. Only what finding neighbours needs may pass.
- Text for a reason code comes from one table, so the app, the recovery program and the documentation say the same.

### Removed
- The first interface, whose states, exits and measurements were fixed examples.
- `cavevpn-linux-agent` and the old adapters, which ran `wg`, `ip`, `nft`, `pfctl` and a Windows helper as separate programs.
- The Windows helper that reported a guard without adding a single filter.
