#!/usr/bin/env python3
"""Checks that a pull request from a stranger can gain nothing from the workflows.

Rules for every file in .github/workflows:
  - no trigger that runs with the rights of the repository on code of a stranger
    (pull_request_target, workflow_run, issue_comment)
  - "permissions: {}" at the top, and jobs that only read
  - a job that uses a secret or an environment never runs for a pull request
  - actions are pinned to a full commit
  - no runner of our own, which would keep what a stranger leaves behind
  - text that a stranger chooses (title, branch, body) is never part of a script

It reads lines instead of YAML, so it needs nothing installed. What it cannot read it
refuses.
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TRIGGERS = ("pull_request_target", "workflow_run", "issue_comment", "repository_dispatch", "discussion_comment")
CHOSEN = r"github\.(?:head_ref|event\.(?:pull_request\.(?:title|body|head\.(?:ref|label|repo))|issue|comment|review|head_commit|commits|pages))"
NOT_FOR_PULLS = "github.event_name != 'pull_request'"


def jobs(text: str) -> dict[str, str]:
    """The text of each job by its name."""
    body = re.split(r"^jobs:\s*$", text, maxsplit=1, flags=re.M)
    if len(body) != 2:
        return {}
    parts = re.split(r"^  ([\w-]+):\s*$", body[1], flags=re.M)
    return dict(zip(parts[1::2], parts[2::2]))


def problems(name: str, text: str) -> list[str]:
    out: list[str] = []
    text = re.sub(r"(^|\s)#.*$", r"\1", text, flags=re.M)  # comments grant nothing
    say = lambda what: out.append(f"{name}: {what}")
    for trigger in TRIGGERS:
        if re.search(rf"\b{trigger}\b", text.split("\njobs:")[0]):
            say(f"the trigger {trigger} gives a stranger's code the rights of the repository")
    if not re.search(r"^permissions:\s*\{\}\s*$", text, re.M):
        say('"permissions: {}" is missing at the top')
    if re.search(r"^\s*permissions:\s*(?:write-all|read-all)", text, re.M) or re.search(r"""^\s+["']?[\w-]+["']?\s*:\s*["']?write["']?\s*$|^\s*permissions:.*\bwrite\b""", text, re.M):
        say("a job may write")
    found = jobs(text)
    if not found:
        say("no jobs could be read")
    for job, body in found.items():
        condition = re.search(r"^    if:\s*(.+)$", body, re.M)
        apart = condition is not None and condition.group(1).strip() == NOT_FOR_PULLS
        if not re.search(r"^    permissions:\s*$", body, re.M):
            say(f"the job {job} does not name its permissions")
        if re.search(r"\$\{\{[^}]*\bsecrets\b|^\s*secrets:|^    environment:", body, re.M) and not apart:
            say(f"the job {job} uses a secret and is not kept from pull requests with: if: {NOT_FOR_PULLS}")
        if re.search(r"runs-on:.*self-hosted", body):
            say(f"the job {job} runs on a computer of our own")
    for action in re.findall(r"uses:\s*(\S+)", text):
        if not action.startswith("./") and not re.search(r"@[0-9a-f]{40}$", action):
            say(f"{action} is not pinned to a commit")
    for used in re.findall(r"\$\{\{(.*?)\}\}", text, re.S):
        if re.search(CHOSEN, used) or re.search(r"toJSON\(\s*github(?:\.event)?\s*\)", used, re.I) or "github.event[" in used:
            say(f"text of a stranger is used in ${{{{{used}}}}}")
    return out


def main() -> int:
    files = sorted((ROOT / ".github" / "workflows").glob("*.y*ml"))
    found = [p for f in files for p in problems(f.name, f.read_text(encoding="utf-8"))]
    for line in found:
        print(line, file=sys.stderr)
    print(f"workflows: {len(files)}, problems: {len(found)}")
    return 1 if found or not files else 0


if __name__ == "__main__":
    sys.exit(main())
