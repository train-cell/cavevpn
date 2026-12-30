#!/usr/bin/env bash
# Runs inside the build: does unbound.exe keep its promises? It runs for the first
# time on Windows itself, so what it says there is checked there.
# Usage: check-windows.sh PROGRAM   (needs UNBOUND and OPENSSL)
set -euo pipefail
program="$1"
wrong() { echo "unbound.exe: $*" >&2; exit 1; }

heads="$(x86_64-w64-mingw32-objdump -p "$program")"
grep -q 'pei-x86-64' <<<"$heads" || wrong "is no program for Windows on x64"
# Everything else would have to be there on the computer of the person.
needs="$(sed -n 's/^\s*DLL Name: //p' <<<"$heads" | tr '[:upper:]' '[:lower:]' | sort -u)"
extra="$(grep -vxE 'kernel32\.dll|msvcrt\.dll|ucrtbase\.dll|api-ms-win-crt-[a-z0-9-]+\.dll|ws2_32\.dll|iphlpapi\.dll|crypt32\.dll|advapi32\.dll|user32\.dll|gdi32\.dll|bcrypt\.dll' <<<"$needs" || true)"
[ -z "$extra" ] || wrong "needs more than Windows:" $extra
for what in HIGH_ENTROPY_VA DYNAMIC_BASE NX_COMPAT; do
  grep -q "$what" <<<"$heads" || wrong "is without $what"
done
grep -aqF "OpenSSL ${OPENSSL%%-*} " "$program" || wrong "does not contain OpenSSL ${OPENSSL%%-*}"
grep -aqF "${UNBOUND%%-*}" "$program" || wrong "is not version ${UNBOUND%%-*}"
echo "unbound.exe ok: ${UNBOUND%%-*} with OpenSSL ${OPENSSL%%-*}, $(stat -c %s "$program") bytes, needs $(tr '\n' ' ' <<<"$needs")"
