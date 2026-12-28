#!/usr/bin/env bash
# Builds the Linux packages in a container, so it also works on a Mac.
# Usage: scripts/desktop/linux/build.sh OUTPUT_FOLDER [arm64|amd64] [deb] [rpm]
#
# CAVEVPN_LINUX_CACHE names a folder or a Docker volume for what Cargo and Go
# keep between two builds.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
HERE="$ROOT/scripts/desktop/linux"
OUT="${1:?output folder}"
ARCH="$(docker version --format '{{.Server.Arch}}')"
kinds=()
for option in "${@:2}"; do
  case "$option" in
    arm64 | amd64) ARCH="$option" ;;
    deb | rpm) kinds+=("$option") ;;
    *) echo "unknown option: $option" >&2; exit 2 ;;
  esac
done
[ ${#kinds[@]} -gt 0 ] || kinds=(deb rpm)
CACHE="${CAVEVPN_LINUX_CACHE:-$ROOT/target/linux-$ARCH}"
case "$CACHE" in */*) mkdir -p "$CACHE" ;; esac
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

# Out here, because the container has no pnpm.
(cd "$ROOT" && pnpm --filter @cavevpn/desktop... build)
"$ROOT/scripts/desktop/unbound/build.sh" "$OUT/programs-$ARCH" "$ARCH"
docker build --platform "linux/$ARCH" -q -t "cavevpn-linux-build:$ARCH" "$HERE" >/dev/null
docker run --rm --platform "linux/$ARCH" -v "$ROOT":/src -v "$CACHE":/cache -v "$OUT":/out \
  -e CARGO_HOME=/cache/cargo -e CARGO_TARGET_DIR=/cache/target -e CAVEVPN_TOOLS=/cache/tools \
  -e GOPATH=/cache/go -e GOCACHE=/cache/go-build -e GOFLAGS=-buildvcs=false \
  -e SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git -C "$ROOT" log -1 --format=%ct)}" \
  -e CAVEVPN_UNBOUND="/out/programs-$ARCH/unbound" -e CAVEVPN_CHECK_LATER="/out/programs-$ARCH/cave-vpn" -w /src "cavevpn-linux-build:$ARCH" \
  bash -c 'scripts/desktop/bundle.sh /out "$@"; code=$?; chown -R "$0" /out; exit $code' "$(id -u):$(id -g)" "${kinds[@]}"
python3 "$ROOT/tools/shipped_check.py" "$OUT/programs-$ARCH/cave-vpn"
