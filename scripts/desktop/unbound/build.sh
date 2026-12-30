#!/usr/bin/env bash
# Builds the resolver that comes with the desktop app.
# Usage: scripts/desktop/unbound/build.sh OUTPUT_FOLDER [arm64|amd64|windows|source] [--update-licences]
#
#   arm64, amd64   unbound for Linux
#   windows        unbound.exe for x64
#   source         unbound-sources.tar.gz, from which macos.sh builds on a Mac
#
# It needs Docker and nothing else. The sources are Debian's, in the versions
# that versions.env names. The same input gives the same file, byte for byte.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT="${1:?output folder}"
ARCH="$(docker version --format '{{.Server.Arch}}')"
UPDATE=
KIND=linux
for option in "${@:2}"; do
  case "$option" in
    arm64 | amd64) ARCH="$option" ;;
    windows | source) KIND="$option" ;;
    --update-licences) UPDATE=1 ;;
    *) echo "unknown option: $option" >&2; exit 2 ;;
  esac
done

arguments=()
while IFS='=' read -r name value; do
  arguments+=(--build-arg "$name=$value")
done < <(grep -E '^[A-Z]+=' "$HERE/versions.env")

mkdir -p "$OUT"
work="$(mktemp -d "$OUT/.unbound.XXXXXX")"
trap 'rm -rf "$work"' EXIT
docker build --platform "linux/$ARCH" --target "$KIND" "${arguments[@]}" --output "type=local,dest=$work" "$HERE" >&2

program=unbound texts="$HERE/licences"
case "$KIND" in
  windows) program=unbound.exe texts="$HERE/licences-windows" ;; # only what comes on top
  source) mv "$work/unbound-sources.tar.gz" "$OUT/"; exit ;;
esac
if [ -n "$UPDATE" ]; then
  rm -rf "$texts"
  cp -R "$work/licences" "$texts"
elif ! diff -r "$texts" "$work/licences" >&2; then
  echo "The licence texts have changed. Read them, then run this again with --update-licences" >&2
  echo "and python3 tools/gen_sbom.py." >&2
  exit 1
fi
mv "$work/$program" "$OUT/$program"
cat "$work/result.txt"
