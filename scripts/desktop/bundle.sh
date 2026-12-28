#!/usr/bin/env bash
# Builds the desktop app for this system and checks the finished program.
# Usage: scripts/desktop/bundle.sh OUTPUT_FOLDER [app|dmg|deb|rpm|nsis ...]
#
# The packages are not signed with a developer certificate and are never
# published from here.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${1:?output folder}"
shift
TARGET="${CARGO_TARGET_DIR:-$ROOT/target}"
CARGO_HOME="${CARGO_HOME:-$HOME/.cargo}"
if [ $# -eq 0 ]; then
  case "$(uname -s)" in
    Darwin) set -- app ;;
    Linux) set -- deb rpm ;;
    *) set -- nsis ;;
  esac
fi

[ -f "$ROOT/apps/desktop/dist/index.html" ] || (cd "$ROOT" && pnpm -r build)
CLI="$("$ROOT/scripts/desktop/tools.sh")"

# Source paths end up in panic messages. They would name the person who built
# the package.
export RUSTFLAGS="${RUSTFLAGS:-} --remap-path-prefix=$CARGO_HOME=/cargo --remap-path-prefix=$ROOT=/src"

cd "$ROOT/apps/desktop/src-tauri"
"$CLI" build --ci --bundles "$(IFS=,; echo "$*")" -- --locked

program="$TARGET/release/cave-vpn"
[ -f "$program" ] || program="$program.exe"
python3 "$ROOT/scripts/desktop/check_release.py" "$program"
python3 "$ROOT/tools/shipped_check.py" "$program"

mkdir -p "$OUT"
for kind in "$@"; do
  case "$kind" in
    app) folder=macos; pattern='*.app' ;;
    *) folder="$kind"; pattern="*.$kind"; [ "$kind" = nsis ] && pattern='*.exe' ;;
  esac
  find "$TARGET/release/bundle/$folder" -maxdepth 1 -name "$pattern" -exec cp -R {} "$OUT/" \;
done
ls "$OUT"
