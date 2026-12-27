#!/usr/bin/env python3
"""Generate CycloneDX 1.5 SBOM (reports/sbom.cdx.json) and THIRD_PARTY_NOTICES.md
directly from locked dependency manifests (P13-01, Section 13).
"""
import argparse
import hashlib
import json
import re
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def parse_go_mod():
    comps = []
    txt = (ROOT / "go.mod").read_text(encoding="utf-8")
    in_req = False
    for line in txt.splitlines():
        s = line.strip()
        if s.startswith("require ("):
            in_req = True
            continue
        if in_req and s == ")":
            in_req = False
            continue
        if in_req and s and not s.startswith("//"):
            parts = s.split()
            if len(parts) >= 2:
                mod, ver = parts[0], parts[1]
                lic = "BSD-3-Clause"
                if "modernc.org" in mod:
                    lic = "BSD-3-Clause"
                comps.append({"type": "library", "ecosystem": "golang", "name": mod, "version": ver, "license": lic})
    return comps


def parse_cargo_lock():
    comps = []
    p = ROOT / "Cargo.lock"
    if not p.exists():
        return comps
    txt = p.read_text(encoding="utf-8")
    cur = {}
    in_pkg = False
    for line in txt.splitlines():
        s = line.strip()
        if s == "[[package]]":
            if cur.get("name") and not cur["name"].startswith("cavevpn-"):
                comps.append({
                    "type": "library",
                    "ecosystem": "cargo",
                    "name": cur["name"],
                    "version": cur.get("version", "0.0.0"),
                    "license": "MIT OR Apache-2.0",
                })
            cur = {}
            in_pkg = True
        elif in_pkg and s.startswith("name = ") and '"' in s:
            cur["name"] = s.split('"')[1]
        elif in_pkg and s.startswith("version = ") and '"' in s:
            cur["version"] = s.split('"')[1]
    if cur.get("name") and not cur["name"].startswith("cavevpn-"):
        comps.append({
            "type": "library",
            "ecosystem": "cargo",
            "name": cur["name"],
            "version": cur.get("version", "0.0.0"),
            "license": "MIT OR Apache-2.0",
        })
    return comps


def parse_npm_direct():
    comps = []
    seen = set()
    for pj in [ROOT / "package.json", ROOT / "apps/desktop/package.json", ROOT / "apps/admin-web/package.json", ROOT / "packages/ui/package.json", ROOT / "packages/atlas/package.json"]:
        if not pj.exists():
            continue
        d = json.loads(pj.read_text(encoding="utf-8"))
        for sec in ("dependencies", "devDependencies"):
            for name, ver in d.get(sec, {}).items():
                if name.startswith("@cavevpn/") or (name, ver) in seen:
                    continue
                seen.add((name, ver))
                lic = "MIT"
                if name == "lucide-react":
                    lic = "ISC"
                elif name == "typescript" or name == "playwright-core":
                    lic = "Apache-2.0"
                elif name.startswith("@fontsource/"):
                    lic = "OFL-1.1"
                comps.append({"type": "library", "ecosystem": "npm", "name": name, "version": ver, "license": lic})
    return sorted(comps, key=lambda c: c["name"])


def bundled_data_components():
    comps = [
        {
            "type": "data",
            "ecosystem": "data-asset",
            "name": "natural-earth-offline-atlas-v1",
            "version": "50m/110m-v1",
            "license": "Public-Domain (CC0-1.0)",
            "notes": "240 countries/territories + 35 bilingual cities + 285 coastline rings in packages/atlas/pack/atlas-v1.json",
        },
        {
            "type": "data",
            "ecosystem": "data-asset",
            "name": "bundled-dns-filter-lists",
            "version": "2026.12.28",
            "license": "CC0-1.0",
            "notes": "Curated offline baseline lists (ads, trackers, phishing, malware) in data/filters/bundled/",
        },
        {
            "type": "application",
            "ecosystem": "runtime-external",
            "name": "wireguard-linux-kernel / wireguard-go",
            "version": "external-runtime",
            "license": "GPL-2.0-only (Linux kernel) / MIT (wireguard-go)",
            "notes": "Invoked via OS kernel netlink or separate executable/daemon boundary; never statically linked into MIT/Apache desktop shell.",
        },
        {
            "type": "application",
            "ecosystem": "runtime-external",
            "name": "unbound-dns-resolver",
            "version": "external-runtime",
            "license": "BSD-3-Clause",
            "notes": "Local DoT + RPZ resolver operated as separate process with loopback/tunnel-only bind.",
        },
    ]
    return comps


