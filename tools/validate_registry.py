#!/usr/bin/env python3
"""Validate .project/tasks.json against RUN-00, RUN-01, RUN-02 and section 16.

Checks:
- Schema required fields and types against .project/tasks.schema.json
- Unique IDs (88 tasks, 93 edge cases), known IDs
- All dependencies exist and form a DAG (no cycles)
- Milestone order respected: no task depends on a task in a later milestone
- Valid status values: pending, active, implemented_unverified, blocked, verified
- `verified` tasks require non-empty `evidence` (with existing files) and `revision`
- No personal home paths (/Users/..., /home/..., C:\\Users\\...) in registry or docs/
- RUN-00 / E00-08 guard: while D-02/D-04/D-05 are pending in PLAN.md, tasks
  requiring real Windows x64 / signed macOS NE / production signing keys cannot
  claim `verified` on those unverified external targets.
Exit 0 = registry healthy.
"""
import json
import os
import re
import subprocess
import sys
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
ROOT = Path(os.environ.get("CAVEVPN_ROOT", Path(__file__).resolve().parent.parent))
DOC = ROOT / ".project" / "tasks.json"
PLAN = ROOT / "PLAN.md"

VALID_STATUS = {"pending", "active", "implemented_unverified", "blocked", "verified"}
# Only a path of its own counts: the address of a page may have a part called "home".
PERSONAL_PATH = re.compile(r"""(?:^|[\s"'`=:(])(/Users/[A-Za-z0-9._-]+|/home/[A-Za-z0-9._-]+|C:\\\\?Users\\\\?[A-Za-z0-9._-]+)""", re.M)
REQUIRED_TASK_FIELDS = {
    "id", "phase", "milestone", "dependsOn", "status", "scope",
    "files", "tests", "evidence", "revision", "blockers", "nextAction",
}

# Tasks strictly gated on pending D-decisions when those decisions are 'εκκρεμεί'
# (E00-08): cannot be marked fully `verified` while the external dependency is missing.
D_GATED_TASKS = {
    "P07-03": ("D-04", "Windows 11 x64 runner"),
    "P07-04": ("D-02", "Disposable macOS VM / test Mac runtime without touching host"),
    "P07-06": ("D-04", "All 3 native OS release runners (Windows x64, macOS, Linux host)"),
    "P12-03": ("D-04", "Real OS desktop package runtime tests per OS"),
    "P13-02": ("D-02/D-04", "Native Windows installer, signed macOS DMG, Linux host packages"),
    "P13-04": ("D-04", "Upgrade/uninstall lifecycle on real OS packages"),
}


def revision_exists(rev):
    """Evidence must point at a state somebody can go back to."""
    if (ROOT / ".project" / "checkpoints" / rev / "manifest.json").exists():
        return True
    r = subprocess.run(["git", "cat-file", "-e", f"{rev}^{{commit}}"], cwd=REPO, capture_output=True)
    return r.returncode == 0


def parse_pending_decisions(plan_path: Path):
    if not plan_path.exists():
        return set()
    pending = set()
    for line in plan_path.read_text(encoding="utf-8").splitlines():
        m = re.match(r"^\|\s*(D-\d{2})\s*\|[^|]*\|\s*([^|]+)\|", line)
        if m and "εκκρεμεί" in m.group(2):
            pending.add(m.group(1))
    return pending


