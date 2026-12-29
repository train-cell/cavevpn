#!/usr/bin/env bash
# Builds the demo as a program with an icon of its own, for this system.
# Usage: scripts/desktop/demo-app.sh OUTPUT_FOLDER [app|deb|nsis]
#
# It shows the finished interface with made-up data and cannot reach the
# service. It is for looking around, is not signed and is not part of a release.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${1:?output folder}"
TARGET="${CARGO_TARGET_DIR:-$ROOT/target}"
CARGO_HOME="${CARGO_HOME:-$HOME/.cargo}"
case "${2:-$(uname -s)}" in
  app | Darwin) kind=app; folder=macos; pattern='Cave VPN Demo.app' ;;
  deb | Linux) kind=deb; folder=deb; pattern='*Demo*.deb' ;;
  *) kind=nsis; folder=nsis; pattern='*Demo*.exe' ;;
esac

(cd "$ROOT" && pnpm --filter '@cavevpn/desktop^...' build && pnpm --filter @cavevpn/desktop build:demo)
CLI="$("$ROOT/scripts/desktop/tools.sh")"
export RUSTFLAGS="${RUSTFLAGS:-} --remap-path-prefix=$CARGO_HOME=/cargo --remap-path-prefix=$ROOT=/src"

(cd "$ROOT/apps/desktop/demo-app" && "$CLI" build --ci --bundles "$kind" -- --locked)

mkdir -p "$OUT"
# A copy over an older app would mix the files of both.
[ "$kind" != app ] || rm -rf "$OUT/$pattern"
find "$TARGET/release/bundle/$folder" -maxdepth 1 -name "$pattern" -exec cp -R {} "$OUT/" \;
find "$OUT" -maxdepth 1 -name "$pattern"