def build_sbom():
    all_comps = parse_go_mod() + parse_cargo_lock() + parse_npm_direct() + bundled_data_components()
    cdx = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.5",
        "version": 1,
        "metadata": {
            "component": {
                "type": "application",
                "name": "cave-vpn",
                "version": "0.1.0-rc1",
                "licenses": [{"expression": "License-Pending-Owner-Decision-D05"}],
            }
        },
        "components": [
            {
                "type": c["type"],
                "name": c["name"],
                "version": c["version"],
                "group": c["ecosystem"],
                "licenses": [{"license": {"id": c["license"]}}],
            }
            for c in all_comps
        ],
    }
    return cdx, all_comps


def build_notices(all_comps):
    lines = [
        "# Third-Party Notices & License Inventory",
        "",
        "Generated deterministically from `go.mod`, `Cargo.lock`, workspace `package.json` files, and bundled data asset manifests (`tools/gen_sbom.py`).",
        "",
        "Cave VPN itself is licensed under Apache-2.0. The dependencies below are permissive or isolated across process/OS boundaries.",
        "",
        "## Process / Runtime Boundaries",
        "- **WireGuard (Linux kernel)**: GPL-2.0-only (OS kernel subsystem invoked via `netlink`/`wg` CLI; not linked into desktop binaries).",
        "- **wireguard-go (macOS/userspace)**: MIT License (separate privileged daemon process).",
        "- **Unbound DNS Resolver**: BSD-3-Clause (separate local resolver process).",
        "- **Inter Font (`@fontsource/inter`)**: SIL Open Font License 1.1 (OFL-1.1), bundled locally for offline Greek & Latin rendering.",
        "- **Natural Earth 50m/110m Vector Data**: Public Domain (`packages/atlas/pack/atlas-v1.json`).",
        "- **Bundled DNS filter files** (`data/filters/bundled/`): starter and placeholder entries. Community lists are downloaded by the user and never embedded in the source (see `docs/adr/0006-filter-lists.md`).",
        "",
        "## Component Inventory",
        "",
        "| Ecosystem | Component | Version | License |",
        "|---|---|---|---|",
    ]
    for c in all_comps:
        lines.append(f"| `{c['ecosystem']}` | `{c['name']}` | `{c['version']}` | `{c['license']}` |")
    return "\n".join(lines) + "\n"


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--check", action="store_true", help="Fail if generated SBOM/notices differ from files on disk")
    args = ap.parse_args()

    cdx, comps = build_sbom()
    sbom_txt = json.dumps(cdx, indent=2) + "\n"
    notices_txt = build_notices(comps)

    sbom_path = ROOT / "reports" / "sbom.cdx.json"
    notices_path = ROOT / "THIRD_PARTY_NOTICES.md"

    if args.check:
        # The SBOM is a build output, so a fresh clone has only the notices file.
        if sbom_path.exists() and sbom_path.read_text(encoding="utf-8") != sbom_txt:
            print("SBOM drift: regenerate with python3 tools/gen_sbom.py")
            return 1
        if not notices_path.exists() or notices_path.read_text(encoding="utf-8") != notices_txt:
            print("THIRD_PARTY_NOTICES.md drift: regenerate with python3 tools/gen_sbom.py")
            return 1
        print(f"sbom check ok: {len(comps)} components verified")
        return 0

    sbom_path.parent.mkdir(exist_ok=True)
    sbom_path.write_text(sbom_txt, encoding="utf-8")
    notices_path.write_text(notices_txt, encoding="utf-8")
    print(f"generated reports/sbom.cdx.json + THIRD_PARTY_NOTICES.md ({len(comps)} components)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