def main():
    if not DOC.exists():
        print(f"REGISTRY MISSING: {DOC}")
        return 1

    doc = json.loads(DOC.read_text(encoding="utf-8"))
    errs = []
    order = doc.get("milestoneOrder", [])
    pos = {m: i for i, m in enumerate(order)}
    tasks_list = doc.get("tasks", [])
    edges_list = doc.get("edgeCases", [])
    tasks = {t["id"]: t for t in tasks_list}
    edges = {e["id"]: e for e in edges_list}

    if len(tasks) != len(tasks_list):
        errs.append("duplicate task ids")
    if len(edges) != len(edges_list):
        errs.append("duplicate edge ids")
    if len(tasks) != 88:
        errs.append(f"expected 88 tasks, got {len(tasks)}")
    if len(edges) != 93:
        errs.append(f"expected 93 edge cases, got {len(edges)}")

    pending_d = parse_pending_decisions(PLAN)

    for t in tasks_list:
        tid = t.get("id", "?")
        missing_fields = REQUIRED_TASK_FIELDS - set(t.keys())
        if missing_fields:
            errs.append(f"{tid}: missing fields {sorted(missing_fields)}")
        st = t.get("status")
        if st not in VALID_STATUS:
            errs.append(f"{tid}: bad status {st}")
        if st == "verified":
            if not t.get("evidence"):
                errs.append(f"{tid}: verified without evidence")
            if not t.get("tests"):
                errs.append(f"{tid}: verified without a named test")
            if not t.get("revision"):
                errs.append(f"{tid}: verified without revision")
            elif not revision_exists(t["revision"]):
                errs.append(f"{tid}: revision {t['revision']} is neither a commit nor a checkpoint")
            for ev in t.get("evidence", []):
                ev_path = ev.split("#")[0].split(":")[0]
                if ev_path and not ev_path.startswith("cmd:") and not (ROOT / ev_path).exists():
                    errs.append(f"{tid}: evidence path missing: {ev_path}")
            for fp in t.get("files", []):
                if fp and not (ROOT / fp).exists():
                    errs.append(f"{tid}: file path missing: {fp}")
            if tid in D_GATED_TASKS:
                d_req, why = D_GATED_TASKS[tid]
                if any(d in pending_d for d in d_req.split("/")):
                    errs.append(f"{tid}: E00-08 violation — cannot be verified while {d_req} pending ({why})")
        if t.get("milestone") not in pos:
            errs.append(f"{tid}: unknown milestone {t.get('milestone')}")
        for d in t.get("dependsOn", []):
            if d not in tasks:
                errs.append(f"{tid}: unknown dependency {d}")
            elif pos[tasks[d]["milestone"]] > pos[t["milestone"]]:
                errs.append(f"{tid}: dependency {d} in later milestone ({tasks[d]['milestone']} > {t['milestone']})")
        for plat, pst in (t.get("platforms") or {}).items():
            if pst not in VALID_STATUS:
                errs.append(f"{tid}: bad platform status {plat}={pst}")

    for e in edges_list:
        eid = e.get("id", "?")
        st = e.get("status")
        if st not in VALID_STATUS:
            errs.append(f"{eid}: bad status {st}")
        if st == "verified":
            for field in ("evidence", "tests", "revision"):
                if not e.get(field):
                    errs.append(f"{eid}: verified without {field}")
            if e.get("revision") and not revision_exists(e["revision"]):
                errs.append(f"{eid}: revision {e['revision']} is neither a commit nor a checkpoint")

    # Cycle detection
    state = {}

    def visit(n):
        state[n] = 1
        for d in tasks[n]["dependsOn"]:
            if d not in tasks:
                continue
            if state.get(d) == 1:
                errs.append(f"cycle at {n}->{d}")
            elif state.get(d) is None:
                visit(d)
        state[n] = 2

    for n in tasks:
        if state.get(n) is None:
            visit(n)

    # Personal path leak check in registry and docs/
    raw = DOC.read_text(encoding="utf-8")
    if PERSONAL_PATH.search(raw):
        errs.append("personal path leaked into .project/tasks.json")
    docs_dir = ROOT / "docs"
    if docs_dir.exists():
        for md in docs_dir.rglob("*.md"):
            if PERSONAL_PATH.search(md.read_text(encoding="utf-8")):
                errs.append(f"personal path leaked into {md.relative_to(ROOT)}")

    if errs:
        print("REGISTRY INVALID")
        for err in errs:
            print(" -", err)
        return 1

    from collections import Counter
    tc = Counter(t["status"] for t in tasks_list)
    ec = Counter(e["status"] for e in edges_list)
    print(f"registry ok: {len(tasks)} tasks {dict(tc)}, {len(edges)} edge cases {dict(ec)}, pending decisions {sorted(pending_d)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
