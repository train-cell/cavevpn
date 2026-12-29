#!/usr/bin/env python3
"""tools/secret_scan.py has to find each kind of secret in every kind of file, and stay quiet otherwise.

Everything here is made up. It is put together only when the test runs, so that no scanner
takes this file for a leak.
"""
import base64
import os
import struct
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
from secret_scan import TOKENS, WORDS, scan_history, scan_tree  # noqa: E402

KEY = base64.b64encode(bytes(range(1, 33))).decode()
MIXED = "aB3dE5gH7jK9mN1pQ2rS4tU6vW8xY0z" * 2
GITHUB = "ghp" + "_" + MIXED[:36]
HOME = "/" + "Users" + "/somebody"
PEM = "-----BEGIN " + "PRIVATE KEY-----\n"


def png(*chunks):
    parts = [(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 0, 0, 0, 0)), *chunks, (b"IDAT", zlib.compress(b"\0\0")), (b"IEND", b"")]
    return b"\x89PNG\r\n\x1a\n" + b"".join(struct.pack(">I", len(d)) + k + d + struct.pack(">I", zlib.crc32(k + d)) for k, d in parts)


# File, content, and what has to be said about it.
LEAKS = [
    ("docs/profile.md", f"PrivateKey = {KEY}\n", "WireGuard key"),
    ("internal/x/x_test.go", f"// PrivateKey = {KEY}\n", "WireGuard key"),
    ("tests/x.py", f"# PrivateKey = {KEY}\n", "WireGuard key"),
    ("crates/x/src/lib.rs", f"// PrivateKey = {KEY}\n", "WireGuard key"),
    ("docs/shared.md", f"PresharedKey = {KEY}\n", "WireGuard key"),
    ("internal/x/x.go", f'var k = "{KEY}"\n', "WireGuard key"),
    ("data/x.json", f'{{"private_key":"{KEY}"}}\n', "WireGuard key"),
    ("deploy/no-ending", f"PrivateKey = {KEY}\n", "WireGuard key"),
    ("scripts/versions.env", f"TOKEN={GITHUB}\n", "GitHub token"),
    ("native/x.plist", f"<string>{HOME}/x</string>\n", "home folder"),
    ("native/x.swift", f"// {GITHUB}\n", "GitHub token"),
    ("docs/github.md", f"{GITHUB}\n", "GitHub token"),
    ("docs/github-run.md", "ghs" + f"_{MIXED[:36]}\n", "GitHub token"),
    ("docs/github-app.md", "gho" + f"_{MIXED[:36]}\n", "GitHub token"),
    ("docs/aws.md", "AKIA" + "Q3RT5VWX7ZAB9CDE\n", "AWS key"),
    ("docs/aws-secret.md", f"aws_secret_access_key={MIXED[:40]}\n", "password or key"),
    ("docs/slack.md", "xoxb" + f"-{MIXED[:24]}\n", "Slack token"),
    ("docs/ai.md", "sk-ant" + f"-{MIXED[:40]}\n", "key of an AI service"),
    ("docs/npm.md", "npm" + f"_{MIXED[:36]}\n", "npm token"),
    ("docs/hf.md", "hf" + f"_{MIXED[:34]}\n", "key of an AI service"),
    ("docs/gitlab.md", "glpat" + f"-{MIXED[:20]}\n", "GitLab token"),
    ("docs/google.md", "AIza" + f"{MIXED[:35]}\n", "Google key"),
    ("docs/stripe.md", "sk_live" + f"_{MIXED[:24]}\n", "Stripe key"),
    ("docs/web-token.md", "eyJ" + f"{MIXED[:20]}.eyJ{MIXED[:20]}.{MIXED[:30]}\n", "signed web token"),
    ("docs/password.md", f'password = "{MIXED[:20]}"\n', "password or key"),
    ("docs/pem.md", PEM, "private key"),
    ("internal/x/pem_test.go", PEM, "private key"),
    ("docs/path.md", f"see {HOME}/project\n", "home folder"),
    ("docs/path-at-the-end.md", f"see {HOME}\n", "home folder"),
    ("docs/path-in-quotes.md", f"see `{HOME}/x`\n", "home folder"),
    ("docs/path-windows.md", "C:" + "\\Users\\Somebody\\x\n", "home folder"),
    ("docs/mail.md", "somebody.private" + "@mail-of-somebody.org\n", "e-mail address"),
    ("docs/telephone.md", "+30" + " 210 000 0000\n", "telephone number"),
    ("docs/address.md", "my line is 85.72" + ".1.2 now\n", "public address"),
    ("docs/address6.md", "my line is 2a02:587" + ":1:2::3 now\n", "public address"),
    ("apps/x/tests/e2e-visual.mjs", f'open("{HOME}/x")\n', "home folder"),
    ("docs/images/text.png", png((b"tEXt", b"Comment\0made at home")), "a PNG chunk tEXt"),
    ("docs/images/exif.png", png((b"eXIf", bytes(120))), "a PNG chunk eXIf"),
    ("docs/images/xmp.webp", b"RIFF\x16\0\0\0WEBPXMP \x0a\0\0\0<x:xmpmeta", "a WebP chunk XMP"),
    ("docs/images/exif.jpg", b"\xff\xd8\xff\xe1\0\x10Exif\0\0MM\0*", "a JPEG with Exif"),
    ("tools/x.bin", b"\0" * 16 + f"built in {HOME}/x".encode() + b"\0", "home folder"),
    ("scripts/x.ps1", f"$home = '{HOME}/x'".encode("utf-16"), "home folder"),
]
FINE = [
    f"example.org/module v1.2.3 h1:{KEY}\n",  # a checksum in go.sum
    "password: string; token := session.token; secret = os.environ['KEY']\n",
    'autocomplete="current-password" api_key: "PrivateKey"\n',
    "PrivateKey = {private}\nPresharedKey = %s\n",
    "/api/v1/home/reopen and https://example.org/Users/list and ${root}/home/x\n",
    "ada@example.org, noreply@cavevpn.invalid, 293+somebody@users.noreply.github.com, icon@2x\n",
    "192.168.1.4 10.9.0.2 100.64.0.1 172.16.0.0/12 203.0.113.9:51820 2001:db8::7 fd00::1 0.0.0.0/0 128.0.0.0/1 2000::/3\n",
    "version 7.1.2.18.1, tool-26.6.1.2, 2026-12-29 12:00:02 +0200, std::fs::read\n",
]


