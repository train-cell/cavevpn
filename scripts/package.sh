#!/usr/bin/env bash
# Builds the packages into dist/, with checksums and packages.json.
# Usage: scripts/package.sh [all|linux-arm64|linux-x64|linux-desktop-arm64|linux-desktop-x64|macos-arm64|windows-x64]
#
# Nothing is published and nothing is signed with a developer certificate. The
# manifest of a package says so, and whether anybody has tried it.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
VERSION="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/Cargo.toml" | head -n 1)"
SERVICE_FLAGS="-s -w -X main.version=$VERSION"

# A service that does not know its version would take an older one for an update.
service_knows_its_version() {
  local said
  said="$(cd "$ROOT" && go run -trimpath -ldflags="$SERVICE_FLAGS" ./cmd/cavevpn-agent version)"
  [ "$said" = "$VERSION" ] || { echo "the service says version $said, not $VERSION" >&2; exit 1; }
}
TARGET="${1:-all}"

# Only what is built now is replaced, so packages for two systems can lie side by
# side. "all" starts from nothing.
mkdir -p "$DIST"
case "$TARGET" in
  all) old=("$DIST"/*) ;;
  linux-arm64) old=("$DIST"/cavevpn-gateway_*_arm64.deb) ;;
  linux-x64) old=("$DIST"/cavevpn-gateway_*_amd64.deb) ;;
  linux-desktop-arm64) old=("$DIST"/cave-vpn_*_arm64.deb "$DIST"/cave-vpn-*.aarch64.rpm) ;;
  linux-desktop-x64) old=("$DIST"/cave-vpn_*_amd64.deb "$DIST"/cave-vpn-*.x86_64.rpm) ;;
  macos-arm64) old=("$DIST"/cavevpn_*_macos-arm64*) ;;
  windows-x64) old=("$DIST"/cavevpn-windows-x64-*) ;;
  *) echo "unknown target: $TARGET" >&2; exit 2 ;;
esac
rm -rf "${old[@]}"

# The notices and the pages always come from the sources as they are now. What
# an earlier build left behind could be older than the rest of the package.
python3 "$ROOT/tools/gen_sbom.py"
(cd "$ROOT" && pnpm -r build)

write_manifest() {
  local dir="$1" pkg="$2" os_name="$3" arch="$4" runtime="$5" signing="$6" verify_state="$7" note="$8"
  cat > "$dir/PACKAGE_MANIFEST.json" <<EOF
{
  "package": "${pkg}",
  "version": "${VERSION}",
  "os": "${os_name}",
  "architecture": "${arch}",
  "runtime": "${runtime}",
  "signingState": "${signing}",
  "verificationState": "${verify_state}",
  "simulationIncluded": false,
  "note": "${note}"
}
EOF
}

# One package for both server roles. deploy/build_deb.py says what is in it.
build_server_deb() {
  python3 "$ROOT/deploy/build_deb.py" --version "$VERSION" --arch "$1" --out "$DIST"
}

# The desktop app for Linux with its service, guard and resolver, as .deb and
# .rpm. It is built in a container of the oldest supported system.
build_linux_desktop() {
  local stage
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN
  "$ROOT/scripts/desktop/linux/build.sh" "$stage" "$1" deb rpm
  mv "$stage"/*.deb "$stage"/*.rpm "$DIST/"
}

# The app and its background service in one installer. Nothing is installed or
# started here. Without an Apple certificate macOS warns before it opens it.
build_macos_pkg() {
  local stage root id=io.github.train-cell.cavevpn
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN
  root="$stage/root"
  local home="$root/Library/Application Support/Cave VPN"
  mkdir -p "$root/Applications" "$home/bin" "$home/doc" "$root/Library/LaunchDaemons" "$stage/scripts"

  echo "Building the macOS app and its service..."
  service_knows_its_version
  "$ROOT/scripts/desktop/bundle.sh" "$root/Applications" app
  (cd "$ROOT" && GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="$SERVICE_FLAGS" -o "$home/bin/cavevpn-agent" ./cmd/cavevpn-agent)
  install -m 755 "$ROOT/native/macos/uninstall" "$home/bin/uninstall"
  install -m 644 "$ROOT/native/macos/$id.agent.plist" "$root/Library/LaunchDaemons/"
  install -m 755 "$ROOT/native/macos/postinstall" "$stage/scripts/postinstall"
  cp "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_NOTICES.md" "$home/doc/"
  # Unbound for macOS is not built yet, so filters without a VPN do not work there.
  if [ -n "${CAVEVPN_MACOS_UNBOUND:-}" ]; then
    install -m 755 "$CAVEVPN_MACOS_UNBOUND" "$home/bin/unbound"
  else
    echo "note: this package has no unbound (set CAVEVPN_MACOS_UNBOUND), local filters will say so" >&2
  fi

  # Otherwise the installer would follow a copy of the app that was moved.
  pkgbuild --quiet --analyze --root "$root" "$stage/parts.plist"
  plutil -replace 0.BundleIsRelocatable -bool NO "$stage/parts.plist"
  pkgbuild --quiet --root "$root" --component-plist "$stage/parts.plist" --scripts "$stage/scripts" \
    --ownership recommended --identifier "$id" --version "$VERSION" --install-location / \
    "$DIST/cavevpn_${VERSION}_macos-arm64_unsigned.pkg"
}

# The service part only. The window has to be built on Windows itself with
# scripts/desktop/bundle.sh, and two programs of other projects are missing on
# purpose: this script never downloads anything.
build_windows_x64_bundle() {
  local label="cavevpn-windows_${VERSION}_x64-service-unsigned"
  local stage
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN

  local pkgroot="$stage/$label"
  mkdir -p "$pkgroot"

  echo "Building the Windows service..."
  service_knows_its_version
  (
    cd "$ROOT"
    export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
    go build -trimpath -ldflags="$SERVICE_FLAGS" -o "$pkgroot/cavevpn-agent.exe" ./cmd/cavevpn-agent
    go build -trimpath -ldflags="-s -w" -o "$pkgroot/cavevpn-setup.exe" ./native/windows/cavevpn-setup
  )
  # The same program under its short name runs doctor and recover.
  cp "$pkgroot/cavevpn-agent.exe" "$pkgroot/cavevpn.exe"
  cp "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_NOTICES.md" "$pkgroot/"
  cat > "$pkgroot/MISSING.txt" <<'EOF'
Put these beside cavevpn-setup.exe before running "cavevpn-setup install":
  wireguard.dll   the signed amd64 driver from the WireGuard project
  unbound.exe     the resolver from NLnet Labs
Without them the service starts but refuses to connect.

The setup copies the programs to "Cave VPN" in the program folder of Windows,
where only administrators can change them. The service runs only from there, and
this folder is not needed afterwards. To add one of the two files later, or to
install a newer version, run the setup again from the folder with the new files.
"cavevpn-setup uninstall" removes the service, its rules and the programs.
Profiles and keys stay.

Nothing here is signed yet. The setup cannot tell whether somebody changed a
file in this folder before you ran it, so compare the checksum of the archive
and unpack it only when you install.
This package has never run on a real Windows computer.
EOF

  write_manifest "$pkgroot" "$label" "windows" "x86_64" \
    "windows-x64-go-service" "unsigned" "implemented_unverified" \
    "Compiled only. It has never run on Windows. MISSING.txt names what is not included."

  tar -czf "$DIST/${label}.tar.gz" -C "$stage" "$label"
}

case "$TARGET" in
  all)
    build_server_deb arm64
    build_server_deb amd64
    if arch="$(docker version --format '{{.Server.Arch}}' 2>/dev/null)"; then
      build_linux_desktop "$arch"
    else
      echo "Docker does not run, so the Linux packages of the desktop app are missing." >&2
    fi
    if [ "$(uname -s)" = "Darwin" ]; then
      build_macos_pkg
    fi
    build_windows_x64_bundle
    ;;
  linux-arm64) build_server_deb arm64 ;;
  linux-x64)   build_server_deb amd64 ;;
  linux-desktop-arm64) build_linux_desktop arm64 ;;
  linux-desktop-x64)   build_linux_desktop amd64 ;;
  macos-arm64) build_macos_pkg ;;
  windows-x64) build_windows_x64_bundle ;;
esac

# Generate SHA-256 checksums and structured dist/packages.json
(
  cd "$DIST"
  shopt -s nullglob
  shasum -a 256 *.tar.gz *.deb *.rpm *.pkg | tee SHA256SUMS.txt
)

python3 - "$DIST" <<'PY'
import hashlib, json, re, subprocess, sys
from pathlib import Path
d = Path(sys.argv[1])
git = lambda *a: subprocess.run(["git", "-C", str(d.parent), *a], capture_output=True, text=True).stdout.strip()
# A tree with changes is no commit that somebody else could build.
commit = None if git("status", "--porcelain") else git("rev-parse", "HEAD") or None
try:  # packages that were there before keep theirs
    built = {p["sha256"]: p.get("commit") for p in json.loads((d / "packages.json").read_text(encoding="utf-8"))["packages"]}
except (OSError, ValueError, KeyError):
    built = {}
# By the start of the name: the system and what the package needs from it.
kinds = {
    "cave-vpn": ("linux", "WebKitGTK 4.1, systemd 249, nftables 1.0.2"),
    "cavevpn-gateway": ("linux", "systemd 249, nftables 1.0.2, Unbound 1.13"),
    "cavevpn-windows": ("windows", "Windows service, no app"),
    "cavevpn": ("macos", "WebKit of macOS, launchd"),
}
pkgs = []
for f in sorted([f for kind in ("*.tar.gz", "*.deb", "*.rpm", "*.pkg") for f in d.glob(kind)]):
    system, runtime = next(v for k, v in kinds.items() if re.match(k + r"[_-]", f.name))
    machine = re.search(r"arm64|aarch64|amd64|x86_64|x64", f.name)[0]
    digest = hashlib.sha256(f.read_bytes()).hexdigest()
    pkgs.append({
        "file": f"dist/{f.name}", "bytes": f.stat().st_size, "sha256": digest, "commit": built.get(digest, commit),
        "os": system, "architecture": "arm64" if machine in ("arm64", "aarch64") else "x64", "runtime": runtime,
        "signingState": "unsigned",  # nothing in this script signs
    })
(d / "packages.json").write_text(json.dumps({"schemaVersion": 1, "packages": pkgs}, indent=2) + "\n", encoding="utf-8")
PY

mkdir -p "$ROOT/reports"
cp "$DIST/SHA256SUMS.txt" "$ROOT/reports/packages-sha256.txt"
cp "$DIST/packages.json" "$ROOT/reports/packages.json"

# Mandatory E13-05 cleanliness gate on ALL built packages
python3 "$ROOT/tools/secret_scan.py" --packages "$DIST"
# Build tools under licences that we do not pass on must not be in there
python3 "$ROOT/tools/shipped_check.py" "$DIST" "$ROOT/apps/admin-web/dist"
echo "ALL PACKAGES BUILT, HASHED, AND SECRET-SCANNED CLEANLY -> dist/"
