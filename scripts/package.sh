#!/usr/bin/env bash
# Cave VPN Real Compiled Package Builder (P13-02, P13-03, E13-01, E13-05, E13-06)
# Builds REAL compiled binaries + runtime bundles + .deb archives with SHA-256
# checksums and honest architecture/runtime/signing manifests.
# NEVER publishes, NEVER embeds test fixtures or private keys, NEVER fakes signing.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
VERSION="0.1.0-rc1"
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

build_linux_role_bundle() {
  local goarch="$1" debarch="$2" vstate="$3"
  local label="cavevpn-linux-${debarch}-gateway-exit"
  local stage
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN

  local pkgroot="$stage/$label"
  mkdir -p "$pkgroot/usr/local/bin" \
           "$pkgroot/usr/share/cavevpn/admin-web" \
           "$pkgroot/usr/share/cavevpn/filters/bundled" \
           "$pkgroot/usr/share/cavevpn/deploy/linux" \
           "$pkgroot/usr/share/cavevpn/deploy/exit" \
           "$pkgroot/lib/systemd/system"

  echo "Compiling Linux/${goarch} gateway, net-helper, cavectl, linux-agent..."
  (
    cd "$ROOT"
    GOOS=linux GOARCH="$goarch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$pkgroot/usr/local/bin/gatewayd" ./cmd/gatewayd
    GOOS=linux GOARCH="$goarch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$pkgroot/usr/local/bin/net-helper" ./cmd/net-helper
    GOOS=linux GOARCH="$goarch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$pkgroot/usr/local/bin/cavectl" ./cmd/cavectl
    GOOS=linux GOARCH="$goarch" CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$pkgroot/usr/local/bin/cavevpn-linux-agent" ./cmd/cavevpn-linux-agent
  )

  cp -R "$ROOT/apps/admin-web/dist/." "$pkgroot/usr/share/cavevpn/admin-web/"
  cp "$ROOT/data/filters/bundled/"*.txt "$ROOT/data/filters/bundled/manifest.json" "$pkgroot/usr/share/cavevpn/filters/bundled/"
  cp "$ROOT/deploy/linux/install-gateway.sh" "$ROOT/deploy/linux/README.md" "$pkgroot/usr/share/cavevpn/deploy/linux/"
  cp "$ROOT/deploy/exit/install-exit.sh" "$ROOT/deploy/exit/README.md" "$pkgroot/usr/share/cavevpn/deploy/exit/"
  cp "$ROOT/deploy/linux/"*.service "$pkgroot/lib/systemd/system/"
  cp "$ROOT/THIRD_PARTY_NOTICES.md" "$pkgroot/usr/share/cavevpn/"

  cat > "$pkgroot/usr/local/bin/cavevpn-uninstall.sh" <<'UNINST'
#!/usr/bin/env bash
set -euo pipefail
# Safe idempotent Cave VPN uninstaller (T12 / E13-03 / E13-04):
# Removes ONLY Cave VPN artifacts; never modifies unrelated WireGuard interfaces or system DNS.
DATA_DIR="${1:-/var/lib/cavevpn}"
if [ -f "$DATA_DIR/active.lock" ] && [ "${CAVEVPN_CONFIRM_ACTIVE:-0}" != "1" ]; then
  echo "ACTIVE_CONNECTION_WARNING: VPN tunnel is currently active. Re-run with CAVEVPN_CONFIRM_ACTIVE=1 to confirm disconnect and removal." >&2
  exit 3
fi
rm -rf "$DATA_DIR/cavevpn.db" "$DATA_DIR/cavevpn.db-wal" "$DATA_DIR/cavevpn.db-shm" \
       "$DATA_DIR/history.db" "$DATA_DIR/active.lock" "$DATA_DIR/journal.json"
echo "cavevpn uninstall complete (idempotent; unrelated system network configs untouched)."
UNINST
  chmod 755 "$pkgroot/usr/local/bin/cavevpn-uninstall.sh"

  write_manifest "$pkgroot/usr/share/cavevpn" "$label" "linux" "$debarch" \
    "static-go-linux-kernel-wireguard-nftables-unbound" \
    "unsigned (D-05 pending)" "$vstate" \
    "Roles: gateway + exit. Loopback-only admin. Zero test fixtures or secrets."

  tar -czf "$DIST/${label}.tar.gz" -C "$stage" "$label"

  # Build real Debian .deb archive (debian-binary + control.tar.gz + data.tar.gz)
  local debstage="$stage/deb"
  mkdir -p "$debstage/ctrl"
  printf "2.0\n" > "$debstage/debian-binary"
  cat > "$debstage/ctrl/control" <<EOF
Package: cavevpn-gateway-exit
Version: ${VERSION}
Section: net
Priority: optional
Architecture: ${debarch}
Maintainer: Cave VPN Project <security@cavevpn.invalid>
Depends: wireguard-tools, nftables, iproute2, unbound
Description: Self-hosted Cave VPN Linux Gateway and Exit roles (unsigned local build)
 Local-first WireGuard gateway and exit role services with loopback-only admin.
EOF
  tar -czf "$debstage/control.tar.gz" -C "$debstage/ctrl" control
  tar -czf "$debstage/data.tar.gz" -C "$pkgroot" usr lib
  # Write standards-compliant POSIX/Debian ar archive (avoids macOS BSD ar/ranlib quirks)
  python3 - "$DIST/cavevpn-gateway-exit_${VERSION}_${debarch}.deb" "$debstage/debian-binary" "$debstage/control.tar.gz" "$debstage/data.tar.gz" <<'DEB_PY'
import os, sys, time
out_path, members = sys.argv[1], sys.argv[2:]
now = int(time.time())
with open(out_path, "wb") as out:
    out.write(b"!<arch>\n")
    for mp in members:
        name = os.path.basename(mp).encode("ascii")
        data = open(mp, "rb").read()
        hdr = f"{name.decode():<16}{now:<12}0     0     100644  {len(data):<10}`\n".encode("ascii")
        assert len(hdr) == 60
        out.write(hdr)
        out.write(data)
        if len(data) % 2 == 1:
            out.write(b"\n")
DEB_PY
}