def git(folder, *args):
    # Nothing of the person at this computer: neither the name nor a hook.
    mine = ["-c", "user.name=ada", "-c", "user.email=ada@example.org", "-c", "commit.gpgsign=false", "-c", f"core.hooksPath={os.devnull}"]
    subprocess.run(["git", *mine, *args], cwd=folder, check=True, capture_output=True)


assert {*TOKENS, *WORDS} <= {wanted for _, _, wanted in LEAKS}, "a rule without an example"
with tempfile.TemporaryDirectory() as td:
    here = Path(td) / "clone"
    here.mkdir()
    git(here, "init", "-q")
    for name, content, _ in LEAKS:
        (here / name).parent.mkdir(parents=True, exist_ok=True)
        # git keeps equal files only once, under one of their names, so each says its own.
        (here / name).write_bytes(content if isinstance(content, bytes) else f"{content}{name}\n".encode())
    found = scan_tree(here)
    for name, _, wanted in LEAKS:
        assert any(line.startswith(f"{name}:") and wanted in line for line in found), (name, wanted)
    # The log of a run is public, so it must not repeat what was found.
    assert not any(secret in line for line in found for secret in (KEY, GITHUB, HOME, MIXED[:20])), found

    # Taken out again, and still there for everybody with a clone.
    git(here, "add", "-A")
    git(here, "commit", "-qm", "add")
    git(here, "rm", "-rq", ".")
    (here / "fine.txt").write_text("".join(FINE))
    (here / "fine.png").write_bytes(png((b"eXIf", bytes(68))))
    git(here, "add", "-A")
    git(here, "commit", "-qm", f"remove\n\nThe key was {KEY}.\n\nSigned-off-by: Ada <ada" + "@mail-of-ada.org>")
    assert scan_tree(here) == [], scan_tree(here)
    found = scan_history(["HEAD"], here)
    for name, _, wanted in LEAKS:
        assert any(f" {name}:" in line and wanted in line for line in found), (name, wanted, "in the history")
    assert [line for line in found if " message:" in line and "WireGuard key" in line], found
    assert not any("message" in line and "e-mail" in line for line in found), found

    git(td, "clone", "-q", "--depth", "1", here.as_uri(), "part")
    assert "only a part" in scan_history(["HEAD"], Path(td) / "part")[0]
print(f"secret_scan_test ok ({len(LEAKS)} leaks found in the files and in the history, {len(FINE)} harmless texts left alone)")
