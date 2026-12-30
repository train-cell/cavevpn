#!/usr/bin/env bash
# Puts the installer for macOS together: the app, its background service and the
# scripts that run during the installation. Nothing is installed or started here.
# Without an Apple certificate macOS warns before it opens the result. The package
# is for the processor of the Mac that builds it: Apple silicon or Intel.
# Usage: scripts/desktop/macos-pkg.sh OUTPUT.pkg VERSION [--without-window]
#
# scripts/package.sh calls this for the real package. Without the window it takes
# seconds, which is for the tests of the service on a real macOS and never for
# anybody else.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${1:?output file}"
VERSION="${2:?version}"
id=io.github.train-cell.cavevpn
arch="$(uname -m)"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
root="$stage/root"
home="$root/Library/Application Support/Cave VPN"
mkdir -p "$home/bin" "$home/doc" "$root/Library/LaunchDaemons" "$stage/scripts"

if [ "${3:-}" != "--without-window" ]; then
  mkdir -p "$root/Applications"
  "$ROOT/scripts/desktop/bundle.sh" "$root/Applications" app
fi
(cd "$ROOT" && GOOS=darwin GOARCH="${arch/x86_64/amd64}" go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o "$home/bin/cavevpn-agent" ./cmd/cavevpn-agent)
install -m 755 "$ROOT/native/macos/uninstall" "$home/bin/uninstall"
install -m 644 "$ROOT/native/macos/$id.agent.plist" "$root/Library/LaunchDaemons/"
sed "s/@ARCH@/$arch/" "$ROOT/native/macos/preinstall" > "$stage/scripts/preinstall"
chmod 755 "$stage/scripts/preinstall"
install -m 755 "$ROOT/native/macos/postinstall" "$stage/scripts/postinstall"
cp "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_NOTICES.md" "$home/doc/"
# From scripts/desktop/unbound/macos.sh. Without it local filters say what is missing.
if [ -n "${CAVEVPN_MACOS_UNBOUND:-}" ]; then
  [ "$(lipo -archs "$CAVEVPN_MACOS_UNBOUND")" = "$arch" ] || { echo "$CAVEVPN_MACOS_UNBOUND is not for $arch" >&2; exit 1; }
  install -m 755 "$CAVEVPN_MACOS_UNBOUND" "$home/bin/unbound"
else
  echo "note: this package has no unbound (set CAVEVPN_MACOS_UNBOUND), local filters will say so" >&2
fi

parts=()
if [ -d "$root/Applications" ]; then
  # Otherwise the installer would follow a copy of the app that was moved.
  pkgbuild --quiet --analyze --root "$root" "$stage/parts.plist"
  plutil -replace 0.BundleIsRelocatable -bool NO "$stage/parts.plist"
  parts=(--component-plist "$stage/parts.plist")
fi
pkgbuild --quiet --root "$root" ${parts[@]+"${parts[@]}"} --scripts "$stage/scripts" \
  --ownership recommended --identifier "$id" --version "$VERSION" --install-location / "$OUT"
