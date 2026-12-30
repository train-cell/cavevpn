#!/usr/bin/env bash
# Builds the desktop app for this system and checks the finished program.
# Usage: scripts/desktop/bundle.sh OUTPUT_FOLDER [app|dmg|deb|rpm|nsis ...]
#
# The packages are not signed with a developer certificate and are never
# published from here. The Linux ones also carry the service. Build those with
# scripts/desktop/linux/build.sh, which uses the oldest system they run on. The
# one for Windows does too: scripts/desktop/windows/installer.sh.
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

# Always fresh. In a container without pnpm, whoever started it did that.
[ -n "${CAVEVPN_CHECK_LATER:-}" ] || (cd "$ROOT" && pnpm --filter @cavevpn/desktop... build)
CLI="$("$ROOT/scripts/desktop/tools.sh")"

# Source paths end up in panic messages. They would name the person who built
# the package.
cargo_home="$CARGO_HOME" root="$ROOT" python=python3
if command -v cygpath >/dev/null; then
  # The compiler writes them as Windows does, and the bash of Git must not turn
  # the new names into folders of its own.
  cargo_home="$(cygpath -w "$CARGO_HOME")" root="$(cygpath -w "$ROOT")"
  export MSYS2_ENV_CONV_EXCL=RUSTFLAGS
  # "python3" can be the stub that only opens the shop of Microsoft.
  python3 -c '' 2>/dev/null || python=python
fi
export RUSTFLAGS="${RUSTFLAGS:-} --remap-path-prefix=$cargo_home=/cargo --remap-path-prefix=$root=/src"

linux=()
bundles=(--bundles "$(IFS=,; echo "$*")")
if [ "$(uname -s)" = Linux ]; then
  for kind in "$@"; do linux+=("--$kind"); done
  bundles=(--no-bundle)
  : "${CAVEVPN_UNBOUND:?the program that scripts/desktop/unbound/build.sh made}"
fi

cd "$ROOT/apps/desktop/src-tauri"
"$CLI" build --ci "${bundles[@]}" -- --locked

program="$TARGET/release/cave-vpn"
# The other way round would not do: the bash of Git finds "cave-vpn" when only
# "cave-vpn.exe" is there.
[ ! -f "$program.exe" ] || program="$program.exe"
"$python" "$ROOT/scripts/desktop/check_release.py" "$program" "$ROOT/apps/desktop/dist"
if [ -n "${CAVEVPN_CHECK_LATER:-}" ]; then
  # Inside a container without pnpm. Whoever started it checks this copy.
  cp "$program" "$CAVEVPN_CHECK_LATER"
else
  "$python" "$ROOT/tools/shipped_check.py" "$program"
fi

mkdir -p "$OUT"
if [ ${#linux[@]} -gt 0 ]; then
  python3 "$ROOT/scripts/desktop/linux/package.py" --out "$OUT" --app "$program" --unbound "$CAVEVPN_UNBOUND" "${linux[@]}"
  exit
fi
for kind in "$@"; do
  case "$kind" in
    app) folder=macos; pattern='*.app' ;;
    *) folder="$kind"; pattern="*.$kind"; [ "$kind" = nsis ] && pattern='*.exe' ;;
  esac
  find "$TARGET/release/bundle/$folder" -maxdepth 1 -name "$pattern" -exec cp -R {} "$OUT/" \;
done
ls "$OUT"
