#!/usr/bin/env python3
"""Looks for what must not be public: keys, tokens, passwords, home folders, addresses of people.

  python3 tools/secret_scan.py                    every file that a commit could take along
  python3 tools/secret_scan.py --history HEAD     and every version of every file, and every message
  python3 tools/secret_scan.py --packages dist    and every file inside the packages

No file is left out. What is made up on purpose stands in ALLOWED, value by value, so a new
value is noticed in a test as well. Only the e-mail addresses of authors in the licence
texts are not looked at: tools/gen_sbom.py copies them from the sources and compares them.

A finding names the place and the first characters and never the whole value, because
everybody can read the log of a run.
"""
from __future__ import annotations

import argparse
import ipaddress
import os
import re
import struct
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

ALLOWED = {
    # The example keys in the manual of WireGuard, wg(8), 32 zeros, 32 times the letter A and one typed by hand.
    "yAnz5TF+lXXJte14tji3zlMNq+hd2rYUIgJBgB3fBmk=", "xTIBA5rboUvnH4htodjb6e697QjLERt1NAB4mZqp8Dg=",
    "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE=",
    "2v7x3dY3d2b9z6s4f8g1h2j3k4l5m6n7o8p9q0r1s2U=",
    # Passwords and people that tests have made up.
    "correct-horse-battery-9841", "correct-horse-battery-99", "/home/ada", "/home/ann", "/home/bob", r"C:\Users\me", r"C:\Users\maria",
    # Not a folder: the name under which macOS keeps who is signed in.
    "/Users/ConsoleUser",
    # Not an address: the name of an icon. And the account that git uses at GitHub.
    "128x128@2x.png", "git@github.com",
    # The public resolvers that the app offers or knows.
    "1.1.1.1", "1.0.0.1", "2606:4700:4700::1111", "2606:4700:4700::1001", "8.8.8.8", "9.9.9.9", "149.112.112.112",
    "2620:fe::fe", "2620:fe::9", "194.242.2.2", "2a07:e340::2",
    # What tests use as "somewhere on the Internet", and the first address after a private range.
    "1.2.3.4", "93.184.216.34", "1.1.1.0", "8.8.8.0", "172.32.0.1", "2600::1", "2606:4700::1", "2606:2800:220:1::1",
    # An address in one of the pieces that the routes on macOS are split into. And two in older versions of a test:
    # the first one of Apple's network, and a server of Apple that a hosted Mac had talked to.
    "2.0.0.1", "17.0.0.1", "17.248.245.233",
}
LICENCE_TEXT = re.compile(r"(?:^|[/ :])(?:THIRD_PARTY_NOTICES\.md$|licences(?:-windows)?/)")
# What can never be the address of somebody's line, besides the documentation ranges.
NOBODY = [ipaddress.ip_network(n) for n in (
    "0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
    "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3", "2001:db8::/32", "2001:2::/48", "3fff::/20")]
NO_MAIL = re.compile(r"(?i)[@.](?:example|invalid|test|localhost|local|lan|internal|example\.(?:com|net|org)|users\.noreply\.github\.com)$")

TOKENS = {
    "GitHub token": r"\bgh[opsur]_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}",
    "GitLab token": r"\bglpat-[\w-]{20,}",
    "npm token": r"\bnpm_[A-Za-z0-9]{36}\b",
    "AWS key": r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b",
    "Google key": r"\bAIza[\w-]{35}",
    "Slack token": r"\bxox[a-z]-[A-Za-z0-9-]{10,}",
    "Stripe key": r"\b[rs]k_(?:live|test)_[A-Za-z0-9]{16,}",
    "key of an AI service": r"\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}|\bhf_[A-Za-z0-9]{30,}",
    "signed web token": r"\beyJ[\w-]{10,}\.eyJ[\w-]{10,}\.[\w-]{10,}",
    "home folder": r"(?<![\w.}])/(?:Users|home)/[A-Za-z0-9._-]*[A-Za-z0-9_-]|\b[A-Za-z]:\\{1,2}Users\\{1,2}[A-Za-z0-9._-]*[A-Za-z0-9_-]",
}
WORDS = {
    "private key": r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY",
    # 32 bytes in base64, whatever stands around them. go.sum writes its checksums as h1:...
    "WireGuard key": r"(?<![\w+/=-])(?<!h1:)[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=(?![\w+/=])",
    # In quotes, or without them when it looks like chance. A short word without a digit is a name,
    # and braces are a place that a program fills in.
    "password or key": r"""(?i:pass(?:word|wd|phrase)|secret(?:_?(?:access)?_?key)?|token|api[_-]?key|(?:private|preshared)[_-]?key|psk)["'`]?\s*(?::=|[:=])\s*"""
                       r"""(?:["'`](?P<value>(?=[^\s"'`]*[0-9!#$%&*+/=?^]|[^\s"'`]{20})[^\s"'`{}]{8,})["'`]|(?P<plain>(?=[\w+/-]*[0-9])(?=[\w+/-]*[A-Za-z])[\w+/-]{16,}=*)(?![\w.(\[]))""",
    "e-mail address": r"(?<![\w.+-])[\w.+-]+@(?:[\w-]+\.)+[A-Za-z]{2,}(?![\w-])",
    "telephone number": r"(?<![\w+.])(?:\+|00)[1-9]\d{0,2}[ .-]\(?\d{2,4}\)?(?:[ .-]\d{2,4}){2,3}(?![\w.])",
    "public address": r"(?<![\w.-])(?:\d{1,3}\.){3}\d{1,3}(?!\w|\.\d)|(?<![\w:.])[23][0-9A-Fa-f]{3}:[0-9A-Fa-f:]*[0-9A-Fa-f:](?![\w:])",
}
IN_PROGRAMS = [(kind, re.compile(rule)) for kind, rule in TOKENS.items()]
IN_TEXTS = IN_PROGRAMS + [(kind, re.compile(rule)) for kind, rule in WORDS.items()]


