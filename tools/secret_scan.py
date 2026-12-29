#!/usr/bin/env python3
"""Repository and package archive secret/PII/fixture leak scanner.

Scans tracked source files, docs, reports, and (with --packages DIR) every file
inside generated .tar.gz, .deb and .pkg packages for:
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
    "e2e-visual.mjs",
    "e2e-admin.mjs",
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


def workspace_files():
    """Everything that a commit could take along. What git ignores can never get out that way."""
    r = subprocess.run(["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"], cwd=ROOT, capture_output=True, text=True)
    if r.returncode == 0 and r.stdout:
        return [ROOT / name for name in sorted(r.stdout.split("\0")) if name]
    return sorted(ROOT.rglob("*"))


def scan_workspace():
    findings = []
    for p in workspace_files():
        if not p.is_file():
            continue
        rel = p.relative_to(ROOT).as_posix()
        parts = set(p.relative_to(ROOT).parts)
        if parts & SKIP_DIRS:
            continue
        if p.suffix.lower() not in TEXT_EXTS:
            continue
        try:
            txt = p.read_text(encoding="utf-8", errors="ignore")
        except Exception:
            continue
        findings.extend(scan_text(rel, txt, in_package=False))
    return findings


FORBIDDEN_MEMBERS = ("/tests/", "fixtures/", "sim.rs", ".wg.conf", "lab-ca.key", "CANARY_")


def tar_files(source):
    with tarfile.open(source, "r:*") as tf:
        for m in tf:
            if m.isfile():
                yield m.name, tf.extractfile(m).read()


def package_files(p: Path):
    """Name and content of every file that a package installs or runs."""
    if p.name.endswith((".tar.gz", ".tgz")):
        yield from tar_files(p)
        return
    with tempfile.TemporaryDirectory() as td:
        if p.suffix == ".deb":
            subprocess.run(["ar", "x", str(p.resolve())], cwd=td, check=True)
            for sub in sorted(Path(td).glob("*.tar.*")):
                yield from tar_files(sub)
        elif p.suffix == ".pkg":
            full = Path(td) / "full"
            subprocess.run(["pkgutil", "--expand-full", str(p.resolve()), str(full)], check=True)
            for f in sorted(full.rglob("*")):
                if f.is_file() and not f.is_symlink():
                    yield f.relative_to(full).as_posix(), f.read_bytes()


def scan_packages(pkg_dir: Path):
    if not pkg_dir.exists():
        return [f"package dir does not exist: {pkg_dir}"]
    findings = []
    home = str(Path.home()).encode()
    for p in sorted(pkg_dir.iterdir()):
        for name, data in package_files(p) if p.is_file() else ():
            where = f"{p.name}:{name}"
            for frag in FORBIDDEN_MEMBERS:
                if frag in name:
                    findings.append(f"{where}: [package-fixture-leak] forbidden member '{frag}'")
            # Programs carry the paths of the computer that built them.
            if home in data:
                findings.append(f"{where}: [personal-path] the home folder of whoever built it")
            text = Path(name).suffix.lower() in TEXT_EXTS or Path(name).name in ("control", "README", "postinst", "prerm", "postrm", "postinstall", "uninstall")
            if text and len(data) <= 2 * 1024 * 1024 and b"\x00" not in data[:1024]:
                findings.extend(scan_text(where, data.decode("utf-8", errors="ignore"), in_package=True))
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
