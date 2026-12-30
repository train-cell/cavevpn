#!/usr/bin/env bash
# The steps of .github/workflows/real-systems.yml for Windows, in the bash of Git.
#   windows.sh build             the test programs, which are never shipped
#   windows.sh run PACKAGE.tar.gz|INSTALLER.exe [wireguard.dll] [phases ...]
#   windows.sh show              what was seen, for the log and the page of the run
set -euo pipefail

if [ "${GITHUB_ACTIONS:-}" != true ] || [ "${RUNNER_ENVIRONMENT:-}" != github-hosted ]; then
  echo "refused: this only runs on a hosted machine of GitHub that is thrown away afterwards (GITHUB_ACTIONS=true and RUNNER_ENVIRONMENT=github-hosted)" >&2
  exit 3
fi

cd "$(dirname "$0")/../.."
TEMP_DIR="$(cygpath -m "$RUNNER_TEMP")"
TOOLS="$TEMP_DIR/tools"
OUT="$TEMP_DIR/results"

case "${1:-}" in
  build)
    mkdir -p "$TOOLS"
    CGO_ENABLED=0 go -C tools/real-systems build -o "$TOOLS/exit.exe" ./exit
    go build -o "$TOOLS/ask.exe" ./tools/lab-engine/ask
    go test -c -o "$TOOLS/real.exe" ./internal/platform/windows
    ;;
  run)
    mkdir -p "$TEMP_DIR/package"
    package="$TEMP_DIR/package"
    case "${2:?package}" in
      *.exe) cp "$2" "$package/" ;;
      *) tar -xzf "$(cygpath -u "$2")" -C "$(cygpath -u "$package")"; package="$(echo "$package"/*/)" ;;
    esac
    shift 2
    # Beside the installer or the setup, as a person puts it there.
    case "${1:-}" in *.dll) cp "$1" "$package"; shift ;; esac
    PYTHONDONTWRITEBYTECODE=1 PYTHONUTF8=1 python tools/real-systems/windows.py run --package "$package" --tools "$TOOLS" --out "$OUT" --work "$TEMP_DIR/work" ${1:+--only "$@"}
    ;;
  show)
    [ -f "$OUT/summary.md" ] || { echo "nothing was tested"; exit 0; }
    cat "$OUT/summary.md" >> "$GITHUB_STEP_SUMMARY"
    cat "$OUT/log.txt"
    for f in "$OUT"/failed-*.txt "$OUT"/watchdog-fired.txt "$OUT"/guard.txt "$OUT"/datagrams.txt "$OUT"/dropped.json "$OUT"/closed.json "$OUT"/peer.txt "$OUT"/older-open.json "$OUT"/older.json "$OUT"/no-list.txt "$OUT"/state-sample.txt "$OUT"/names.txt; do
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
