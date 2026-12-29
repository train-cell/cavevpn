# Cave VPN

A self-hosted WireGuard VPN with local DNS filtering, a desktop app and an offline globe. You bring the exits: your home gateway, your own server, or a WireGuard profile from a provider you trust.

![The main window with the globe, the places and the checks of the connection, in the demo](docs/images/window.png)

<details>
<summary>Another page, in light colours</summary>

![The page for DNS filters, in the demo](docs/images/filters.png)

</details>

**Start here:** [English](docs/en/quickstart.md) · [Ελληνικά](docs/el/quickstart.md)

| Guide | |
|---|---|
| DNS and local filters | [English](docs/en/dns.md) · [Ελληνικά](docs/el/dns.md) |
| Your own exit server | [English](docs/en/exit.md) · [Ελληνικά](docs/el/exit.md) |
| A gateway at home | [English](docs/en/gateway.md) · [Ελληνικά](docs/el/gateway.md) |
| Check it yourself | [English](docs/en/verify.md) · [Ελληνικά](docs/el/verify.md) |

> [!WARNING]
> **Cave VPN is under active development and does not protect you yet.** There is no release. Do not rely on it for privacy or safety until the support table below says a platform is verified.

## What it is

- **Yours.** No account, no central server, no telemetry. Every installation creates its own keys.
- **Honest about its state.** The app shows "protected" only after it has checked the tunnel, DNS and firewall. A declared country is never presented as proof of where a server is.
- **Fail-closed.** In strict mode, traffic is blocked before the tunnel starts and stays blocked if it drops.

It is not a commercial VPN network, an anonymity network or a censorship-circumvention tool.

## Status

| Target | Status |
|---|---|
| Linux (desktop, gateway, exit) | In development, tested in the container lab |
| macOS arm64 | In development, not verified on a real machine |
| Windows 11 x64 | In development, not verified on a real machine |

## How it fits together

| Part | Stack | Role |
|---|---|---|
| `apps/desktop` | Tauri 2, React, Rust | The app window. Has no network privileges. |
| `cmd/cavevpn-agent` | Go | Privileged service that owns the tunnel, DNS and firewall. |
| `cmd/gatewayd`, `cmd/net-helper`, `cmd/cavectl` | Go | Optional home gateway and personal exit server on Linux. |
| `apps/admin-web` | React | Gateway administration, on loopback only. |
| `packages/contracts` | JSON Schema | Messages shared by every part. |

What each feature does, where it was proven and where not yet is in the [feature matrix](docs/feature-matrix.md) ([Ελληνικά](docs/el/feature-matrix.md)).

See [the architecture record](docs/adr/0001-architecture.md) for trust boundaries and the threat model.

## Look at it without risk

```bash
pnpm install --frozen-lockfile
python3 tools/task.py demo
```

This opens the finished app with made-up data. It says so on every page, and nothing on your computer changes.

## Build and test

You need Go, Rust, Node.js 22+, pnpm and Python 3.9+. The network lab also needs Docker.

```bash
python3 tools/task.py doctor
```

```bash
pnpm install --frozen-lockfile
```

```bash
python3 tools/task.py test
```

Network tests run only inside the disposable lab. They never touch the network settings of your computer.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and the [Code of Conduct](CODE_OF_CONDUCT.md). Report security problems privately, as described in [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE). Third-party components are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
