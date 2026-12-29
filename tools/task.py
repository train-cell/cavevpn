#!/usr/bin/env python3
"""Cave VPN unified development entry point (RUN-03, P01-02).

Usage: python3 tools/task.py <action> [args]

Actions:
  doctor          Read-only check of toolchains, OS support, and isolated lab
  bootstrap       Reproducible workspace prep and locked asset verification
  demo            The finished app with made-up data: no service, no traffic, always marked as a demo
  demo-app        The same demo as a program with an icon of its own, in dist/ or the given folder
  dev             The app with live reload and the real service, which runs only in a lab
  bench           Measure the finished app in a browser
  test            Run Rust, Go, contract, registry and unit tests
  test-ui         Run UI, visual, accessibility and atlas tests
  test-contracts  Run schema, fixture, and cross-language contract checks
  lab-up          Start disposable isolated Docker/OrbStack lab (host guarded)
  lab-test        Run real networking lab verification suite
  lab-down        Tear down only this run's lab containers/networks/volumes
  checkpoint      create [id] | list | restore <id> <dest> [--apply]
  build           Clean release build across Rust, Go, and Web/UI packages
  package         Produce local packages with hashes and honest signing status
  verify          Full verification report -> reports/verification.{json,md}
  validate        Validate .project/tasks.json against PLAN.md rules
  status          Print current task & edge-case summary
  mark            mark <id> <status> [--evidence p] [--revision r] [--test t] [--file f] [--next s] [--blocker s]
  mark-edge       mark-edge <E-id> <status> [--evidence p] [--revision r] [--test t] [--notes s]
"""
import hashlib
import json
import os
import platform
import shutil
import subprocess
import sys
import tempfile
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CKPT = ROOT / ".project" / "checkpoints"
LAB_COMPOSE = ROOT / "tools" / "lab" / "docker-compose.yml"
LAB_PROJECT = "cavevpn-lab"

# Tracked files for checkpoints (RUN-01.7): source/docs/contracts only; never build outputs or secrets.
TRACKED_PATTERNS = [
    "PLAN.md", "STATUS.md", "COMPETITOR_RESEARCH.el.md",
    "README.md", "SECURITY.md", "CONTRIBUTING.md", "CHANGELOG.md",
    "CODE_OF_CONDUCT.md", "ROADMAP.md", "THIRD_PARTY_NOTICES.md",
    "LICENSE*", "features.json", ".gitignore",
    "Cargo.toml", "Cargo.lock", "go.mod", "go.sum",
    "package.json", "pnpm-workspace.yaml", "pnpm-lock.yaml", "tsconfig.base.json",
    ".project/*.md", ".project/*.json",
    "crates/**/*", "apps/**/*", "packages/**/*", "native/**/*",
    "cmd/**/*", "internal/**/*", "api/**/*", "deploy/**/*", "data/**/*",
    "docs/**/*", "tools/**/*", "tests/**/*", "scripts/**/*", "examples/**/*",
    "reports/*.json", "reports/*.md", "reports/*.txt", "reports/screenshots/*.png",
    ".github/**/*",
]
EXCLUDED_DIRS = {
    "node_modules", "target", "dist", "build", ".venv", "__pycache__",
    ".git", ".turbo", ".vite", "test-results", "playwright-report",
}
EXCLUDED_SUFFIX = {
    ".pyc", ".pyo", ".log", ".db", ".db-wal", ".db-shm", ".sqlite", ".sqlite3",
    ".key", ".pem", ".p12", ".pfx", ".pcap", ".pcapng", ".secret",
}
MILESTONE_PREFIX = "cp-m"


def sha256_file(p: Path) -> str:
    h = hashlib.sha256()
    with p.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def tracked_files():
    seen = set()
    for pat in TRACKED_PATTERNS:
        for p in ROOT.glob(pat):
            if not p.is_file():
                continue
            rel_parts = set(p.relative_to(ROOT).parts)
            if rel_parts & EXCLUDED_DIRS:
                continue
            if p.suffix.lower() in EXCLUDED_SUFFIX or p.name.endswith(".wg.conf"):
                continue
            seen.add(p)
    return sorted(seen)