def harmless(kind: str, value: str, where: str) -> bool:
    if value in ALLOWED:
        return True
    if kind == "WireGuard key":
        return where.endswith("_CodeSignature/CodeResources")  # the checksums of a signed app for macOS
    if kind == "e-mail address":
        return bool(NO_MAIL.search(value) or LICENCE_TEXT.search(where))
    if kind == "public address":
        try:
            address = ipaddress.ip_address(value)
        except ValueError:
            return True
        # Half of the Internet, or a provider's whole network, is nobody's line either.
        whole = int(address) % 2 ** (16 if address.version == 4 else 80) == 0
        return whole or any(address in network for network in NOBODY)
    return False


def written_in(picture: bytes) -> list[str]:
    """Text that a picture carries unseen: names of programs, paths, places."""
    chunks = png_chunks(picture)
    found = [f"a PNG chunk {kind.decode()}" for kind in (b"tEXt", b"zTXt", b"iTXt") if kind in chunks]
    # 68 bytes hold the size and the kind of colours, which is all that a browser writes.
    if len(chunks.get(b"eXIf", b"")) > 68:
        found.append("a PNG chunk eXIf")
    if picture[:4] == b"RIFF" and picture[8:12] == b"WEBP":
        at = 12
        while at + 8 <= len(picture):
            kind, size = picture[at:at + 4], struct.unpack("<I", picture[at + 4:at + 8])[0]
            if kind in (b"EXIF", b"XMP "):
                found.append(f"a WebP chunk {kind.decode().strip()}")
            at += 8 + size + size % 2
    if picture[:2] == b"\xff\xd8" and (b"Exif\0\0" in picture or b"http://ns.adobe.com/" in picture):
        found.append("a JPEG with Exif or XMP")
    return found


def png_chunks(data: bytes) -> dict[bytes, bytes]:
    """Of every PNG in there: the icons for macOS and Windows hold several."""
    chunks: dict[bytes, bytes] = {}
    start = data.find(b"\x89PNG\r\n\x1a\n")
    while start >= 0:
        at = start + 8
        while at + 12 <= len(data):
            size, kind = struct.unpack(">I4s", data[at:at + 8])
            chunks[kind] = max(chunks.get(kind, b""), data[at + 8:at + 8 + size], key=len)
            at += 12 + size
            if kind == b"IEND":
                break
        start = data.find(b"\x89PNG\r\n\x1a\n", at)
    return chunks


def problems(where: str, data: bytes) -> list[str]:
    """Everything in one file that must not be public."""
    out, rules = [], IN_TEXTS
    if data[:2] in (b"\xff\xfe", b"\xfe\xff"):
        text = data.decode("utf-16", "replace")
    elif b"\0" in data[:8192]:
        # A picture or a program: only the readable pieces, without the rules that chance would meet.
        out = [f"{where}: {what}" for what in written_in(data)]
        text, rules = "\n".join(piece.decode() for piece in re.findall(rb"[ -~]{8,}", data)), IN_PROGRAMS
    else:
        text = data.decode("utf-8", "replace")
    for kind, rule in rules:
        for m in rule.finditer(text):
            value = next((v for v in m.groups() if v), m[0])
            if not harmless(kind, value, where):
                line = f":{text.count(chr(10), 0, m.start()) + 1}" if rules is IN_TEXTS else ""
                out.append(f"{where}{line}: {kind} {value[:4]}...")
    return out


