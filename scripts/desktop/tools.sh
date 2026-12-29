#!/usr/bin/env bash
# Prints the path of the pinned Tauri command line tool, installing it under
# target/tools the first time.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
VERSION=2.13.1
TOOLS="${CAVEVPN_TOOLS:-$ROOT/target/tools}"
CLI="$TOOLS/bin/cargo-tauri"

if ! "$CLI" --version 2>/dev/null | grep -qF "$VERSION"; then
  cargo install tauri-cli --version "$VERSION" --locked --root "$TOOLS" >&2
fi
echo "$CLI"
