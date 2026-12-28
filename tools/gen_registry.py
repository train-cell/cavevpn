#!/usr/bin/env python3
"""Generate .project/tasks.json from PLAN.md sections 15 and 16.

Parses the binding task registry (section 16) and the edge-case registry
(section 15) directly from PLAN.md so the registry never drifts from the spec.
Preserves platform tracking fields per RUN-01.4.
Run: python3 tools/gen_registry.py
"""
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PLAN = ROOT / "PLAN.md"
OUT = ROOT / ".project" / "tasks.json"

TASK_RE = re.compile(r"^\|\s*(P\d{2}-\d{2})\s*\|(.*)$")
EDGE_RE = re.compile(r"^\|\s*(E\d{2}-\d{2})\s*\|(.*)$")
MILE_RE = re.compile(r"^\|\s*(M\d)\s*·([^|]*)\|(.*)$")

MULTIPLATFORM_TASKS = {
    "P07-01", "P07-02", "P07-03", "P07-04", "P07-05", "P07-06",
    "P09-02", "P09-06", "P12-03", "P12-04", "P13-02", "P13-04", "P13-06",
}


def cells(line):
    return [c.strip() for c in line.strip().strip("|").split("|")]


def default_platforms(tid):
    if tid not in MULTIPLATFORM_TASKS:
        return {}
    return {
        "windows-x64": "pending",
        "macos-arm64": "pending",
        "macos-x64": "pending",
        "linux-x64": "pending",
        "linux-arm64": "pending",
        "lab": "pending",
    }


def main():
    text = PLAN.read_text(encoding="utf-8")
    lines = text.splitlines()

    sec15 = next(i for i, l in enumerate(lines) if l.startswith("## 15."))
    sec16 = next(i for i, l in enumerate(lines) if l.startswith("## 16."))
    sec17 = next(i for i, l in enumerate(lines) if l.startswith("## 17."))

    milestones = {}
    order = []
    for l in lines[sec16:sec17]:
        m = MILE_RE.match(l)
        if m:
            mid, name, rest = m.group(1), m.group(2).strip(), m.group(3)
            ids = re.findall(r"P\d{2}-\d{2}", rest)
            milestones[mid] = {"name": name.strip(), "tasks": ids}
            order.append(mid)

    tasks = {}
    for l in lines[sec16:sec17]:
        m = TASK_RE.match(l)
        if not m:
            continue
        tid = m.group(1)
        c = cells(l)
        deps = [] if c[1] in ("—", "-", "") else [d.strip() for d in c[1].split(",")]
        phase = "P" + tid.split("-")[0][1:]
        tasks[tid] = {
            "id": tid,
            "phase": phase,
            "milestone": None,
            "dependsOn": deps,
            "status": "pending",
            "scope": c[2],
            "files": [],
            "tests": [],
            "evidence": [],
            "revision": None,
            "packageHash": None,
            "platforms": default_platforms(tid),
            "blockers": [],
            "nextAction": None,
            "acceptance": c[3] if len(c) > 3 else "",
        }

    for mid in order:
        for tid in milestones[mid]["tasks"]:
            if tid in tasks and tasks[tid]["milestone"] is None:
                tasks[tid]["milestone"] = mid

    edges = {}
    for l in lines[sec15:sec16]:
        m = EDGE_RE.match(l)
        if not m:
            continue
        eid = m.group(1)
        c = cells(l)
        edges[eid] = {
            "id": eid,
            "family": "E" + eid.split("-")[0][1:],
            "status": "pending",
            "case": c[1],
            "how": c[2],
            "expected": c[3] if len(c) > 3 else "",
            "tests": [],
            "evidence": [],
            "revision": None,
            "notes": None,
        }

    missing_ms = [t for t, v in tasks.items() if v["milestone"] is None]
    doc = {
        "schemaVersion": 1,
        "source": "PLAN.md sections 15-16",
        "generatedBy": "tools/gen_registry.py",
        "milestoneOrder": order,
        "milestones": milestones,
        "tasks": [tasks[k] for k in sorted(tasks)],
        "edgeCases": [edges[k] for k in sorted(edges)],
    }
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"tasks={len(tasks)} edges={len(edges)} milestones={order}")
    if missing_ms:
        print("WARNING tasks without milestone:", missing_ms)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
