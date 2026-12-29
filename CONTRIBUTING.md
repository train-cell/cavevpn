# Contributing to Cave VPN

Thank you for being here. Every kind of help counts: a test on your computer, a text that is easier to read, a bug report, or code. You can write to us in English or Greek.

## Where to start

| You want to | Go to |
|---|---|
| Try it and tell us how it went | [I tried it on my computer](https://github.com/train-cell/cavevpn/issues/new?template=tried_it.yml) |
| Report a bug | [Bug report](https://github.com/train-cell/cavevpn/issues/new?template=bug_report.yml) |
| Suggest something | [Feature request](https://github.com/train-cell/cavevpn/issues/new?template=feature_request.yml), after a look at the [roadmap](ROADMAP.md) |
| Report a security problem | [SECURITY.md](SECURITY.md), never an issue |
| Understand the code | The [map of all documents](docs/README.md) |

The easiest way into the code is the interface: `python3 tools/task.py demo` needs no Docker, no server and no rights on your computer. For a small fix just open a pull request. Before a large change open an issue first, so that nobody works for nothing.

## What you need
Go, Rust, Node with pnpm (through Corepack) and Python 3.9 or newer. Docker is needed only for the lab. On Debian or Ubuntu the desktop window also needs:
```bash
sudo apt-get install libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev
```

## Development Workflow
1. Verify your toolchain and host guard (read-only):
   ```bash
   python3 tools/task.py doctor
   python3 tools/task.py bootstrap
   ```
2. Make changes inside the appropriate workspace module (`crates/`, `internal/`, `cmd/`, `packages/`, `apps/`, `deploy/`, `docs/`). To see them in the app:
   ```bash
   python3 tools/task.py demo   # made-up data, needs no Docker
   python3 tools/task.py dev    # the real service in a lab, pages reload by themselves
   ```
   With `dev` the window shows a computer in a container. Your own computer is neither changed nor protected.
3. **Never touch host networking during tests**: run all real WireGuard/`nftables`/Unbound tests inside the disposable isolated Docker/OrbStack lab:
   ```bash
   python3 tools/task.py lab-up && python3 tools/task.py lab-test && python3 tools/task.py lab-down
   ```
4. Run the full verification suite before opening a PR:
   ```bash
   python3 tools/task.py test
   python3 tools/task.py test-ui
   python3 tools/secret_scan.py
   python3 tools/gen_sbom.py --check   # after pnpm install; a new dependency must have an allowed licence
   ```

## Commits and pull requests
- Work on a branch and keep each pull request to one topic.
- Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/): `type(scope): summary`, for example `fix(agent): keep the guard when the tunnel drops`. Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`.
- Say why in the body when the diff does not make it obvious. Add user-visible changes to `CHANGELOG.md` under "Unreleased".
- By contributing you agree that your work is licensed under Apache-2.0.

How a release is made is in [RELEASING.md](RELEASING.md).

## Rules that never bend
- **No fabricated passes**: Never hardcode `Verify() -> true` or mark platform targets verified without running on that platform.
- **No weakening security defaults**: Keep CSP strict (no `unsafe-eval`, no remote script/style/font CDNs), keep `gatewayd` loopback-only, and keep WireGuard config hook rejection (`PreUp`/`PostUp`) enabled.
- **Nothing leaves the computer**: Measurements stay in the local database and are never sent anywhere. All UI assets (fonts, atlas packs, icons) must be bundled locally.
- **Every bug or security fix requires a regression test**.