def run(cmd, cwd=ROOT, env=None, capture=False, timeout=None):
    return subprocess.run(
        cmd, cwd=cwd, env=env, capture_output=capture, text=True, timeout=timeout
    )


def has_registry():
    """The planning registry is local to the maintainer and absent from clones."""
    return (ROOT / "PLAN.md").exists() and (ROOT / ".project" / "tasks.json").exists()


def run_parallel(steps):
    """Run independent (name, cmd) checks together; results keep the given order."""
    def one(step):
        t0 = time.monotonic()
        r = run(step[1], capture=True)
        return step[0], r, round(time.monotonic() - t0, 2)
    with ThreadPoolExecutor(max_workers=len(steps)) as pool:
        return list(pool.map(one, steps))


def cmd_doctor(_args):
    print(f"Host: {platform.system()} {platform.release()} ({platform.machine()})")
    checks = [
        ("python3", ["python3", "--version"], "Install Python 3.9+ (dev tooling only)"),
        ("git", ["git", "--version"], "Install git (local inspection only)"),
        ("rustc", ["rustc", "--version"], "Install Rust toolchain"),
        ("cargo", ["cargo", "--version"], "Install Cargo"),
        ("go", ["go", "version"], "Install the Go version named in go.mod"),
        ("node", ["node", "--version"], "Install Node.js 22+"),
        ("pnpm", ["pnpm", "--version"], "Run: corepack enable"),
        ("docker", ["docker", "version", "--format", "{{.Client.Version}}"], "Install Docker/OrbStack for isolated lab"),
    ]
    missing_req = 0
    for name, cmd, fix in checks:
        try:
            out = subprocess.run(cmd, capture_output=True, text=True, timeout=15)
            ok = out.returncode == 0
            ver = (out.stdout or out.stderr).strip().splitlines()[0] if ok else "MISSING"
        except Exception as e:
            ok, ver = False, f"MISSING ({e})"
        print(f"  [{'OK  ' if ok else 'MISS'}] {name:8s}: {ver}")
        if not ok:
            print(f"          -> fix: {fix}")
            if name in ("python3", "cargo", "go", "node", "pnpm"):
                missing_req += 1

    # Docker daemon + isolated lab capability probe (read-only)
    dinfo = subprocess.run(["docker", "info", "--format", "{{.ServerVersion}} ({{.OSType}}/{{.Architecture}})"],
                           capture_output=True, text=True, timeout=15)
    if dinfo.returncode == 0:
        print(f"  [OK  ] dockerd : {dinfo.stdout.strip()}")
    else:
        print("  [MISS] dockerd : daemon not running (start OrbStack or Docker Desktop for lab-up)")

    # Host guard check (read-only)
    hg = subprocess.run([sys.executable, str(ROOT / "tests" / "lab" / "host_guard.py")],
                        capture_output=True, text=True)
    print(f"  [{'OK  ' if hg.returncode == 0 else 'FAIL'}] hostgrd : {(hg.stdout or hg.stderr).strip()}")

    # What this computer cannot prove (E00-03). Shared code can be worked on anywhere.
    here = f"{platform.system().lower()}-{platform.machine().lower()}".replace("aarch64", "arm64").replace("amd64", "x86_64")
    for name, title in (("linux-x86_64", "Linux x86_64"), ("linux-arm64", "Linux arm64"), ("darwin-arm64", "macOS arm64"), ("windows-x86_64", "Windows x64")):
        note = "this computer" if name == here else "not this computer: what is built for it here stays unverified"
        print(f"  [INFO] {title:12s}: {note}")
    if platform.system() == "Darwin":
        xcode = subprocess.run(["xcode-select", "-p"], capture_output=True, text=True)
        print(f"  [INFO] Apple tools : {xcode.stdout.strip() if xcode.returncode == 0 else 'missing, run: xcode-select --install'}")
    return 0 if missing_req == 0 and hg.returncode == 0 else 1


