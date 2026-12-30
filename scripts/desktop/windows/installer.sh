#!/usr/bin/env bash
# Builds the installer for Windows: the window with its service, guard and
# resolver. Runs on Windows itself, in the bash of Git, because Tauri builds a
# window only there. The service part comes from any computer:
#
#   scripts/package.sh windows-x64
#   scripts/desktop/windows/installer.sh dist/cavevpn-windows_*_x64-service-unsigned.tar.gz dist
#
# Usage: scripts/desktop/windows/installer.sh SERVICE.tar.gz OUTPUT_FOLDER
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
SERVICE="${1:?the package of the service}"
OUT="${2:?output folder}"
VERSION="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/Cargo.toml" | head -n 1)"
stage="$ROOT/target/windows-service"

rm -rf "$stage"
mkdir -p "$stage" "$OUT"
tar -xzf "$SERVICE" -C "$stage" --strip-components=1
# An installer with a window of one version and a service of another would work
# until the first command that only one of them knows.
grep -q "\"version\": \"$VERSION\"" "$stage/PACKAGE_MANIFEST.json" || { echo "the service in $SERVICE is not version $VERSION" >&2; exit 1; }
for program in cavevpn-agent.exe cavevpn.exe cavevpn-setup.exe; do
  [ -f "$stage/$program" ] || { echo "$SERVICE has no $program" >&2; exit 1; }
done
[ -f "$stage/unbound.exe" ] || echo "note: this installer has no unbound.exe, so local filters will say what is missing" >&2

made="$(mktemp -d)"
trap 'rm -rf "$made"' EXIT
"$ROOT/scripts/desktop/bundle.sh" "$made" nsis
mv "$made"/*.exe "$OUT/cavevpn_${VERSION}_windows-x64-setup_unsigned.exe"
