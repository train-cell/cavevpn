#!/usr/bin/env bash
# Runs inside the build: makes unbound.exe from the sources.
# Usage: windows.sh FOLDER_WITH_SOURCES OUTPUT.exe
set -euo pipefail
cd "$1"
. "$(dirname "$0")/options.sh"
. ./versions
export SOURCE_DATE_EPOCH
cross=x86_64-w64-mingw32
hard="-O2 -g0 -fstack-protector-strong -D_FORTIFY_SOURCE=2 -Wformat -Werror=format-security -ffile-prefix-map=$PWD=."
quiet() { "$@" > /tmp/log 2>&1 || { tail -40 /tmp/log >&2; exit 1; }; }

(
  cd openssl
  quiet ./Configure mingw64 --cross-compile-prefix="$cross-" --prefix="$PWD/../ssl" --libdir=lib \
    --openssldir='C:/Program Files/Cave VPN/ssl' "${OPENSSL_OPTIONS[@]}" "$hard"
  quiet make -j"$(nproc)" build_libs
  quiet make install_dev
)
# Only another program of the same source uses expat, configure just insists on seeing it.
mkdir -p expat/include
cp /usr/include/expat.h /usr/include/expat_external.h expat/include/
cp /usr/include/"$(dpkg-architecture -qDEB_HOST_MULTIARCH)"/expat_config.h expat/include/ 2>/dev/null || true
(
  cd unbound
  quiet env CFLAGS="$hard" LDFLAGS="-Wl,--no-insert-timestamp -Wl,--dynamicbase -Wl,--nxcompat -Wl,--high-entropy-va" \
    ./configure --host="$cross" "${UNBOUND_OPTIONS[@]}" --with-ssl="$PWD/../ssl" --with-libexpat="$PWD/../expat" \
    --with-conf-file='C:\Program Files\Cave VPN\none.conf'
  # Libtool takes "-static" for itself, and only this reaches the linker.
  quiet make -j"$(nproc)" staticexe=-all-static unbound.exe
)
"$cross-strip" --strip-all -o "$2" unbound/unbound.exe
