#!/usr/bin/env bash
# The steps of .github/workflows/real-systems.yml for macOS.
#   macos.sh build            the test programs, which are never shipped
#   macos.sh run PACKAGE.pkg  the whole test, as administrator
#   macos.sh show             what was seen, for the log and the page of the run
set -euo pipefail

if [ "${GITHUB_ACTIONS:-}" != true ] || [ "${RUNNER_ENVIRONMENT:-}" != github-hosted ]; then
  echo "refused: this only runs on a hosted machine of GitHub that is thrown away afterwards (GITHUB_ACTIONS=true and RUNNER_ENVIRONMENT=github-hosted)" >&2
  exit 3
fi

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
TOOLS="$RUNNER_TEMP/tools"
OUT="$RUNNER_TEMP/results"

case "${1:-}" in
  build)
    mkdir -p "$TOOLS"
    go -C "$ROOT/tools/real-systems" build -o "$TOOLS/exit" ./exit
    go -C "$ROOT" build -o "$TOOLS/ask" ./tools/lab-engine/ask
    swiftc -O "$ROOT/tools/real-systems/apple.swift" -o "$TOOLS/apple"
    ;;
  run)
    sudo env PATH="$PATH" GITHUB_ACTIONS="$GITHUB_ACTIONS" RUNNER_ENVIRONMENT="$RUNNER_ENVIRONMENT" GITHUB_SHA="${GITHUB_SHA:-}" PYTHONDONTWRITEBYTECODE=1 \
      "$(command -v python3)" "$ROOT/tools/real-systems/macos.py" run --package "${2:?package}" --tools "$TOOLS" --out "$OUT" --user "$(id -un)"
    ;;
  show)
    [ -f "$OUT/summary.md" ] || { echo "nothing was tested"; exit 0; }
    cat "$OUT/summary.md" >> "$GITHUB_STEP_SUMMARY"
    cat "$OUT/log.txt"
    for f in "$OUT"/failed-*.txt "$OUT"/watchdog-fired.txt; do
      [ -f "$f" ] || continue
      echo "::group::${f##*/}"
      cat "$f"
      echo "::endgroup::"
    done
    ;;
  *)
    sed -n '3,5s/^# *//p' "$0" >&2
    exit 2
    ;;
esac
