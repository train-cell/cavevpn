#!/usr/bin/env python3
"""Writes the feature matrix from features.json and refuses claims without a proof.

  python3 tools/feature_matrix.py           write docs/feature-matrix.md and docs/el/feature-matrix.md
  python3 tools/feature_matrix.py --check   check the claims and that both pages are up to date

A status is only as good as its proof. "verified" needs at least one test, and every
named test must exist in the repository. The status belongs to one kind of computer:
a test that ran on Linux says nothing about Windows.

"stage" and "tests" in features.json are numbers of a plan that is not in this
repository. The pages leave them out, because they mean nothing to a reader.
"""
from __future__ import annotations

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
PLATFORMS = ("linux-arm64", "linux-x64", "macos-arm64", "windows-x64")
SOURCE = ("source", "url", "checkedAt")
STATUSES = ("verified", "implemented_unverified", "planned", "not_applicable")
# What the owner asked for and no product was the example of. These rows name no source.
LISTS = ("services", "tools", "own")
FIELDS = ("id", "source", "url", "checkedAt", "what", "limit", "privacy", "needs", "stage", "platforms", "tests", "proof")

WORDS = {
    "en": {
        "title": "Feature matrix",
        "other": "Ελληνικά: [docs/el/feature-matrix.md](el/feature-matrix.md)",
        "intro": "What Cave VPN offers next to the 31 services and 10 self-hosted tools that were studied on {date}. "
                 "The trade names only say where an example came from. Nothing here is a claim about those products today.",
        "how": "This page is written by `python3 tools/feature_matrix.py` from `features.json`. "
               "A feature is *verified* on a kind of computer only when a named test of this repository proved it there. "
               "Everything else says so.",
        "services": "Services", "tools": "Self-hosted tools", "own": "Asked for without an example",
        "head": ("Feature", "Seen at", "What Cave VPN does", "Known limit", "Privacy", "Needs", "Status"),
        "proof": "Proof", "proofHead": ("Feature", "Tests in this repository"),
        "verified": "verified", "implemented_unverified": "built, not verified", "planned": "planned", "not_applicable": "does not apply",
        "none": "none yet",
        "linux-arm64": "Linux arm64", "linux-x64": "Linux x86_64", "macos-arm64": "macOS arm64", "windows-x64": "Windows x64",
    },
    "el": {
        "title": "Πίνακας λειτουργιών",
        "other": "English: [docs/feature-matrix.md](../feature-matrix.md)",
        "intro": "Τι προσφέρει το Cave VPN δίπλα στις 31 υπηρεσίες και τα 10 εργαλεία που μελετήθηκαν στις {date}. "
                 "Οι εμπορικές ονομασίες λένε μόνο από πού προήλθε το κάθε παράδειγμα. Δεν περιγράφουν τα προϊόντα αυτά όπως είναι σήμερα.",
        "how": "Τη σελίδα τη γράφει το `python3 tools/feature_matrix.py` από το `features.json`. "
               "Μια λειτουργία είναι *επαληθευμένη* σε ένα είδος υπολογιστή μόνο όταν την απέδειξε εκεί ένα τεστ που ονομάζεται εδώ. "
               "Για όλα τα άλλα η σελίδα το λέει.",
        "services": "Υπηρεσίες", "tools": "Εργαλεία για δική σου εγκατάσταση", "own": "Ζητήθηκαν χωρίς παράδειγμα",
        "head": ("Λειτουργία", "Παράδειγμα από", "Τι κάνει το Cave VPN", "Γνωστό όριο", "Ιδιωτικότητα", "Χρειάζεται", "Κατάσταση"),
        "proof": "Αποδείξεις", "proofHead": ("Λειτουργία", "Τεστ στο αποθετήριο"),
        "verified": "επαληθευμένο", "implemented_unverified": "υπάρχει, δεν έχει επαληθευτεί", "planned": "αργότερα", "not_applicable": "δεν αφορά",
        "none": "καμία ακόμη",
        "linux-arm64": "Linux arm64", "linux-x64": "Linux x86_64", "macos-arm64": "macOS arm64", "windows-x64": "Windows x64",
    },
}


