#!/usr/bin/env python3
"""Looks into finished packages for code that may only take part in building.

    python3 tools/shipped_check.py PATH...

PATH is a folder, a .tar.gz, a .deb or a program. tools/gen_sbom.py lists the
packages this is about. A dependency type says what somebody intended. This
looks at the bytes that people get.

The desktop program holds its pages compressed, so their content cannot be
searched there. Instead the names in it, which carry a hash of the content,
have to be exactly those of apps/desktop/dist, and that folder is searched.
"""
import io
import os
import re
import sys
import tarfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import gen_sbom  # noqa: E402 - needs the path above

PAGES = gen_sbom.ROOT / "apps" / "desktop" / "dist"
PROGRAM = re.compile(r"(^|/)cave-vpn(\.exe)?$")
ASSET = re.compile(rb"/assets/([A-Za-z0-9_-]+\.(?:js|css|woff2?|png|svg|bin|txt|json|wasm))")
LONG_TEXT = re.compile(rb"[\"'`]([^\"'`\n\\]{20,200})[\"'`]")


def fingerprints(folder):
    """Long texts with a space in them. A minifier keeps those as they are."""
    found = {t for p in Path(folder).rglob("*.js") for t in LONG_TEXT.findall(p.read_bytes()) if b" " in t.strip()}
    if len(found) < 100:
        raise gen_sbom.Problem(f"{folder} has too little text of its own to be recognised")
    return found


def contents(path, data=None):
    """Name and bytes of every file in a folder or package, however deep."""
    name = str(path).replace(os.sep, "/")
    if data is None and Path(path).is_dir():
        for p in sorted(Path(path).rglob("*")):
            if p.is_file() and not p.is_symlink():
                yield from contents(p)
        return
    data = Path(path).read_bytes() if data is None else data
    if data.startswith(b"!<arch>\n"):  # .deb
        at = 8
        while at + 60 <= len(data):
            header = data[at : at + 60]
            size = int(header[48:58])
            member = header[:16].decode().strip().rstrip("/")
            yield from contents(f"{name}:{member}", data[at + 60 : at + 60 + size])
            at += 60 + size + size % 2
    elif re.search(r"\.(tar|tgz|tar\.\w+)$", name):
        with tarfile.open(fileobj=io.BytesIO(data)) as archive:
            for member in archive:
                if member.isfile():
                    yield from contents(f"{name}:{member.name}", archive.extractfile(member).read())
    else:
        yield name, data


def check(paths, marks, pages=PAGES):
    """What is wrong, and how many files were looked at."""
    problems, count = [], 0
    for path in paths:
        if not Path(path).exists():
            problems.append(f"{path} does not exist")
            continue
        for name, data in contents(path):
            count += 1
            for package, texts in marks.items():
                hit = next((t for t in texts if t in data), None)
                if hit:
                    problems.append(f"{name} contains {package}: {hit[:60].decode(errors='replace')}")
            if PROGRAM.search(name.split(":")[-1]):
                inside = set(ASSET.findall(data))
                built = {p.name.encode() for p in (pages / "assets").glob("*")}
                if not inside or inside != built:
                    problems.append(f"{name} holds other pages than {pages}, so nobody has looked at them")
    return problems, count


def main():
    if len(sys.argv) < 2:
        print(__doc__, file=sys.stderr)
        return 2
    try:
        marks = {c.name: fingerprints(c.folder) for c in gen_sbom.npm() if (c.name, c.declared) in gen_sbom.BUILD_ONLY}
        # The pages are always looked at, because the program only proves that
        # it holds these.
        paths = [*dict.fromkeys([str(PAGES), *sys.argv[1:]])]
        problems, count = check(paths, marks)
    except gen_sbom.Problem as problem:
        problems, count = [str(problem)], 0
    for problem in problems:
        print(f"shipped FAIL: {problem}", file=sys.stderr)
    if not problems:
        print(f"shipped ok: {count} files without {', '.join(marks) or 'anything to look for'}")
    return 1 if problems or not count else 0


if __name__ == "__main__":
    sys.exit(main())
