#!/usr/bin/env bash
# Builds the resolver for the macOS package, on a Mac with the command line tools
# of Xcode and for the processor of this Mac. It downloads nothing.
# Usage: scripts/desktop/unbound/macos.sh unbound-sources.tar.gz OUTPUT_FOLDER
#
# The first comes from "build.sh FOLDER source", which needs Docker.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
sources="$(cd "$(dirname "${1:?sources}")" && pwd)/$(basename "$1")"
mkdir -p "${2:?output folder}"
OUT="$(cd "$2" && pwd)"
. "$HERE/options.sh"
. "$HERE/versions.env"
wanted="$UNBOUND $OPENSSL"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
tar -xzf "$sources" -C "$work"
cd "$work"
. ./versions
[ "$UNBOUND $OPENSSL" = "$wanted" ] || { echo "these sources are $UNBOUND with $OPENSSL, not $wanted" >&2; exit 1; }
export SOURCE_DATE_EPOCH ZERO_AR_DATE=1 MACOSX_DEPLOYMENT_TARGET=14.0
ARCH="$(uname -m)" # arm64, or x86_64 on a Mac with Intel
hard="-O2 -g0 -arch $ARCH -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET -fstack-protector-strong -D_FORTIFY_SOURCE=2 -Wformat -Werror=format-security -ffile-prefix-map=$work=."
quiet() { "$@" > "$work/log" 2>&1 || { tail -40 "$work/log" >&2; exit 1; }; }
cores="$(sysctl -n hw.ncpu)"

(
  cd openssl
  quiet ./Configure "darwin64-$ARCH-cc" --prefix="$work/ssl" --libdir=lib --openssldir=/var/empty/ssl "${OPENSSL_OPTIONS[@]}" "$hard"
  quiet make -j"$cores" build_libs
  quiet make install_dev
)
(
  cd unbound
  # A function that only a newer macOS has must count as missing.
  quiet env CC=clang CFLAGS="$hard" LDFLAGS="-Wl,-no_weak_imports" \
    ./configure "${UNBOUND_OPTIONS[@]}" --with-ssl="$work/ssl" --with-libexpat="$(xcrun --show-sdk-path)/usr" \
    --with-conf-file=/var/empty/unbound.conf
  quiet make -j"$cores" unbound
)
cp unbound/unbound "$OUT/unbound"
strip "$OUT/unbound"
codesign --force --sign - "$OUT/unbound" 2>/dev/null

wrong() { echo "unbound: $*" >&2; exit 1; }
needs="$(otool -L "$OUT/unbound" | sed -n 's/^[[:space:]]*\([^ ]*\) (.*/\1/p' | grep -vx /usr/lib/libSystem.B.dylib || true)"
[ -z "$needs" ] || wrong "needs more than macOS:" $needs
otool -hv "$OUT/unbound" | grep -q PIE || wrong "is not position independent"
[ "$(vtool -show-build "$OUT/unbound" | awk '$1 == "minos" {print $2}')" = "$MACOSX_DEPLOYMENT_TARGET" ] || wrong "is not for macOS $MACOSX_DEPLOYMENT_TARGET"
[ "$(lipo -archs "$OUT/unbound")" = "$ARCH" ] || wrong "is not for $ARCH"
says="$("$OUT/unbound" -V)"
grep -qxF "Version ${UNBOUND%%-*}" <<<"$says" || wrong "is not version ${UNBOUND%%-*}"
grep -qF "OpenSSL ${OPENSSL%%-*} " <<<"$says" || wrong "does not contain OpenSSL ${OPENSSL%%-*}"
echo "unbound ok: ${UNBOUND%%-*} with OpenSSL ${OPENSSL%%-*}, $(stat -f %z "$OUT/unbound") bytes, for $ARCH and macOS $MACOSX_DEPLOYMENT_TARGET and later"
