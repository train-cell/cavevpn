#!/usr/bin/env bash
# Cave VPN Real Compiled Package Builder (P13-02, P13-03, E13-01, E13-05, E13-06)
# Builds REAL compiled binaries + runtime bundles + .deb archives with SHA-256
# checksums and honest architecture/runtime/signing manifests.
# NEVER publishes, NEVER embeds test fixtures or private keys, NEVER fakes signing.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
VERSION="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/Cargo.toml" | head -n 1)"
TARGET="${1:-all}"

rm -rf "$DIST"
mkdir -p "$DIST"

# Ensure SBOM & THIRD_PARTY_NOTICES.md are current and UI bundles are built
python3 "$ROOT/tools/gen_sbom.py"
if [ ! -d "$ROOT/apps/desktop/dist" ] || [ ! -d "$ROOT/apps/admin-web/dist" ]; then
  (cd "$ROOT" && pnpm -r build)
fi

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

build_macos_local_bundle() {
  local label="cavevpn-macos-arm64-desktop-unsigned"
  local stage
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN

  local pkgroot="$stage/$label"
  mkdir -p "$pkgroot/bin" "$pkgroot/filters/bundled"

  echo "Building the macOS app and cavectl..."
  "$ROOT/scripts/desktop/bundle.sh" "$pkgroot" app
  (cd "$ROOT" && go build -trimpath -ldflags="-s -w" -o "$pkgroot/bin/cavectl" ./cmd/cavectl)
  cp "$ROOT/data/filters/bundled/"*.txt "$ROOT/data/filters/bundled/manifest.json" "$pkgroot/filters/bundled/"
  cp "$ROOT/THIRD_PARTY_NOTICES.md" "$pkgroot/"

  write_manifest "$pkgroot" "$label" "macos" "arm64" \
    "darwin-arm64-tauri-app+go-cavectl" \
    "ad hoc (no Apple Developer ID yet: local testing only, not for distribution)" \
    "implemented_unverified" \
    "The app without the background service, which has its own installer. Remove it by deleting the app and ~/Library/Application Support/io.github.train-cell.cave-vpn."

  tar -czf "$DIST/${label}.tar.gz" -C "$stage" "$label"
}

build_windows_x64_bundle() {
  local label="cavevpn-windows-x64-unsigned"
  local stage
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN

  local pkgroot="$stage/$label"
  mkdir -p "$pkgroot/bin" "$pkgroot/ui" "$pkgroot/scripts" "$pkgroot/filters/bundled"

  echo "Cross-compiling Windows/x64 WFP service & cavectl..."
  (
    cd "$ROOT"
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$pkgroot/bin/cavevpn-win-service.exe" ./native/windows/wfp_guard.go
    GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$pkgroot/bin/cavectl.exe" ./cmd/cavectl
  )
  cp -R "$ROOT/apps/desktop/dist/." "$pkgroot/ui/"
  cp "$ROOT/native/windows/install-windows.ps1" "$ROOT/native/windows/uninstall-windows.ps1" "$pkgroot/scripts/"
  cp "$ROOT/data/filters/bundled/"*.txt "$ROOT/data/filters/bundled/manifest.json" "$pkgroot/filters/bundled/"
  cp "$ROOT/THIRD_PARTY_NOTICES.md" "$pkgroot/"

  write_manifest "$pkgroot" "$label" "windows" "x86_64" \
    "windows-x64-go-wfp-service+powershell-installer+offline-ui" \
    "unsigned (D-04 Windows runner & D-05 signing pending)" \
    "implemented_unverified" \
    "Cross-compiled cleanly; live UAC/WFP/fast-user-switch testing requires clean Windows 11 x64 runner (D-04)."

  tar -czf "$DIST/${label}.tar.gz" -C "$stage" "$label"
}

case "$TARGET" in
  all)
    build_server_deb arm64
    build_server_deb amd64
    if [ "$(uname -s)" = "Darwin" ]; then
      build_macos_local_bundle
    fi
    build_windows_x64_bundle
    ;;
  linux-arm64) build_server_deb arm64 ;;
  linux-x64)   build_server_deb amd64 ;;
  macos-arm64) build_macos_local_bundle ;;
  windows-x64) build_windows_x64_bundle ;;
  *) echo "unknown target: $TARGET" >&2; exit 2 ;;
esac

# Generate SHA-256 checksums and structured dist/packages.json
(
  cd "$DIST"
  shopt -s nullglob
  shasum -a 256 *.tar.gz *.deb | tee SHA256SUMS.txt
)

python3 - "$DIST" <<'PY'
import hashlib, json, sys
from pathlib import Path
d = Path(sys.argv[1])
pkgs = []
for f in sorted(list(d.glob("*.tar.gz")) + list(d.glob("*.deb"))):
    h = hashlib.sha256(f.read_bytes()).hexdigest()
    pkgs.append({"file": f"dist/{f.name}", "bytes": f.stat().st_size, "sha256": h})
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
