#!/usr/bin/env python3
"""Writes the feature matrix from features.json and refuses claims without a proof.

  python3 tools/feature_matrix.py           write docs/feature-matrix.md and docs/el/feature-matrix.md
  python3 tools/feature_matrix.py --check   check the claims and that both pages are up to date

A status is only as good as its proof, and it says where the proof ran. "lab" needs a
scenario of a lab, "hosted" one of tools/real-systems for that very system, and every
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
# From the best proof to none. "desktop" is a computer that somebody uses every day.
PROVEN = ("desktop", "hosted", "lab", "tests")
STATUSES = (*PROVEN, "implemented_unverified", "planned", "rejected", "not_applicable")
# What the owner asked for, and what no single product was the example of, names no source.
LISTS = ("services", "tools", "own", "suites")
UNSOURCED = ("own", "suites")
FIELDS = ("id", *SOURCE, "what", "platforms", "tests", "proof")
# What a reader needs to know depends on whether it exists.
TEXTS = {"built": ("limit", "privacy", "needs"), "planned": ("needs", "privacy"), "rejected": ("why",)}
LABS = ("tools/lab/", "tools/lab-engine/", "tools/lab-gateway/", "tests/lab/")
REAL = {"macos-arm64": "tools/real-systems/macos.py", "windows-x64": "tools/real-systems/windows.py"}

WORDS = {
    "en": {
        "title": "Feature matrix",
        "other": "Ελληνικά: [docs/el/feature-matrix.md](el/feature-matrix.md)",
        "intro": "What Cave VPN offers next to the 31 services and 10 self-hosted tools that were studied on {date}. "
                 "The trade names only say where an example came from. Nothing here is a claim about those products today.",
        "how": "**Nothing on this page was proven on a computer that somebody uses every day.** The status says where the proof ran:",
        "places": (
            ("lab", "real Linux with the real WireGuard, in containers on one computer. For arm64 that is a Mac, for x86_64 a hosted machine."),
            ("hosted", "a virtual Mac or a Windows Server 2025 of GitHub, thrown away after the run."),
            ("tests", "tests of the code with a stand-in for the system, or of the pages in a browser. No real network was changed."),
            ("implemented_unverified", "it is built for this system, and nothing here proves it there.")),
        "made": "`python3 tools/feature_matrix.py` writes this page from `features.json` and refuses a claim whose test does not exist.",
        "services": "Known from services", "tools": "Known from self-hosted tools", "own": "Asked for without an example",
        "planned+": "Later", "planned?": "None of this is in the app, and the app does not show it. The order is in the [roadmap](../ROADMAP.md).",
        "plannedHead": ("Feature", "Seen at", "What it would do", "What has to come first", "Privacy"),
        "rejected+": "Will not be built", "rejectedHead": ("Feature", "Seen at", "What it is", "Why not"),
        "suites": "packages of several companies",
        "head": ("Feature", "Seen at", "What Cave VPN does", "Known limit", "Privacy", "Needs", "Status"),
        "proof": "Proof", "proofHead": ("Feature", "Tests in this repository"),
        "desktop": "verified in daily use", "hosted": "verified on a hosted machine", "lab": "verified in the lab", "tests": "verified by tests only",
        "implemented_unverified": "built, not verified", "not_applicable": "does not apply",
        "none": "none yet",
        "linux-arm64": "Linux arm64", "linux-x64": "Linux x86_64", "macos-arm64": "macOS arm64", "windows-x64": "Windows x64",
    },
    "el": {
        "title": "Πίνακας λειτουργιών",
        "other": "English: [docs/feature-matrix.md](../feature-matrix.md)",
        "intro": "Τι προσφέρει το Cave VPN δίπλα στις 31 υπηρεσίες και τα 10 εργαλεία που μελετήθηκαν στις {date}. "
                 "Οι εμπορικές ονομασίες λένε μόνο από πού προήλθε το κάθε παράδειγμα. Δεν περιγράφουν τα προϊόντα αυτά όπως είναι σήμερα.",
        "how": "**Τίποτα εδώ δεν αποδείχθηκε σε υπολογιστή που κάποιος χρησιμοποιεί κάθε μέρα.** Η κατάσταση λέει πού έτρεξε η απόδειξη:",
        "places": (
            ("lab", "πραγματικό Linux με το πραγματικό WireGuard, σε containers μέσα σε έναν υπολογιστή. Για arm64 είναι ένα Mac, για x86_64 ένα μηχάνημα του GitHub."),
            ("hosted", "εικονικό Mac ή Windows Server 2025 του GitHub, που πετιέται μετά την εκτέλεση."),
            ("tests", "τεστ του κώδικα με αντικαταστάτη του συστήματος, ή των σελίδων σε browser. Κανένα πραγματικό δίκτυο δεν άλλαξε."),
            ("implemented_unverified", "έχει χτιστεί για αυτό το σύστημα, και τίποτα εδώ δεν το αποδεικνύει εκεί.")),
        "made": "Τη σελίδα τη γράφει το `python3 tools/feature_matrix.py` από το `features.json` και αρνείται έναν ισχυρισμό όταν το τεστ του δεν υπάρχει.",
        "services": "Γνωστά από υπηρεσίες", "tools": "Γνωστά από εργαλεία για δική σου εγκατάσταση", "own": "Ζητήθηκαν χωρίς παράδειγμα",
        "planned+": "Αργότερα", "planned?": "Τίποτα από αυτά δεν υπάρχει στην εφαρμογή, και η εφαρμογή δεν τα δείχνει. Η σειρά είναι στο [ROADMAP](../../ROADMAP.md).",
        "plannedHead": ("Λειτουργία", "Παράδειγμα από", "Τι θα έκανε", "Τι πρέπει να γίνει πρώτα", "Ιδιωτικότητα"),
        "rejected+": "Δεν θα γίνουν", "rejectedHead": ("Λειτουργία", "Παράδειγμα από", "Τι είναι", "Γιατί όχι"),
        "suites": "πακέτα πολλών εταιρειών",
        "head": ("Λειτουργία", "Παράδειγμα από", "Τι κάνει το Cave VPN", "Γνωστό όριο", "Ιδιωτικότητα", "Χρειάζεται", "Κατάσταση"),
        "proof": "Αποδείξεις", "proofHead": ("Λειτουργία", "Τεστ στο αποθετήριο"),
        "desktop": "επαληθευμένο στην καθημερινή χρήση", "hosted": "επαληθευμένο σε μηχάνημα του GitHub", "lab": "επαληθευμένο στο εργαστήριο", "tests": "επαληθευμένο μόνο με τεστ",
        "implemented_unverified": "υπάρχει, δεν έχει επαληθευτεί", "not_applicable": "δεν αφορά",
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


def kind(row: dict) -> str:
    """Built, for later, or not wanted. Only what is built differs from system to system."""
    found = set(row["platforms"].values())
    return next((k for k in ("planned", "rejected") if k in found), "built")


def unproven(row: dict) -> list[str]:
    """The systems whose status says more than the named proofs can show."""
    paths = [proof.partition("::")[0] for proof in row["proof"]]
    out = []
    for platform, status in row["platforms"].items():
        lab = platform.startswith("linux") and any(path.startswith(LABS) for path in paths)
        real = REAL.get(platform) in paths
        if status in PROVEN and not {"desktop": False, "hosted": real, "lab": lab, "tests": bool(paths)}[status]:
            out.append(platform)
    return out


def problems(data: dict) -> list[str]:
    out: list[str] = []
    rows = every(data)
    unsourced = {row.get("id") for key in UNSOURCED for row in data[key]}
    ids = [row.get("id") for row in rows]
    out += [f"{i}: used twice" for i in sorted({i for i in ids if ids.count(i) > 1})]
    sources = {key: {row.get("source") for row in data[key]} for key in ("services", "tools")}
    if (len(sources["services"]), len(sources["tools"])) != (31, 10):
        out.append("31 services and 10 tools were studied, and each needs a row")
    for row in rows:
        name = row.get("id", "?")
        missing = [field for field in FIELDS if field not in row and not (name in unsourced and field in SOURCE)]
        out += [f"{name}: {field} is missing" for field in missing]
        if missing:
            continue
        what = kind(row)
        out += [f"{name}: {field} needs Greek and English" for field in ("what", *TEXTS[what]) if not all(row.get(field, {}).get(lang) for lang in WORDS)]
        out += [f"{name}: {other} was not studied" for other in row.get("also", ()) if other not in sources["services"] | sources["tools"]]
        if set(row["platforms"]) != set(PLATFORMS):
            out.append(f"{name}: needs a status for each of {', '.join(PLATFORMS)}")
        out += [f"{name}: unknown status {s}" for s in row["platforms"].values() if s not in STATUSES]
        if what != "built" and set(row["platforms"].values()) != {what}:
            out.append(f"{name}: {what} on one system and not on another")
        out += [f"{name}: nothing here proves it on {platform} as the status says" for platform in unproven(row)]
        out += [f"{name}: this test does not exist: {proof}" for proof in row["proof"] if not proof_exists(proof)]
    return out


def status(row: dict, words: dict) -> str:
    groups: dict[str, list[str]] = {}
    for platform in PLATFORMS:
        groups.setdefault(row["platforms"][platform], []).append(words[platform])
    if len(groups) == 1:
        return words[next(iter(groups))]
    return "<br>".join(f"{words[s]}: {', '.join(groups[s])}" for s in STATUSES if s in groups)


def table(head: tuple, rows: list) -> list[str]:
    line = lambda cells: "| " + " | ".join(cell.replace("|", "\\|") for cell in cells) + " |"
    return [line(head), "|" + "---|" * len(head), *map(line, rows), ""]


def page(data: dict, lang: str) -> str:
    words = WORDS[lang]
    rows = every(data)
    seen = lambda row: ", ".join([f"[{row['source']}]({row['url']})", *row.get("also", ())]) if "source" in row else words["suites"] if row in data["suites"] else ""
    out = [f"# {words['title']}", "", words["other"], "", words["intro"].format(date=data["checkedAt"]), "", words["how"], ""]
    out += [f"- *{words[place]}*: {text}" for place, text in words["places"]] + ["", words["made"], ""]
    for key in LISTS:
        built = [row for row in data[key] if kind(row) == "built"]
        if not built:
            continue
        head = [word for i, word in enumerate(words["head"]) if key != "own" or i != 1]
        out += [f"## {words[key]}", ""] + table(head, [(
            f"`{row['id']}`", *([] if key == "own" else [seen(row)]), row["what"][lang], *(row[field][lang] for field in TEXTS["built"]), status(row, words)) for row in built])
    for what in ("planned", "rejected"):
        out += [f"## {words[what + '+']}", ""] + ([words[what + "?"], ""] if what + "?" in words else [])
        out += table(words[what + "Head"], [(f"`{row['id']}`", seen(row), row["what"][lang], *(row[field][lang] for field in TEXTS[what])) for row in rows if kind(row) == what])
    out += [f"## {words['proof']}", ""]
    out += table(words["proofHead"], [(f"`{row['id']}`", "<br>".join(f"`{proof}`" for proof in row["proof"]) or words["none"]) for row in rows if kind(row) == "built"])
    return "\n".join(out)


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
    proven = sum(any(s in PROVEN for s in row["platforms"].values()) for row in rows)
    print(f"features: {len(rows)}, verified somewhere: {proven}, problems: {len(found)}")
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main())
