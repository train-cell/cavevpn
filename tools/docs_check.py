#!/usr/bin/env python3
"""Checks that the documents point at things that exist.

Links to files and headings, paths in the text, the actions of tools/task.py, that every
guide exists in Greek and English, and that the two versions of a decision link to each
other.
"""
from __future__ import annotations

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FOLDERS = "docs|tools|scripts|deploy|apps|packages|internal|cmd|native|crates|api|tests|data"


def anchors(file: Path) -> set[str]:
    seen: set[str] = set()
    for title in re.findall(r"^#+ (.*)$", file.read_text(encoding="utf-8"), re.M):
        slug = re.sub(r"[^\w\s-]", "", re.sub(r"[`*]", "", title.strip().lower())).replace(" ", "-")
        seen.add(slug)
    return seen


def main() -> int:
    listed = subprocess.run(["git", "ls-files", "-co", "--exclude-standard", "*.md"], cwd=ROOT, capture_output=True, text=True, check=True).stdout.split("\n")
    files = [ROOT / f for f in listed if f and f != "THIRD_PARTY_NOTICES.md" and (ROOT / f).is_file()]
    actions = set(re.findall(r'^        "([a-z-]+)": ', (ROOT / "tools/task.py").read_text(encoding="utf-8"), re.M))
    wrong: list[str] = []
    for file in files:
        name, text = file.relative_to(ROOT), file.read_text(encoding="utf-8")
        for link in re.findall(r"\]\(([^)\s]+)\)", text):
            if re.match(r"(https?|mailto):", link):
                continue
            path, _, anchor = link.partition("#")
            target = file.parent / path if path else file
            if not target.exists():
                wrong.append(f"{name}: {link} does not exist")
            elif anchor and target.suffix == ".md" and anchor not in anchors(target):
                wrong.append(f"{name}: {link} names no heading")
        for path in re.findall(rf"`(?:python3 |bash |sh )?((?:{FOLDERS})/[\w./@-]*[\w/])", text):
            if not (ROOT / path).exists():
                wrong.append(f"{name}: {path} does not exist")
        for path in re.findall(rf"^(?:sudo )?(?:python3 |bash |sh )?((?:{FOLDERS})/[\w./-]+\.(?:py|sh|mjs))", text, re.M):
            if not (ROOT / path).exists():
                wrong.append(f"{name}: {path} does not exist")
        wrong += [f"{name}: tools/task.py has no action {a}" for a in re.findall(r"tools/task\.py ([a-z-]+)", text) if a not in actions]
    for lang, other in (("en", "el"), ("el", "en")):
        for file in (ROOT / "docs" / lang).glob("*.md"):
            twin = ROOT / "docs" / other / file.name
            if not twin.is_file() and not (ROOT / "docs" / file.name).is_file():
                wrong.append(f"docs/{lang}/{file.name} is missing in docs/{other}")
    for here, there, link in (("docs/adr", "docs/el/adr", "../el/adr"), ("docs/el/adr", "docs/adr", "../../adr")):
        for file in sorted((ROOT / here).glob("*.md")):
            if not (ROOT / there / file.name).is_file():
                wrong.append(f"{here}/{file.name} is missing in {there}")
            elif f"]({link}/{file.name})" not in file.read_text(encoding="utf-8"):
                wrong.append(f"{here}/{file.name} does not link to {there}/{file.name}")
    for line in wrong:
        print(line, file=sys.stderr)
    print(f"documents: {len(files)}, problems: {len(wrong)}")
    return 1 if wrong else 0


if __name__ == "__main__":
    sys.exit(main())
