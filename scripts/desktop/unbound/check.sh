#!/usr/bin/env bash
# Runs inside the build: does the finished program keep its promises?
# Usage: check.sh PROGRAM   (needs UNBOUND, OPENSSL and GLIBC)
set -euo pipefail
program="$1"
wrong() { echo "unbound: $*" >&2; exit 1; }

dynamic="$(readelf -dW "$program")"
# The loader belongs to the C library. On ARM it holds the stack protector.
needs="$(sed -n 's/.*Shared library: \[\(.*\)\]/\1/p' <<<"$dynamic" | grep -vE '^(libc\.so\.6|ld-linux-[a-z0-9-]+\.so\.[0-9])$' || true)"
[ -z "$needs" ] || wrong "needs more than the C library:" $needs

symbols="$(objdump -T "$program")"
newest="$(grep -oE 'GLIBC_[0-9.]+' <<<"$symbols" | sort -Vu | tail -1)"
[ "$(printf '%s\n' "$newest" "GLIBC_$GLIBC" | sort -V | tail -1)" = "GLIBC_$GLIBC" ] ||
  wrong "needs $newest, but the oldest supported system has GLIBC_$GLIBC"

segments="$(readelf -lW "$program")"
grep -qE 'FLAGS_1.*NOW.*PIE' <<<"$dynamic" || wrong "is not position independent or binds late"
grep -q GNU_RELRO <<<"$segments" || wrong "has no read-only relocations"
if grep GNU_STACK <<<"$segments" | grep -q RWE; then wrong "has an executable stack"; fi
grep -q __stack_chk_fail <<<"$symbols" || wrong "has no stack protector"

says="$("$program" -V)"
grep -qxF "Version ${UNBOUND%%-*}" <<<"$says" || wrong "is not version ${UNBOUND%%-*}"
grep -qF "OpenSSL ${OPENSSL%%-*} " <<<"$says" || wrong "does not contain OpenSSL ${OPENSSL%%-*}"
echo "unbound ok: ${UNBOUND%%-*} with OpenSSL ${OPENSSL%%-*}, $(stat -c %s "$program") bytes, runs from $newest on"
