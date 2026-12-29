# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added
- Desktop app with a real window, a tray icon that shows the state at a glance, and one notification per problem. It opens with the last known state marked as not confirmed, survives a restart of the service, and never changes the VPN when it closes.
- Libraries for WireGuard profile parsing, policy rendering, DNS rules, SQLite storage, recovery journal and gateway enrollment, with unit tests.
- Versioned JSON Schema contracts shared by Rust, Go and TypeScript.
- Offline globe with bundled Natural Earth data, in Greek and English.
- Disposable container lab for WireGuard, nftables and Unbound tests.
- Measurements of the running connection that never leave the computer: traffic, latency, DNS questions, health checks and the agent's own use. History is off until you turn it on and stays under 32 MiB. You can stop it and delete it separately. A diagnostics report is shown in full before you save it.
- Updates that are signed, installed next to the running version and taken back when they do not work. They stay off until the project has a signing key.
- Third-party notices now carry the full licence texts and copyright lines, read from the locked sources. A check fails when a dependency brings a licence that is not allowed, and another one searches the finished packages for build tools that must stay behind.

### Changed
- The project is now called Cave VPN.
