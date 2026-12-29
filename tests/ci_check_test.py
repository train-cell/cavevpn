#!/usr/bin/env python3
"""Every rule of tools/ci_check.py has to refuse a workflow that breaks it."""
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
from ci_check import problems  # noqa: E402

SHA = "11bd71901bbe5b1630ceea73d27597364c9af683"
GOOD = f"""name: CI
on:
  push:
  pull_request:
permissions: {{}}
jobs:
  test:
    runs-on: ubuntu-latest
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@{SHA} # v4
      - run: echo ${{{{ github.ref }}}}
  sign:
    if: github.event_name != 'pull_request'
    runs-on: ubuntu-latest
    permissions:
      contents: read
    steps:
      - run: sign
        env:
          KEY: ${{{{ secrets.KEY }}}}
"""
BAD = {
    "trigger": ("  pull_request:\n", "  pull_request_target:\n"),
    "is missing at the top": ("permissions: {}\n", ""),
    "may write": ("      contents: read\n", "      contents: write\n"),
    "a job may write": ("      contents: read\n", '      "contents": "write"\n'),
    "job may write": ("    permissions:\n      contents: read\n", "    permissions: { contents: write }\n"),
    "does not name its permissions": ("    permissions:\n      contents: read\n    steps:\n      - uses", "    steps:\n      - uses"),
    "not kept from pull requests": ("    if: github.event_name != 'pull_request'\n", ""),
    "uses a secret": ("    if: github.event_name != 'pull_request'\n", "    if: github.event_name != 'pull_request' || true\n"),
    "computer of our own": ("    runs-on: ubuntu-latest\n", "    runs-on: [self-hosted, linux]\n"),
    "not pinned": (f"@{SHA}", "@v4"),
    "text of a stranger": ("github.ref ", "github.event.pull_request.title "),
    "of a stranger is used": ("github.ref ", "toJSON(github.event) "),
    "a stranger is used in": ("github.ref ", "github.event['issue'].title "),
    "no jobs": ("jobs:\n", "work:\n"),
}

assert problems("good", GOOD) == [], problems("good", GOOD)
for wanted, (old, new) in BAD.items():
    assert old in GOOD, wanted
    found = problems("bad", GOOD.replace(old, new, 1))
    assert any(wanted in p for p in found), (wanted, found)
# A new file with browser tests must not be forgotten. The pictures belong to one
# kind of computer, so they stay out.

line = next(x for x in (ROOT / ".github/workflows/ci.yml").read_text().splitlines() if "@cavevpn/desktop exec playwright test" in x)
for spec in (ROOT / "tests/ui").glob("*.spec.ts"):
    name = spec.name.split(".")[0]
    assert name == "visual" or f" {name}" in line, f"{spec.name} does not run in the workflow"
print(f"ci_check_test ok ({len(BAD)} broken workflows refused)")
