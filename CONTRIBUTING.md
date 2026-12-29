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

The easiest way into the code is the interface: after `pnpm install --frozen-lockfile`, `python3 tools/task.py demo` needs no Docker, no server and no rights on your computer. For a small fix just open a pull request. Before a large change open an issue first, so that nobody works for nothing.

## What you need
Go, Rust, Node 22 or newer with pnpm 12 (`npm install -g pnpm@12`) and Python 3.9 or newer. Docker is needed only for the lab. On Debian or Ubuntu the desktop window also needs:
```bash
sudo apt-get install libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev
```

## How to work on it
1. See what your computer has, get the locked libraries, then prepare the folder. `bootstrap` writes only inside it:
   ```bash
   python3 tools/task.py doctor
   pnpm install --frozen-lockfile
   python3 tools/task.py bootstrap
   ```
2. Make your change and look at it in the app:
   ```bash
   python3 tools/task.py demo   # made-up data, needs no Docker
   python3 tools/task.py dev    # the real service in a lab, pages reload by themselves
   ```
   With `dev` the window shows a computer in a container. Your own computer is neither changed nor protected.
3. **Tests never change the network of a computer that somebody uses.** Everything with a real tunnel, firewall or resolver runs in containers that are thrown away. On Linux the lab needs [two commands first](docs/en/verify.md#on-a-linux-computer):
   ```bash
   python3 tools/task.py lab-up && python3 tools/task.py lab-test && python3 tools/task.py lab-down
   ```
4. Before you open a pull request:
   ```bash
   python3 tools/task.py lint          # what the CI refuses first: format, vet, clippy, types
   python3 tools/task.py test
   python3 tools/task.py test-ui       # the pages in a browser
   python3 tools/secret_scan.py
   python3 tools/gen_sbom.py --check   # after pnpm install; a new dependency must have an allowed licence
   ```

   The browser tests need their browsers once: `pnpm --filter @cavevpn/desktop exec playwright install chromium webkit`. The recorded pictures belong to macOS, so other systems leave those tests out, as the CI does.

## Commits and pull requests
- Work on a branch and keep each pull request to one topic.
- Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/): `type(scope): summary`, for example `fix(agent): keep the guard when the tunnel drops`. Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`, `chore`.
- Say why in the body when the diff does not make it obvious. Add user-visible changes to `CHANGELOG.md` under "Unreleased".
- By contributing you agree that your work is licensed under Apache-2.0.

How a release is made is in [RELEASING.md](RELEASING.md).

## Rules that never bend
- **No fabricated passes**: Never hardcode `Verify() -> true` or mark platform targets verified without running on that platform.
- **No weakening security defaults**: Keep CSP strict (no `unsafe-eval`, no remote script/style/font CDNs), keep the administration of `gatewayd` on the gateway itself, and keep WireGuard config hook rejection (`PreUp`/`PostUp`) enabled.
- **Nothing leaves the computer**: Measurements stay in the local database and are never sent anywhere. All UI assets (fonts, atlas packs, icons) must be bundled locally.
- **Every bug or security fix requires a regression test**.
