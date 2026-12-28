#!/usr/bin/env bash
# Tests the real app on a private X display with its own session bus. Meant
# for a container or CI. Further arguments go to e2e.py.
#
#   PROFILE=debug      quick to build, the default
#   PROFILE=release    optimised, but still takes a test agent
#   PROFILE=released   exactly what people get; needs root
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TARGET="${CARGO_TARGET_DIR:-$ROOT/target}"
PROFILE="${PROFILE:-debug}"
FLAGS=(--features cavevpn-desktop-shell/dev-agent)
FOLDER="$PROFILE"
case "$PROFILE" in
  release) FLAGS+=(--release) ;;
  released) FLAGS=(--release); FOLDER=release; set -- --released "$@" ;;
esac

cd "$ROOT"
TAURI_CONFIG='{"build":{"frontendDist":"tests/probe"}}' \
  cargo build --locked -q -p cavevpn-desktop-shell -p cavevpn-test-agent "${FLAGS[@]}"

export LANG=C.UTF-8 GTK_USE_PORTAL=0 NO_AT_BRIDGE=1

# Xvfb picks a free display and writes its number to the pipe.
display="$(mktemp -u)"
mkfifo "$display"
Xvfb -screen 0 1440x900x24 -nolisten tcp -displayfd 3 3>"$display" 2>/dev/null &
screen=$!
trap 'kill "$screen"; rm -f "$display"' EXIT
DISPLAY=":$(head -n 1 "$display")"
export DISPLAY

dbus-run-session -- bash -c '
  openbox & sleep 0.5
  python3 "$0/apps/desktop/src-tauri/tests/e2e.py" "$1/cave-vpn" "$1/cavevpn-test-agent" "${@:2}"
  result=$?
  kill %1
  exit "$result"
' "$ROOT" "$TARGET/$FOLDER" "$@"