def cmd_bootstrap(_args):
    required = [
        "go.mod", "Cargo.toml", "package.json", "pnpm-workspace.yaml",
        "packages/contracts/v1/commands.json", "tools/validate_registry.py",
        "tools/contract_check.py", "tests/lab/host_guard.py",
    ]
    missing = [r for r in required if not (ROOT / r).exists()]
    if missing:
        print("bootstrap FAIL — missing required files:", missing)
        return 1
    (ROOT / "reports").mkdir(exist_ok=True)
    (ROOT / ".project" / "checkpoints").mkdir(parents=True, exist_ok=True)
    r = run([sys.executable, "tools/gen_types.py"], capture=True)
    if r.returncode != 0:
        print("bootstrap FAIL — gen_types:", r.stderr)
        return 1
    print("bootstrap ok: workspace verified, zero system services installed")
    return 0


def prune_checkpoints():
    """Keep all milestone checkpoints (cp-m*) plus 5 most recent others (RUN-01.7)."""
    if not CKPT.exists():
        return
    others = []
    for d in CKPT.iterdir():
        if not d.is_dir() or not (d / "manifest.json").exists():
            continue
        if d.name.startswith(MILESTONE_PREFIX):
            continue
        m = json.loads((d / "manifest.json").read_text(encoding="utf-8"))
        others.append((m.get("created", ""), d))
    others.sort(key=lambda x: x[0], reverse=True)
    for _, old_dir in others[5:]:
        shutil.rmtree(old_dir, ignore_errors=True)


