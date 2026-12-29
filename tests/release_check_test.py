#!/usr/bin/env python3
"""One missing proof is enough: tools/release_check.py must refuse and say which."""
import hashlib
import json
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
from release_check import missing, record  # noqa: E402

NAMES = {"cave-vpn_1.2.3_arm64.deb": "linux", "cave-vpn-1.2.3-1.aarch64.rpm": "linux", "cavevpn_1.2.3_macos-arm64.pkg": "macos"}
TRIED = [("cave-vpn_1.2.3_arm64.deb", "ubuntu"), ("cave-vpn_1.2.3_arm64.deb", "debian"), ("cave-vpn-1.2.3-1.aarch64.rpm", "fedora"), ("cavevpn_1.2.3_macos-arm64.pkg", "macos")]


def look(change=lambda dist, packages: None, tried=TRIED, where="computer", failed=0, section="1.2.3"):
    with tempfile.TemporaryDirectory() as folder:
        dist = Path(folder)
        packages = []
        for name, system in NAMES.items():
            (dist / name).write_text(name)
            packages.append({"file": f"dist/{name}", "sha256": hashlib.sha256(name.encode()).hexdigest(), "os": system, "signingState": "signed", "commit": "a" * 40})
        for name, system in tried:
            record(dist / "results.json", hashlib.sha256(name.encode()).hexdigest(), system, where, 5, failed)
        change(dist, packages)
        (dist / "packages.json").write_text(json.dumps({"packages": packages}))
        (dist / "CHANGELOG.md").write_text(f"## [Unreleased]\n\n## [{section}] - 2027-01-01\n")
        return missing(dist, dist / "results.json", dist / "CHANGELOG.md")


def built_again(dist, packages):
    (dist / "cave-vpn_1.2.3_arm64.deb").write_text("new")
    packages[0]["sha256"] = hashlib.sha256(b"new").hexdigest()


assert look() == [], look()
BROKEN = {
    "not signed": lambda: look(lambda d, p: p[2].update(signingState="unsigned")),
    "the file is not there": lambda: look(lambda d, p: (d / "cavevpn_1.2.3_macos-arm64.pkg").unlink()),
    "not the file that": lambda: look(lambda d, p: (d / "cave-vpn_1.2.3_arm64.deb").write_text("changed")),
    "not known which commit": lambda: look(lambda d, p: p[0].update(commit=None)),
    "different commits": lambda: look(lambda d, p: p[0].update(commit="b" * 40)),
    "computer with debian": lambda: look(tried=[t for t in TRIED if t[1] != "debian"]),
    "with macos (only in the lab)": lambda: look(where="lab"),
    "a trial on fedora failed": lambda: look(failed=1),
    "computer with ubuntu": lambda: look(built_again),  # a new file has not been tried
    "no results": lambda: look(lambda d, p: (d / "results.json").unlink()),
    "no section for 1.2.3": lambda: look(section="1.2.2"),
    "no packages": lambda: look(lambda d, p: p.clear()),
}
for wanted, run in BROKEN.items():
    found = run()
    assert any(wanted in line for line in found), (wanted, found)
with tempfile.TemporaryDirectory() as empty:
    assert missing(Path(empty), Path(empty) / "r", Path(empty) / "c")
print(f"release_check_test ok ({len(BROKEN) + 1} unfinished releases refused)")
