# Making a release

There has been no release yet. A release needs a person who holds the signing keys, so no workflow makes one, and no workflow can: they only read.

## What must be true first

`python3 tools/release_check.py` says what is missing. It looks at the packages in `dist/` and refuses while one of them is unsigned, was built from another commit, or was not tried on a real computer with every system it is for. A package that is built again has to be tried again, because a trial belongs to the hash of one file.

The lab counts as a lab. It shares one kernel and has no screen, no Wi-Fi and no sleep.

## Steps

1. Give the version in `package.json`, `Cargo.toml` and `apps/desktop/src-tauri/tauri.conf.json`. Run `cargo update --workspace --offline`, so that `Cargo.lock` has it too: the builds refuse a lock file that does not fit. Then turn "Unreleased" in `CHANGELOG.md` into a section with that version and the date.
2. Run everything from a clean clone:
   ```bash
   python3 tools/task.py verify
   ```
3. Build all packages from that commit, on the systems that can build them:
   ```bash
   scripts/package.sh linux-desktop-arm64
   scripts/package.sh linux-desktop-x64
   scripts/package.sh linux-arm64
   scripts/package.sh linux-x64
   ```
   The packages for macOS are built on macOS, each on a Mac with that processor: `scripts/package.sh macos-arm64` and `scripts/package.sh macos-x64`. The service for Windows is built anywhere, with `scripts/package.sh windows-x64`. The installer with the window is then made from it on Windows, with `scripts/desktop/windows/installer.sh`. The head of that script shows the two commands.
4. Try the Linux packages in the lab and write the result down:
   ```bash
   python3 scripts/desktop/linux/lab/lab.py up dist
   python3 scripts/desktop/linux/lab/lab.py test --record dist/results.json
   python3 scripts/desktop/linux/lab/lab.py down
   ```
5. Try each package on a real computer, by [the guide for checking it yourself](docs/en/verify.md). Add a line for each to `dist/results.json`, with `"where": "computer"`. The head of `tools/release_check.py` shows the form.
6. Sign the packages. The update manifest is signed with a key of its own, on a computer without the Internet. See [updates](docs/updates.md).
7. Run `python3 tools/release_check.py` again. Only when it says "Ready", tag the commit and publish the packages together with `SHA256SUMS.txt`, `THIRD_PARTY_NOTICES.md` and the results.

If something was published by mistake or turns out to be unsafe, do not replace the files. Take the release back, say why in `CHANGELOG.md`, and publish a new version.