def git(root: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=root, capture_output=True, check=True).stdout.decode("utf-8", "replace")


def scan_tree(root: Path = ROOT) -> list[str]:
    """What git ignores can never get out with a commit, so it is not read."""
    out = []
    for name in sorted({*git(root, "ls-files", "--cached", "--others", "--exclude-standard", "-z").split("\0")} - {""}):
        p = root / name
        if p.is_symlink():
            out += problems(name, os.readlink(p).encode())
        elif p.is_file():
            out += problems(name, p.read_bytes())
    return out


def scan_history(refs: list[str], root: Path = ROOT) -> list[str]:
    """What was removed again can still be read by everybody who has a clone."""
    if git(root, "rev-parse", "--is-shallow-repository").strip() == "true":
        return ["only a part of the history is here, so it cannot be judged (fetch-depth: 0 in a workflow)"]
    names = dict(line.partition(" ")[::2] for line in git(root, "rev-list", "--objects", *refs, "--").splitlines())
    out = []
    with tempfile.TemporaryFile() as wanted:
        wanted.write("".join(f"{sha}\n" for sha in names).encode())
        wanted.seek(0)
        with subprocess.Popen(["git", "cat-file", "--batch", "--buffer"], cwd=root, stdin=wanted, stdout=subprocess.PIPE) as objects:
            for head in objects.stdout:
                sha, kind, size = head.decode().split()
                data = objects.stdout.read(int(size))
                objects.stdout.read(1)
                if kind == "blob":
                    out += problems(f"{sha[:10]} {names[sha]}", data)
                elif kind in ("commit", "tag"):
                    # Who signs a commit with a name and an address wants both to be read.
                    message = re.sub(rb"(?m)^[\w-]+-by: .*$", b"", data.partition(b"\n\n")[2])
                    out += problems(f"{sha[:10]} message", message)
        if objects.returncode:
            raise SystemExit("git cat-file ended with an error, so the history was not read")
    return out


FORBIDDEN_MEMBERS = ("/tests/", "fixtures/", "sim.rs", ".wg.conf", "lab-ca.key", "CANARY_")


def tar_files(source):
    with tarfile.open(source, "r:*") as tf:
        for m in tf:
            if m.isfile():
                yield m.name, tf.extractfile(m).read()


def package_files(p: Path):
    """Name and content of every file that a package installs or runs."""
    if p.name.endswith((".tar.gz", ".tgz")):
        yield from tar_files(p)
        return
    with tempfile.TemporaryDirectory() as td:
        if p.suffix == ".deb":
            subprocess.run(["ar", "x", str(p.resolve())], cwd=td, check=True)
            for sub in sorted(Path(td).glob("*.tar.*")):
                yield from tar_files(sub)
        elif p.suffix == ".pkg":
            full = Path(td) / "full"
            subprocess.run(["pkgutil", "--expand-full", str(p.resolve()), str(full)], check=True)
            for f in sorted(full.rglob("*")):
                if f.is_file() and not f.is_symlink():
                    yield f.relative_to(full).as_posix(), f.read_bytes()


def scan_packages(folder: Path) -> list[str]:
    if not folder.exists():
        return [f"package dir does not exist: {folder}"]
    out = []
    home = str(Path.home()).encode()
    for p in sorted(folder.iterdir()):
        for name, data in package_files(p) if p.is_file() else ():
            where = f"{p.name}:{name}"
            out += [f"{where}: holds '{part}', which belongs to the tests" for part in FORBIDDEN_MEMBERS if part in name]
            found = problems(where, data)
            # Programs carry the paths of the computer that built them.
            if home in data and not any("home folder" in line for line in found):
                found.append(f"{where}: the home folder of whoever built it")
            out += found
    return out


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--history", nargs="+", metavar="REF", help="read every version that these refs lead to")
    ap.add_argument("--packages", type=Path, metavar="DIR", help="read the packages in this folder")
    args = ap.parse_args()

    found, read = scan_tree(), ["workspace"]
    if args.history:
        found += scan_history(args.history)
        read.append(f"history of {' '.join(args.history)}")
    if args.packages:
        found += scan_packages(args.packages)
        read.append(f"packages in {args.packages}")
        for p in sorted(p.name for p in args.packages.glob("*.rpm")):
            print(f"not read: {p}, only the .deb with the same files")
    if found:
        print("This must not be public. If it is made up, add the exact value to ALLOWED in tools/secret_scan.py:")
        for line in found[:50]:
            print(" -", line)
        if len(found) > 50:
            print(f"   and {len(found) - 50} more")
        return 1
    print(f"secret_scan ok: nothing found ({', '.join(read)})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
