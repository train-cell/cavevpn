#!/usr/bin/env bash
# Builds the resolver that comes with the Linux packages.
# Usage: scripts/desktop/unbound/build.sh OUTPUT_FOLDER [arm64|amd64] [--update-licences]
#
# It needs Docker and nothing else. The sources are Debian's, in the versions
# that versions.env names. The same input gives the same file, byte for byte.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT="${1:?output folder}"
ARCH="$(docker version --format '{{.Server.Arch}}')"
UPDATE=
for option in "${@:2}"; do
  case "$option" in
    arm64 | amd64) ARCH="$option" ;;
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
docker build --platform "linux/$ARCH" "${arguments[@]}" --output "type=local,dest=$work" "$HERE" >&2

if [ -n "$UPDATE" ]; then
  rm -rf "$HERE/licences"
  cp -R "$work/licences" "$HERE/licences"
elif ! diff -r "$HERE/licences" "$work/licences" >&2; then
  echo "The licence texts have changed. Read them, then run this again with --update-licences" >&2
  echo "and python3 tools/gen_sbom.py." >&2
  exit 1
fi
mv "$work/unbound" "$OUT/unbound"
cat "$work/result.txt"