def cmd_checkpoint(args):
    action = args[0] if args else "create"
    if action == "list":
        for d in sorted(CKPT.glob("*/manifest.json")):
            m = json.loads(d.read_text(encoding="utf-8"))
            print(f"{m['id']:20s}  {m['created']}  tasks={len(m['tasks']):2d}  files={m['fileCount']:3d}")
        return 0
    if action == "restore":
        apply_flag = "--apply" in args
        pos = [a for a in args[1:] if not a.startswith("--")]
        if len(pos) < 2:
            print("usage: task.py checkpoint restore <id> <dest> [--apply]")
            print("       destination must be explicit; never silently overwrites user edits")
            return 2
        cid, dest = pos[0], Path(pos[1])
        src = CKPT / cid
        if not src.is_dir() or not (src / "manifest.json").exists():
            print(f"error: unknown checkpoint {cid}")
            return 1
        man = json.loads((src / "manifest.json").read_text(encoding="utf-8"))
        existing_conflicts = []
        for rel in man["files"]:
            target = dest / rel
            if target.exists() and sha256_file(target) != man["hashes"][rel]:
                existing_conflicts.append(rel)
        if existing_conflicts and not apply_flag:
            print(f"restore preview ({cid} -> {dest}): {len(existing_conflicts)} existing files differ:")
            for rel in existing_conflicts[:20]:
                print("  M", rel)
            print("Refusing silent overwrite. Restore into a fresh directory or pass --apply.")
            return 3
        dest.mkdir(parents=True, exist_ok=True)
        for rel in man["files"]:
            d = dest / rel
            d.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(src / "files" / rel, d)
            if sha256_file(d) != man["hashes"][rel]:
                print(f"HASH MISMATCH restoring {rel}")
                return 1
        print(f"restored {cid} -> {dest} ({len(man['files'])} files, all SHA-256 verified)")
        return 0

    cid = args[1] if action == "create" and len(args) > 1 else (
        args[0] if action != "create" else time.strftime("cp-%Y%m%d-%H%M%S")
    )
    dest = CKPT / cid
    if dest.exists():
        shutil.rmtree(dest)
    (dest / "files").mkdir(parents=True, exist_ok=True)
    manifest = {
        "id": cid,
        "created": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "tasks": [],
        "files": [],
        "fileCount": 0,
        "hashes": {},
    }
    st = ROOT / ".project" / "tasks.json"
    if st.exists():
        manifest["tasks"] = [
            t["id"] for t in json.loads(st.read_text(encoding="utf-8"))["tasks"]
            if t["status"] in ("verified", "active", "implemented_unverified")
        ]
    for p in tracked_files():
        rel = p.relative_to(ROOT).as_posix()
        d = dest / "files" / rel
        d.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(p, d)
        manifest["files"].append(rel)
        manifest["hashes"][rel] = sha256_file(d)
    manifest["fileCount"] = len(manifest["files"])
    (dest / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    prune_checkpoints()
    print(f"checkpoint {cid}: {manifest['fileCount']} files (0 secrets, 0 build outputs)")
    return 0


def cmd_validate(_args):
    if not has_registry():
        print("validate: no local planning registry in this clone, nothing to check")
        return 0
    return run([sys.executable, str(ROOT / "tools" / "validate_registry.py")]).returncode


def cmd_status(_args):
    doc = json.loads((ROOT / ".project" / "tasks.json").read_text(encoding="utf-8"))
    tc = Counter(t["status"] for t in doc["tasks"])
    ec = Counter(e["status"] for e in doc["edgeCases"])
    print("Tasks:", dict(tc))
    print("Edges:", dict(ec))
    for mid in doc["milestoneOrder"]:
        tids = doc["milestones"][mid]["tasks"]
        by_id = {t["id"]: t for t in doc["tasks"]}
        mc = Counter(by_id[tid]["status"] for tid in tids)
        print(f"  {mid} ({doc['milestones'][mid]['name']}): {dict(mc)}")
    return 0


def cmd_mark(args):
    if len(args) < 2:
        print("usage: task.py mark <id> <status> [--evidence p] [--revision r] [--test t] [--file f] [--platform k=v] [--next s] [--blocker s] [--clear-blockers]")
        return 2
    tid, status = args[0], args[1]
    p = ROOT / ".project" / "tasks.json"
    doc = json.loads(p.read_text(encoding="utf-8"))
    t = next((x for x in doc["tasks"] if x["id"] == tid), None)
    if t is None:
        print(f"unknown task id {tid}")
        return 1
    t["status"] = status
    i = 2
    while i < len(args):
        flag = args[i]
        if flag == "--evidence":
            if args[i + 1] not in t["evidence"]:
                t["evidence"].append(args[i + 1])
            i += 2
        elif flag == "--file":
            if args[i + 1] not in t["files"]:
                t["files"].append(args[i + 1])
            i += 2
        elif flag == "--test":
            if args[i + 1] not in t["tests"]:
                t["tests"].append(args[i + 1])
            i += 2
        elif flag == "--revision":
            t["revision"] = args[i + 1]
            i += 2
        elif flag == "--package-hash":
            t["packageHash"] = args[i + 1]
            i += 2
        elif flag == "--platform":
            k, v = args[i + 1].split("=", 1)
            t.setdefault("platforms", {})[k] = v
            i += 2
        elif flag == "--next":
            t["nextAction"] = args[i + 1]
            i += 2
        elif flag == "--blocker":
            if args[i + 1] not in t["blockers"]:
                t["blockers"].append(args[i + 1])
            i += 2
        elif flag == "--clear-blockers":
            t["blockers"] = []
            i += 1
        else:
            i += 1
    p.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"{tid} -> {status}")
    return 0


