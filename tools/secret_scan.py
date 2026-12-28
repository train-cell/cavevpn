#!/usr/bin/env python3
"""Repository and package archive secret/PII/fixture leak scanner (P13-01, E13-05).

Scans tracked source files, docs, reports, and (with --packages DIR) every file
inside generated .tar.gz / .deb archives for:
  - Personal local paths (/Users/<name>, /home/<name>)
  - Raw WireGuard private keys (PrivateKey = <base64-44>)
  - PEM private key blocks
  - Common token prefixes (ghp_, github_pat_, AKIA...)
  - Prohibited test fixtures / debug bridges inside release packages
"""
import argparse
import os
import re
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

SKIP_DIRS = {
    ".git", "node_modules", "target", ".project", "dist", "reports",
    "__pycache__", ".vite", ".claude",
}
SKIP_FILES = {"PLAN.md", "COMPETITOR_RESEARCH.el.md", "STATUS.md"}
TEXT_EXTS = {
    ".go", ".rs", ".ts", ".tsx", ".js", ".mjs", ".cjs", ".py", ".sh", ".ps1",
    ".json", ".yaml", ".yml", ".toml", ".md", ".txt", ".conf", ".service",
    ".html", ".css", ".sql",
}

PATTERNS = [
    ("personal-mac-path", re.compile(r"(?:^|[\s\"'=:(])/Users/[A-Za-z0-9._-]+/")),
    ("personal-linux-path", re.compile(r"(?:^|[\s\"'=:(])/home/[A-Za-z0-9._-]+/")),
    ("pem-private-key", re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----")),
    ("wg-private-key-literal", re.compile(r"PrivateKey\s*=\s*[A-Za-z0-9+/]{42,43}=")),
    ("github-token", re.compile(r"\b(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b")),
    ("aws-access-key", re.compile(r"\bAKIA[0-9A-Z]{16}\b")),
]

# Allowed synthetic example placeholder paths / self-patterns
ALLOWLIST_SUBSTRINGS = [
    "secret_scan.py",
    "validate_registry.py",
    "e2e-visual.mjs",
    "e2e-admin.mjs",
    "docs/baseline.md",
]


def scan_text(rel: str, text: str, in_package: bool = False):
    findings = []
    if not in_package and any(rel.endswith(a) for a in ALLOWLIST_SUBSTRINGS):
        return findings
    for lineno, line in enumerate(text.splitlines(), 1):
        # Skip test files intentionally asserting secret/key rejection unless inside a package
        if not in_package and ("_test.go" in rel or "tests/" in rel or rel.endswith("lib.rs")):
            if "PrivateKey" in line or "PRIVATE KEY" in line:
                continue
        for kind, rx in PATTERNS:
            if rx.search(line):
                findings.append(f"{rel}:{lineno}: [{kind}] matched forbidden pattern")
    return findings


def scan_workspace():
    findings = []
    for p in sorted(ROOT.rglob("*")):
        if not p.is_file():
            continue
        rel = p.relative_to(ROOT).as_posix()
        parts = set(p.relative_to(ROOT).parts)
        if parts & SKIP_DIRS or p.name in SKIP_FILES:
            continue
        if p.suffix.lower() not in TEXT_EXTS:
            continue
        try:
            txt = p.read_text(encoding="utf-8", errors="ignore")
        except Exception:
            continue
        findings.extend(scan_text(rel, txt, in_package=False))
    return findings


def scan_tar(tar_path: Path):
    findings = []
    forbidden_member_fragments = [
        "/tests/", "fixtures/", "sim.rs", ".wg.conf", "lab-ca.key", "CANARY_",
    ]
    with tarfile.open(tar_path, "r:*") as tf:
        for m in tf.getmembers():
            if not m.isfile():
                continue
            for frag in forbidden_member_fragments:
                if frag in m.name:
                    findings.append(f"{tar_path.name}:{m.name}: [package-fixture-leak] forbidden member '{frag}'")
            # Scan small text files inside package for secrets or personal paths
            if m.size <= 2 * 1024 * 1024 and (Path(m.name).suffix.lower() in TEXT_EXTS or Path(m.name).name in ("control", "README")):
                f = tf.extractfile(m)
                if f is None:
                    continue
                data = f.read()
                if b"\x00" in data[:1024]:
                    continue
                findings.extend(scan_text(f"{tar_path.name}:{m.name}", data.decode("utf-8", errors="ignore"), in_package=True))
    return findings


def scan_packages(pkg_dir: Path):
    findings = []
    if not pkg_dir.exists():
        return [f"package dir does not exist: {pkg_dir}"]
    for p in sorted(pkg_dir.iterdir()):
        if p.name.endswith(".tar.gz") or p.name.endswith(".tgz"):
            findings.extend(scan_tar(p))
        elif p.suffix == ".deb":
            with tempfile.TemporaryDirectory() as td:
                subprocess.run(["ar", "x", str(p.resolve())], cwd=td, check=True)
                for sub in Path(td).glob("*.tar.*"):
                    findings.extend(scan_tar(sub))
    return findings


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--packages", type=str, default=None, help="Also inspect generated packages in DIR")
    args = ap.parse_args()

    findings = scan_workspace()
    if args.packages:
        findings.extend(scan_packages(Path(args.packages)))

    if findings:
        print("SECRET / LEAK SCAN FAILED:")
        for f in findings[:50]:
            print(" -", f)
        return 1
    scope = f"workspace + packages ({args.packages})" if args.packages else "workspace"
    print(f"secret_scan ok: 0 secrets, 0 personal paths, 0 fixture leaks ({scope})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
