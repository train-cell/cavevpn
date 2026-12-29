# Contributing to Cave VPN

Thank you for your interest in contributing! Cave VPN prioritizes verifiable security, honest status reporting, and offline-first privacy.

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

## Hard Engineering Rules
- **No fabricated passes**: Never hardcode `Verify() -> true` or mark platform targets verified without running on that platform.
- **No weakening security defaults**: Keep CSP strict (no `unsafe-eval`, no remote script/style/font CDNs), keep `gatewayd` loopback-only, and keep WireGuard config hook rejection (`PreUp`/`PostUp`) enabled.
- **Nothing leaves the computer**: Measurements stay in the local database and are never sent anywhere. All UI assets (fonts, atlas packs, icons) must be bundled locally.
- **Every bug or security fix requires a regression test**.