def cmd_mark_edge(args):
    if len(args) < 2:
        print("usage: task.py mark-edge <E-id> <status> [--evidence p] [--revision r] [--test t] [--notes s]")
        return 2
    eid, status = args[0], args[1]
    p = ROOT / ".project" / "tasks.json"
    doc = json.loads(p.read_text(encoding="utf-8"))
    e = next((x for x in doc["edgeCases"] if x["id"] == eid), None)
    if e is None:
        print(f"unknown edge id {eid}")
        return 1
    e["status"] = status
    i = 2
    while i < len(args):
        flag = args[i]
        if flag == "--evidence":
            if args[i + 1] not in e["evidence"]:
                e["evidence"].append(args[i + 1])
            i += 2
        elif flag == "--test":
            if args[i + 1] not in e.setdefault("tests", []):
                e["tests"].append(args[i + 1])
            i += 2
        elif flag == "--revision":
            e["revision"] = args[i + 1]
            i += 2
        elif flag == "--notes":
            e["notes"] = args[i + 1]
            i += 2
        else:
            i += 1
    p.write_text(json.dumps(doc, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(f"{eid} -> {status}")
    return 0


def cmd_test_contracts(_args):
    r1 = run([sys.executable, "tools/contract_check.py"])
    r2 = run(["cargo", "test", "-p", "cavevpn-contracts", "--quiet"])
    r3 = run(["go", "test", "./internal/contracts/..."])
    # Negative check (P01-06): corrupted fixture MUST fail contract_check.py
    neg_ok = True
    with tempfile.TemporaryDirectory() as td:
        shutil.copytree(ROOT / "packages" / "contracts" / "v1", td, dirs_exist_ok=True)
        fx = Path(td) / "fixtures" / "snapshot.json"
        fx.write_text(fx.read_text(encoding="utf-8").replace('"CHECKING"', '"CORRUPTED"'), encoding="utf-8")
        env = dict(os.environ, CAVEVPN_V1=td)
        bad = run([sys.executable, "tools/contract_check.py"], env=env, capture=True)
        if bad.returncode == 0:
            print("FAIL: corrupted fixture did NOT fail contract_check.py")
            neg_ok = False
    ok = (r1.returncode == 0 and r2.returncode == 0 and r3.returncode == 0 and neg_ok)
    print("test-contracts:", "OK" if ok else "FAIL")
    return 0 if ok else 1


def cmd_test_ui(_args):
    """Unit tests first, then the finished pages in a real browser."""
    rc = run(["pnpm", "-r", "test"]).returncode
    for name, r, dt in run_parallel([
        ("desktop pages", ["pnpm", "--filter", "@cavevpn/desktop", "test:e2e"]),
        ("admin pages", ["pnpm", "--filter", "@cavevpn/admin-web", "test:e2e"]),
    ]):
        if r.returncode != 0:
            print((r.stdout + r.stderr).strip()[-6000:])
        print(f"  [{('OK  ' if r.returncode == 0 else 'FAIL')}] {name} ({dt:.0f} s)")
        rc = rc or r.returncode
    return rc


def cmd_build(_args):
    r1 = run(["cargo", "build", "--workspace", "--quiet"])
    r2 = run(["go", "build", "./..."])
    rc = r1.returncode or r2.returncode
    if (ROOT / "apps" / "desktop" / "package.json").exists():
        r3 = run(["pnpm", "-r", "build"])
        rc = rc or r3.returncode
    return rc


def cmd_test(_args):
    steps = [
        ("contracts-py", [sys.executable, "tools/contract_check.py"]),
        ("rust", ["cargo", "test", "--workspace", "--quiet"]),
        ("go", ["go", "test", "./..."]),
        ("licences", [sys.executable, "tests/licences_test.py"]),
        ("features", [sys.executable, "tools/feature_matrix.py", "--check"]),
        ("documents", [sys.executable, "tools/docs_check.py"]),
        ("workflows", [sys.executable, "tools/ci_check.py"]),
        ("workflow rules", [sys.executable, "tests/ci_check_test.py"]),
        ("release rules", [sys.executable, "tests/release_check_test.py"]),
    ]
    if has_registry():
        steps.append(("registry", [sys.executable, "tools/validate_registry.py"]))
    rc = 0
    for name, r, _dt in run_parallel(steps):
        if r.returncode != 0:
            print((r.stdout + r.stderr).strip()[-4000:])
        print(f"  [{('OK  ' if r.returncode == 0 else 'FAIL')}] {name}")
        rc = rc or r.returncode
    # These write into the workspace, so they never overlap the checks above.
    if has_registry() and (ROOT / "tests" / "e00_e01_test.py").exists():
        r = run([sys.executable, "tests/e00_e01_test.py"])
        print(f"  [{('OK  ' if r.returncode == 0 else 'FAIL')}] e00-e01")
        rc = rc or r.returncode
    rc = rc or cmd_test_contracts([])
    return rc


DESKTOP = ["pnpm", "--filter", "@cavevpn/desktop"]


def cmd_demo(_args):
    """The same pages as the app, with a scripted service inside the page."""
    built = run([*DESKTOP, "build:demo"], capture=True)
    if built.returncode != 0:
        print((built.stdout + built.stderr).strip()[-4000:])
        return built.returncode
    print("demo: made-up data only, nothing on this computer changes. Stop it with Ctrl+C.")
    return run([*DESKTOP, "preview:demo", "--host", "127.0.0.1", "--open"]).returncode


def cmd_demo_app(args):
    return run(["bash", "scripts/desktop/demo-app.sh", args[0] if args else "dist"]).returncode


def cmd_dev(args):
    return run([sys.executable, "tools/dev_agent.py", *args]).returncode


def cmd_bench(_args):
    built = run([*DESKTOP, "build:demo"], capture=True)
    if built.returncode != 0:
        print((built.stdout + built.stderr).strip()[-4000:])
        return built.returncode
    return run(["node", "bench/run.mjs", "build/demo"], cwd=ROOT / "apps" / "desktop").returncode


def cmd_lab(action):
    if action == "up":
        guard = run([sys.executable, str(ROOT / "tests" / "lab" / "host_guard.py")])
        if guard.returncode != 0:
            return 1
        return run(["docker", "compose", "-p", LAB_PROJECT, "-f", str(LAB_COMPOSE),
                    "up", "-d", "--build"]).returncode
    if action == "test":
        runner = ROOT / "tools" / "lab" / "run_lab_tests.py"
        if runner.exists():
            return run([sys.executable, str(runner)]).returncode
        print("lab-test runner not found:", runner)
        return 1
    if action == "down":
        return run(["docker", "compose", "-p", LAB_PROJECT, "-f", str(LAB_COMPOSE),
                    "down", "-v", "--remove-orphans"]).returncode
    return 2


def cmd_package(args):
    script = ROOT / "scripts" / "package.sh"
    if not script.exists():
        print("package script missing")
        return 1
    if args:
        target = args[0]
    else:
        system = {"Darwin": "macos", "Linux": "linux-desktop", "Windows": "windows"}.get(platform.system(), "")
        target = f"{system}-{'arm64' if platform.machine().lower() in ('arm64', 'aarch64') else 'x64'}"
    return run(["bash", str(script), target]).returncode


def cmd_verify(_args):
    results = []
    checks = [
        ("features", [sys.executable, "tools/feature_matrix.py", "--check"], "every verified feature names a test that exists"),
        ("documents", [sys.executable, "tools/docs_check.py"], "every link, path and command in the documents exists"),
        ("workflows", [sys.executable, "tools/ci_check.py"], "a pull request of a stranger gains nothing"),
        ("contracts", [sys.executable, "tools/task.py", "test-contracts"], "exit 0, 0 drift, E01-01 + corrupted fixture fail"),
        ("rust-tests", ["cargo", "test", "--workspace"], "all Rust workspace tests pass"),
        ("go-tests", ["go", "test", "./..."], "all Go packages pass"),
        ("host-guard", [sys.executable, "tests/lab/host_guard.py"], "0 host collisions"),
    ]
    if has_registry():
        checks.insert(0, ("validate-registry", [sys.executable, "tools/validate_registry.py"], "exit 0, 88 tasks + 93 edges valid"))
        checks.append(("e00-e01", [sys.executable, "tests/e00_e01_test.py"], "E00-01..08 & E01-01..06 pass"))
    if (ROOT / "tools" / "secret_scan.py").exists():
        checks.append(("secret-scan", [sys.executable, "tools/secret_scan.py"], "0 secrets, 0 personal paths"))
    if (ROOT / "tools" / "gen_sbom.py").exists():
        checks.append(("sbom-check", [sys.executable, "tools/gen_sbom.py", "--check"], "CycloneDX SBOM + notices match lockfiles"))
    if (ROOT / "apps" / "desktop" / "package.json").exists():
        checks.append(("ui-typecheck", ["pnpm", "-r", "typecheck"], "strict TS clean"))
        checks.append(("ui-tests", [sys.executable, "tools/task.py", "test-ui"], "UI & atlas tests pass"))

    all_ok = True
    expected_by_name = {name: expected for name, _cmd, expected in checks}
    cmd_by_name = {name: cmd for name, cmd, _expected in checks}
    # e00-e01 and test-contracts regenerate files, so they run on their own.
    writers = {"e00-e01", "contracts"}
    done = run_parallel([(n, c) for n, c, _ in checks if n not in writers])
    for n, c, _ in checks:
        if n in writers:
            done += run_parallel([(n, c)])
    for name, r, dt in done:
        cmd, expected = cmd_by_name[name], expected_by_name[name]
        ok = r.returncode == 0
        if not ok:
            all_ok = False
        obs = (r.stdout + "\n" + r.stderr).strip().splitlines()
        summary_line = obs[-1] if obs else ""
        results.append({
            "id": name,
            "command": " ".join(cmd),
            "expected": expected,
            "observed": summary_line[:300],
            "exitCode": r.returncode,
            "durationSec": dt,
            "ok": ok,
        })
        print(f"  [{'PASS' if ok else 'FAIL'}] {name:20s} ({dt}s) {summary_line[:120]}")

    doc = json.loads((ROOT / ".project" / "tasks.json").read_text(encoding="utf-8")) if has_registry() else {"tasks": [], "edgeCases": []}
    tc = Counter(t["status"] for t in doc["tasks"])
    ec = Counter(e["status"] for e in doc["edgeCases"])
    rev = run(["git", "rev-parse", "--short", "HEAD"], capture=True).stdout.strip() or "none"
    if run(["git", "status", "--porcelain"], capture=True).stdout.strip():
        rev += " with local changes"
    report = {
        "schemaVersion": 1,
        "at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "environment": f"{platform.system()} {platform.release()} ({platform.machine()})",
        "revision": rev,
        "localChecksPassed": all_ok,
        "allTasksVerified": tc.get("verified", 0) == 88,
        "tasksSummary": dict(tc),
        "edgesSummary": dict(ec),
        "checks": results,
    }
    (ROOT / "reports").mkdir(exist_ok=True)
    (ROOT / "reports" / "verification.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    lines = [
        f"# Verification Report ({report['at']})",
        "",
        f"- Environment: `{report['environment']}`",
        f"- Revision: `{report['revision']}`",
        f"- Local checks: **{'PASS' if all_ok else 'FAIL'}**",
        *([f"- Project complete (88/88 verified): **{'YES' if report['allTasksVerified'] else 'NO'}** (`{dict(tc)}`)",
           f"- Edge cases (93 total): `{dict(ec)}`"] if has_registry() else []),
        "",
        "| Check | Exit | Duration | Observed |",
        "|---|---:|---:|---|",
    ]
    for res in results:
        lines.append(f"| `{res['id']}` | {res['exitCode']} | {res['durationSec']}s | {res['observed'].replace('|', '/')} |")
    (ROOT / "reports" / "verification.md").write_text("\n".join(lines) + "\n", encoding="utf-8")
    return 0 if all_ok else 1


def main():
    if len(sys.argv) < 2:
        print(__doc__)
        return 2
    action, args = sys.argv[1], sys.argv[2:]
    handlers = {
        "doctor": cmd_doctor,
        "bootstrap": cmd_bootstrap,
        "checkpoint": cmd_checkpoint,
        "validate": cmd_validate,
        "status": cmd_status,
        "mark": cmd_mark,
        "mark-edge": cmd_mark_edge,
        "build": cmd_build,
        "test": cmd_test,
        "test-ui": cmd_test_ui,
        "test-contracts": cmd_test_contracts,
        "demo": cmd_demo,
        "demo-app": cmd_demo_app,
        "dev": cmd_dev,
        "bench": cmd_bench,
        "lab-up": lambda _a: cmd_lab("up"),
        "lab-test": lambda _a: cmd_lab("test"),
        "lab-down": lambda _a: cmd_lab("down"),
        "package": cmd_package,
        "verify": cmd_verify,
    }
    fn = handlers.get(action)
    if action in ("-h", "--help", "help"):
        print(__doc__)
        return 0
    if fn is None:
        print(f"unknown action: {action}. Run without an action to see them all.")
        return 2
    return fn(args)


if __name__ == "__main__":
    sys.exit(main())
