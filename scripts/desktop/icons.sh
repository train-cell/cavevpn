#!/usr/bin/env bash
# Makes every size of the app icon from one square SVG.
# Usage: scripts/desktop/icons.sh [icon.svg]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
SOURCE="${1:-$ROOT/packages/ui/src/brand/app-icon.svg}"
ICONS="$ROOT/apps/desktop/src-tauri/icons"
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

CLI="$("$ROOT/scripts/desktop/tools.sh")"
"$CLI" icon "$SOURCE" --output "$OUT" >/dev/null

# The tool also writes sizes for phones and the Windows store.
mkdir -p "$ICONS"
for name in 32x32.png 64x64.png 128x128.png 128x128@2x.png icon.png icon.icns icon.ico; do
  cp "$OUT/$name" "$ICONS/$name"
done
echo "icons written to $ICONS"
