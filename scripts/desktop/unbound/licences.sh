#!/usr/bin/env bash
# Runs inside the build and collects the licence texts of everything that is
# in the program. Usage: licences.sh SOURCES OUTPUT
set -euo pipefail
sources="$1" out="$2"

for name in openssl libevent zlib libzstd; do
  mkdir -p "$out/$name"
  # libevent's archive comes with a signature next to it.
  archive="$(find "$sources" -maxdepth 1 -name "${name}_*.orig.tar.*" ! -name '*.asc')"
  file="$(tar -tf "$archive" | grep -E '^[^/]+/LICENSE(\.txt)?$')"
  tar -xOf "$archive" "$file" > "$out/$name/LICENSE"
done

cd "$sources/unbound"
mkdir -p "$out/unbound"
cp LICENSE "$out/unbound/LICENSE"
# Some files in Unbound come from other people and say so at the top.
for object in *.o; do
  [ "$object" = portable.o ] && continue
  file="$(find . -name "${object%.o}.c" ! -path './testcode/*' | sort | head -n 1)"
  [ -n "$file" ] || { echo "no source for $object" >&2; exit 1; }
  top="$(sed '/^#/,$d' "$file")"
  grep -qiE 'copyright|public domain' <<<"$top" || continue
  grep -qiE '(copyright|\(c\)).*NLnet Labs' <<<"$top" && continue
  to=COPYRIGHT-parts
  # Bison writes a part of itself into what it makes, under an exception that
  # allows our terms. Its text names the GPL, so it is kept apart.
  grep -q 'As a special exception, you may create' <<<"$top" && to=COPYRIGHT-bison
  printf '%s\n\n%s\n\n' "${file#./}" "$top" >> "$out/unbound/$to"
done
