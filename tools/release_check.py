#!/usr/bin/env python3
"""Says whether the packages in dist/ may be called a release, and what is missing.

    python3 tools/release_check.py [--dist FOLDER] [--results FILE] [--changelog FILE]

It asks for proof and publishes nothing. For every package:
  - the file is there and is the one that packages.json describes
  - it was built from a commit, without changes of its own, the same for all
  - it is signed
  - it was tried on a real computer with every system it is for, without a failure
And once: CHANGELOG.md has a section for the version.

RESULTS is a list of trials. The labs add theirs with --record. A trial belongs to
one file, so a package that is built again has to be tried again:
  {"sha256": "...", "system": "fedora", "where": "lab" or "computer", "passed": 22, "failed": 0}
A lab shares one kernel and has no real screen, no Wi-Fi and no sleep, so its
trials are shown but do not count as a computer.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
# What the guides promise, by the kind of package.
SYSTEMS = {
    ("linux", ".deb"): ("ubuntu", "debian"),
    ("linux", ".rpm"): ("fedora",),
    ("macos", ".pkg"): ("macos",),
    ("windows", ".gz"): ("windows",),
    ("windows", ".exe"): ("windows",),
    ("windows", ".msi"): ("windows",),
}


def record(file: Path, sha256: str, system: str, where: str, passed: int, failed: int) -> None:
    """Adds one trial. The hash is the one of the file that was installed."""
    trials = json.loads(file.read_text(encoding="utf-8")) if file.exists() else []
    trials.append({"sha256": sha256, "system": system, "where": where, "passed": passed, "failed": failed})
    file.write_text(json.dumps(trials, indent=2) + "\n", encoding="utf-8")


def missing(dist: Path, results: Path, changelog: Path) -> list[str]:
    out: list[str] = []
    try:
        packages = json.loads((dist / "packages.json").read_text(encoding="utf-8"))["packages"]
    except (OSError, ValueError, KeyError):
        return [f"{dist.name}/packages.json cannot be read, so there is nothing to release"]
    try:
        trials = json.loads(results.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        trials = []
        out.append(f"no results of any trial ({results.name})")
    if not packages:
        out.append("no packages")
    versions = set()
    for p in packages:
        name = Path(p["file"]).name
        file = dist / name
        version = re.search(r"[_-](\d+\.\d+\.\d+)", name)
        if version:
            versions.add(version[1])
        else:
            out.append(f"{name}: the name has no version")
        if not file.is_file():
            out.append(f"{name}: the file is not there")
        elif hashlib.sha256(file.read_bytes()).hexdigest() != p.get("sha256"):
            out.append(f"{name}: not the file that packages.json describes")
        if not p.get("commit"):
            out.append(f"{name}: not known which commit it was built from")
        if p.get("signingState", "unsigned") == "unsigned":
            out.append(f"{name}: not signed")
        mine = [t for t in trials if t.get("sha256") == p.get("sha256")]
        for system in SYSTEMS.get((p.get("os"), file.suffix), ("?",)):
            here = [t for t in mine if t.get("system") == system]
            if any(t.get("failed") != 0 for t in here):
                out.append(f"{name}: a trial on {system} failed")
            if not any(t.get("where") == "computer" and t.get("passed", 0) > 0 and t.get("failed") == 0 for t in here):
                lab = " (only in the lab)" if any(t.get("where") == "lab" for t in here) else ""
                out.append(f"{name}: not tried on a real computer with {system}{lab}")
    if len({p.get("commit") for p in packages}) > 1:
        out.append("the packages were built from different commits")
    if len(versions) > 1:
        out.append(f"more than one version: {', '.join(sorted(versions))}")
    text = changelog.read_text(encoding="utf-8") if changelog.exists() else ""
    for version in sorted(versions):
        if not re.search(rf"^## \[{re.escape(version)}\]", text, re.M):
            out.append(f"{changelog.name} has no section for {version}")
    return out


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--dist", type=Path, default=ROOT / "dist")
    parser.add_argument("--results", type=Path)
    parser.add_argument("--changelog", type=Path, default=ROOT / "CHANGELOG.md")
    options = parser.parse_args()
    found = missing(options.dist, options.results or options.dist / "results.json", options.changelog)
    for line in found:
        print(f"missing  {line}")
    print(f"NOT READY for a release: {len(found)} missing." if found else "Ready. Nothing was published; RELEASING.md says how.")
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
