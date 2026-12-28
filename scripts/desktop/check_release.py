#!/usr/bin/env python3
"""Looks inside a finished desktop program for things that must not ship.

    python3 scripts/desktop/check_release.py PROGRAM [FOLDER_OF_THE_INTERFACE]

With the folder it also checks that the program carries exactly this interface
and not one that an earlier build left behind.

Reads the bytes of the program, so it judges what people get and not what the
build was supposed to do.
"""
import os
import re
import sys
from pathlib import Path

FORBIDDEN = {
    b"cavevpn-test-agent": "the test agent",
    b"not-for-release": "the test agent",
    b"CAVEVPN_AGENT_SOCKET": "the switch to another agent",
    b"CAVEVPN_TIMING": "the measuring output",
    b"CAVEVPN_KEEP_HIDDEN": "a test switch",
    b"CAVEVPN_PICTURE": "the switch that saves pictures",
    b"dns.explain\", { name: `probe": "the probe page",
    b"127.0.0.1:1420": "the development server",
    b"PRIVATE KEY-----": "a private key",
}
# Folders of the person who built it. /src and /cargo are what the build
# script puts in their place.
HOMES = re.compile(rb"(?:/Users/|/home/|/root/|[A-Z]:\\Users\\)[A-Za-z0-9._-]+")


def main() -> int:
    if len(sys.argv) not in (2, 3):
        print(__doc__, file=sys.stderr)
        return 2
    path = Path(sys.argv[1])
    content = path.read_bytes()
    problems = [f"{what} ({mark.decode()})" for mark, what in FORBIDDEN.items() if mark in content]
    problems += sorted({f"a folder of the builder: {m.group().decode()}" for m in HOMES.finditer(content)})
    if not problems and b"agent_call" not in content:
        # Compressed or not our program: then a clean result means nothing.
        problems.append("nothing recognisable, so this check proves nothing")
    if len(sys.argv) == 3:
        folder = Path(sys.argv[2])
        # The names carry a checksum of the content.
        files = [f"/{f.relative_to(folder).as_posix()}".encode() for f in folder.rglob("*") if f.is_file() and f.parent.name == "assets"]
        problems += [f"an older interface, without {name.decode()}" for name in files if name not in content][:3]
        if not files:
            problems.append("no interface that could be compared, the folder is empty")
    for problem in problems:
        print(f"{path.name} contains {problem}")
    if not problems:
        print(f"release ok: {path.name}, {os.path.getsize(path)} bytes, nothing that must stay behind")
    return 1 if problems else 0


if __name__ == "__main__":
    sys.exit(main())
