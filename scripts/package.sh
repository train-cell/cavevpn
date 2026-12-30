#!/usr/bin/env bash
# Builds the packages into dist/, with checksums and packages.json.
# Usage: scripts/package.sh all|linux-arm64|linux-x64|linux-desktop-arm64|linux-desktop-x64|macos-arm64|macos-x64|windows-x64
#
# "all" empties dist/ first and builds every package that this computer can build.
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
mac_target() { [ "$(uname -s)" != Darwin ] || uname -m | sed "s/^/macos-/; s/x86_64/x64/"; }
TARGET="${1:-}"
if [ -z "$TARGET" ]; then
  sed -n 's/^# //p; /^set/q' "$0" >&2
  exit 2
fi

# Only what is built now is replaced, so packages for two systems can lie side by
# side. "all" starts from nothing.
mkdir -p "$DIST"
case "$TARGET" in
  all) old=("$DIST"/*) ;;
  linux-arm64) old=("$DIST"/cavevpn-gateway_*_arm64.deb) ;;
  linux-x64) old=("$DIST"/cavevpn-gateway_*_amd64.deb) ;;
  linux-desktop-arm64) old=("$DIST"/cave-vpn_*_arm64.deb "$DIST"/cave-vpn-*.aarch64.rpm) ;;
  linux-desktop-x64) old=("$DIST"/cave-vpn_*_amd64.deb "$DIST"/cave-vpn-*.x86_64.rpm) ;;
  macos-arm64 | macos-x64)
    # A Mac builds for its own processor.
    [ "$TARGET" = "$(mac_target)" ] || { echo "$TARGET is built on such a Mac, and this computer makes $(mac_target)" >&2; exit 2; }
    old=("$DIST"/cavevpn_*_"$TARGET"*)
    ;;
  # The installer holds the service of the package from which it was made.
  windows-x64) old=("$DIST"/cavevpn-windows_*_x64-* "$DIST"/cavevpn_*_windows-x64-*) ;;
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

# The resolver for macOS or Windows. Its sources come through Docker. Where that
# does not run, CAVEVPN_MACOS_UNBOUND or CAVEVPN_WINDOWS_UNBOUND names a finished
# program that was built the same way on another computer.
build_resolver() {
  local dir="$ROOT/target/resolver" script="$ROOT/scripts/desktop/unbound"
  docker version >/dev/null 2>&1 || { echo "Docker does not run, so there is no resolver for $1 in the package." >&2; return 0; }
  if [ "$1" = macos ]; then
    "$script/build.sh" "$dir" source
    "$script/macos.sh" "$dir/unbound-sources.tar.gz" "$dir"
    CAVEVPN_MACOS_UNBOUND="$dir/unbound"
  else
    "$script/build.sh" "$dir" windows
    CAVEVPN_WINDOWS_UNBOUND="$dir/unbound.exe"
  fi
}

# The app and its background service in one installer.
build_macos_pkg() {
  echo "Building the macOS app and its service..."
  service_knows_its_version
  [ -n "${CAVEVPN_MACOS_UNBOUND:-}" ] || build_resolver macos
  export CAVEVPN_MACOS_UNBOUND
  "$ROOT/scripts/desktop/macos-pkg.sh" "$DIST/cavevpn_${VERSION}_$(mac_target)_unsigned.pkg" "$VERSION"
}

# The service part only. On Windows, scripts/desktop/windows/installer.sh makes
# an installer from it that also holds the window. The driver of the WireGuard
# project is missing on purpose: only that project can sign it, and this script
# does not fetch it.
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
  [ -n "${CAVEVPN_WINDOWS_UNBOUND:-}" ] || build_resolver windows
  local resolver=""
  if [ -n "${CAVEVPN_WINDOWS_UNBOUND:-}" ]; then
    install -m 755 "$CAVEVPN_WINDOWS_UNBOUND" "$pkgroot/unbound.exe"
  else
    resolver="  unbound.exe     the resolver, from scripts/desktop/unbound/build.sh. Without it
                  there are no local filters.
"
  fi
  cp "$ROOT/LICENSE" "$ROOT/THIRD_PARTY_NOTICES.md" "$pkgroot/"
  cat > "$pkgroot/MISSING.txt" <<EOF
Put this beside cavevpn-setup.exe before running "cavevpn-setup install":
  wireguard.dll   the signed amd64 driver from the WireGuard project. Without it
                  the service refuses to connect.
${resolver}
The setup copies the programs to "Cave VPN" in the program folder of Windows,
where only administrators can change them. The service runs only from there, and
this folder is not needed afterwards. To add a file later, or to install a newer
version, run the setup again from the folder with the new files.
"cavevpn-setup uninstall" removes the service, its rules and the programs.
Profiles and keys stay.

Nothing here is signed yet. The setup cannot tell whether somebody changed a
file in this folder before you ran it, so compare the checksum of the archive
and unpack it only when you install.
The setup, the guard and the tunnel have run on a hosted Windows Server 2025.
Nobody has tried Windows 11.
EOF

  write_manifest "$pkgroot" "$label" "windows" "x86_64" \
    "windows-x64-go-service" "unsigned" "implemented_unverified" \
    "It has run on a hosted Windows Server 2025, never on Windows 11. MISSING.txt names what is not included."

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
  macos-arm64 | macos-x64) build_macos_pkg ;;
  windows-x64) build_windows_x64_bundle ;;
esac

# Generate SHA-256 checksums and structured dist/packages.json
(
  cd "$DIST"
  shopt -s nullglob
  # macOS has shasum, a plain Fedora has only sha256sum. Both write the same lines.
  sum="shasum -a 256"
  command -v shasum >/dev/null || sum=sha256sum
  $sum *.tar.gz *.deb *.rpm *.pkg *.exe | tee SHA256SUMS.txt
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
    "cavevpn-gateway": ("linux", "systemd 249, nftables 1.0.2, Unbound 1.16"),
    "cavevpn-windows": ("windows", "Windows service, no app"),
    r"cavevpn_[^_]*_windows": ("windows", "WebView2 of Windows 11, Windows service"),
    "cavevpn": ("macos", "WebKit of macOS, launchd"),
}
pkgs = []
for f in sorted([f for kind in ("*.tar.gz", "*.deb", "*.rpm", "*.pkg", "*.exe") for f in d.glob(kind)]):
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

# No package may hold a secret or the path of the person who built it.
python3 "$ROOT/tools/secret_scan.py" --packages "$DIST"
# Build tools under licences that we do not pass on must not be in there
python3 "$ROOT/tools/shipped_check.py" "$DIST" "$ROOT/apps/admin-web/dist"
echo "ALL PACKAGES BUILT, HASHED, AND SECRET-SCANNED CLEANLY -> dist/"
