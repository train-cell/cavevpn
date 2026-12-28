# Contributing to Cave VPN

Thank you for your interest in contributing! Cave VPN prioritizes verifiable security, honest status reporting, and offline-first privacy.

## Development Workflow
1. Verify your toolchain and host guard (read-only):
   ```bash
   python3 tools/task.py doctor
   python3 tools/task.py bootstrap
   ```
2. Make changes inside the appropriate workspace module (`crates/`, `internal/`, `cmd/`, `packages/`, `apps/`, `deploy/`, `docs/`).
3. **Never touch host networking during tests**: run all real WireGuard/`nftables`/Unbound tests inside the disposable isolated Docker/OrbStack lab:
   ```bash
   python3 tools/task.py lab-up && python3 tools/task.py lab-test && python3 tools/task.py lab-down
   ```
4. Run the full verification suite before opening a PR:
   ```bash
   python3 tools/task.py test
   python3 tools/task.py test-ui
   python3 tools/secret_scan.py
   python3 tools/gen_sbom.py --check
   ```

## Commits and pull requests
- Work on a branch and keep each pull request to one topic.
- Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/): `type(scope): summary`, for example `fix(agent): keep the guard when the tunnel drops`. Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`.
- Say why in the body when the diff does not make it obvious. Add user-visible changes to `CHANGELOG.md` under "Unreleased".
- By contributing you agree that your work is licensed under Apache-2.0.

## Hard Engineering Rules
- **No fabricated passes**: Never hardcode `Verify() -> true` or mark platform targets verified without running on that platform.
- **No weakening security defaults**: Keep CSP strict (no `unsafe-eval`, no remote script/style/font CDNs), keep `gatewayd` loopback-only, and keep WireGuard config hook rejection (`PreUp`/`PostUp`) enabled.
- **No telemetry or external assets**: All UI assets (fonts, atlas packs, icons) must be bundled locally.
- **Every bug or security fix requires a regression test**.