def proof_exists(proof: str) -> bool:
    path, _, name = proof.partition("::")
    file = ROOT / path
    if not file.is_file():
        return False
    if not name:
        return True
    text = file.read_text(encoding="utf-8")
    if file.suffix == ".go":
        return re.search(rf"^func {re.escape(name)}\(", text, re.M) is not None
    if file.suffix == ".py":
        return re.search(rf"^def {re.escape(name)}\(", text, re.M) is not None
    return f'"{name}"' in text


def every(data: dict) -> list[dict]:
    return [row for key in LISTS for row in data[key]]


def problems(data: dict) -> list[str]:
    out: list[str] = []
    rows = every(data)
    own = {row.get("id") for row in data["own"]}
    ids = [row.get("id") for row in rows]
    out += [f"{i}: used twice" for i in sorted({i for i in ids if ids.count(i) > 1})]
    if (len(data["services"]), len(data["tools"])) != (31, 10):
        out.append("the plan names 31 services and 10 tools")
    for row in rows:
        name = row.get("id", "?")
        missing = [field for field in FIELDS if field not in row and not (name in own and field in SOURCE)]
        out += [f"{name}: {field} is missing" for field in missing]
        if missing:
            continue
        out += [f"{name}: {field} needs Greek and English" for field in ("what", "limit", "privacy", "needs") if not (row[field].get("en") and row[field].get("el"))]
        if set(row["platforms"]) != set(PLATFORMS):
            out.append(f"{name}: needs a status for each of {', '.join(PLATFORMS)}")
        out += [f"{name}: unknown status {s}" for s in row["platforms"].values() if s not in STATUSES]
        if "verified" in row["platforms"].values() and not row["proof"]:
            out.append(f"{name}: verified without a proof")
        out += [f"{name}: this test does not exist: {proof}" for proof in row["proof"] if not proof_exists(proof)]
    return out


def status(row: dict, words: dict) -> str:
    groups: dict[str, list[str]] = {}
    for platform in PLATFORMS:
        groups.setdefault(row["platforms"][platform], []).append(words[platform])
    if len(groups) == 1:
        return words[next(iter(groups))]
    return "<br>".join(f"{words[s]}: {', '.join(groups[s])}" for s in STATUSES if s in groups)


def page(data: dict, lang: str) -> str:
    words = WORDS[lang]
    cell = lambda text: text.replace("|", "\\|")
    out = [f"# {words['title']}", "", words["other"], "", words["intro"].format(date=data["checkedAt"]), "", words["how"], ""]
    for key in LISTS:
        head = [word for i, word in enumerate(words["head"]) if key != "own" or i != 1]
        out += [f"## {words[key]}", "", "| " + " | ".join(head) + " |", "|" + "---|" * len(head)]
        for row in data[key]:
            out.append("| " + " | ".join(cell(c) for c in (
                f"`{row['id']}`", *([] if key == "own" else [f"[{row['source']}]({row['url']})"]), row["what"][lang], row["limit"][lang], row["privacy"][lang], row["needs"][lang],
                status(row, words))) + " |")
        out.append("")
    out += [f"## {words['proof']}", "", "| " + " | ".join(words["proofHead"]) + " |", "|" + "---|" * len(words["proofHead"])]
    for row in every(data):
        out.append(f"| `{row['id']}` | " + ("<br>".join(f"`{cell(p)}`" for p in row["proof"]) or words["none"]) + " |")
    return "\n".join(out) + "\n"


def main() -> int:
    data = json.loads((ROOT / "features.json").read_text(encoding="utf-8"))
    found = problems(data)
    pages = {ROOT / "docs" / "feature-matrix.md": page(data, "en"), ROOT / "docs" / "el" / "feature-matrix.md": page(data, "el")} if not found else {}
    if "--check" in sys.argv[1:]:
        found += [f"{path.relative_to(ROOT)} is out of date, run tools/feature_matrix.py" for path, text in pages.items()
                  if not path.is_file() or path.read_text(encoding="utf-8") != text]
    else:
        for path, text in pages.items():
            path.write_text(text, encoding="utf-8")
    for line in found:
        print(line, file=sys.stderr)
    rows = every(data)
    print(f"features: {len(rows)}, verified somewhere: {sum('verified' in r['platforms'].values() for r in rows)}, problems: {len(found)}")
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