build_macos_local_bundle() {
  local label="cavevpn-macos-arm64-desktop-unsigned"
  local stage
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' RETURN

  local pkgroot="$stage/$label"
  mkdir -p "$pkgroot/bin" "$pkgroot/ui" "$pkgroot/filters/bundled"

  echo "Compiling native macOS/arm64 release binaries (without demo-sim)..."
  (
    cd "$ROOT"
    cargo build --release -p cavevpn-desktop-shell --quiet
    cp "$ROOT/target/release/cavevpn-desktop-shell" "$pkgroot/bin/cavevpn-desktop-shell"
    go build -trimpath -ldflags="-s -w" -o "$pkgroot/bin/cavectl" ./cmd/cavectl
  )
  cp -R "$ROOT/apps/desktop/dist/." "$pkgroot/ui/"
  cp "$ROOT/data/filters/bundled/"*.txt "$ROOT/data/filters/bundled/manifest.json" "$pkgroot/filters/bundled/"
  cp "$ROOT/THIRD_PARTY_NOTICES.md" "$pkgroot/"
  cat > "$pkgroot/uninstall-macos.sh" <<'MACUN'
#!/usr/bin/env bash
set -euo pipefail
DATA_DIR="${1:-$HOME/Library/Application Support/CaveVPN}"
if [ -f "$DATA_DIR/active.lock" ] && [ "${CAVEVPN_CONFIRM_ACTIVE:-0}" != "1" ]; then
  echo "ACTIVE_CONNECTION_WARNING: Re-run with CAVEVPN_CONFIRM_ACTIVE=1 to confirm." >&2
  exit 3
fi
rm -rf "$DATA_DIR"
echo "macOS local bundle cleanup complete (idempotent; host DNS/PF/VPN untouched)."
MACUN
  chmod 755 "$pkgroot/uninstall-macos.sh"

  write_manifest "$pkgroot" "$label" "macos" "arm64" \
    "darwin-arm64-rust-shell+go-cavectl+offline-ui" \
    "unsigned (D-02 Apple Developer ID & D-05 pending — local testing ONLY, NOT for public Mac distribution)" \
    "implemented_unverified" \
    "Local unsigned bundle; Apple Developer ID / Notarization / Network Extension require D-02."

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
    build_linux_role_bundle arm64 arm64 verified-in-isolated-lab
    build_linux_role_bundle amd64 amd64 implemented_unverified
    if [ "$(uname -s)" = "Darwin" ]; then
      build_macos_local_bundle
    fi
    build_windows_x64_bundle
    ;;
  linux-arm64) build_linux_role_bundle arm64 arm64 verified-in-isolated-lab ;;
  linux-x64)   build_linux_role_bundle amd64 amd64 implemented_unverified ;;
  macos-arm64) build_macos_local_bundle ;;
  windows-x64) build_windows_x64_bundle ;;
  *) echo "unknown target: $TARGET" >&2; exit 2 ;;
esac

# Generate SHA-256 checksums and structured dist/packages.json
(
  cd "$DIST"
  shasum -a 256 *.tar.gz *.deb 2>/dev/null | tee SHA256SUMS.txt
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

cp "$DIST/SHA256SUMS.txt" "$ROOT/reports/packages-sha256.txt"
cp "$DIST/packages.json" "$ROOT/reports/packages.json"

# Mandatory E13-05 cleanliness gate on ALL built packages
python3 "$ROOT/tools/secret_scan.py" --packages "$DIST"
echo "ALL PACKAGES BUILT, HASHED, AND SECRET-SCANNED CLEANLY -> dist/"
