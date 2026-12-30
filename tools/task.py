#!/usr/bin/env python3
"""One entry point for everything a developer does with Cave VPN.

Usage: python3 tools/task.py <action> [args]

Actions:
  doctor          Read-only check of toolchains, OS support, and isolated lab
  bootstrap       Check that the folder is complete, with its lock files, and write the generated types
  demo            The finished app with made-up data: no service, no traffic, always marked as a demo
  demo-app        The same demo as a program with an icon of its own, in dist/ or the given folder
  dev             The app with live reload and the real service, which runs only in a lab
  bench           Measure the finished app in a browser
  lint            Format, vet, clippy and types, as the CI checks them first
  test            Run Rust, Go, contract and rule tests
  test-ui         Run UI, visual, accessibility and atlas tests
  test-contracts  Run schema, fixture, and cross-language contract checks
  lab-up          Start disposable isolated Docker/OrbStack lab (host guarded)
  lab-test        Run real networking lab verification suite
  lab-down        Tear down only this run's lab containers/networks/volumes
  build           Compile everything as for a release, from the locked versions. It packs nothing
  package         Produce local packages with hashes and honest signing status
  verify          Every check above that needs no lab -> reports/verification.{json,md}. It builds no package

A file .project/actions.py on your own computer can add actions and checks. Git ignores that folder.
"""
import importlib.util
import json
import os
import platform
import shutil
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
LAB_COMPOSE = ROOT / "tools" / "lab" / "docker-compose.yml"
LAB_PROJECT = "cavevpn-lab"


def run(cmd, cwd=ROOT, env=None, capture=False, timeout=None):
    # On Windows pnpm is a .cmd file, which starts only by its full name.
    return subprocess.run(
        [shutil.which(cmd[0]) or cmd[0], *cmd[1:]], cwd=cwd, env=env, capture_output=capture, text=True, timeout=timeout
    )


def own_actions():
    """What the person at this computer added for themselves, or nothing."""
    path = ROOT / ".project" / "actions.py"
    if not path.is_file():
        return None
    spec = importlib.util.spec_from_file_location("own_actions", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


OWN = own_actions()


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
        ("python3", [sys.executable, "--version"], "Install Python 3.9+ (dev tooling only)"),
        ("git", ["git", "--version"], "Install git (local inspection only)"),
        ("rustc", ["rustc", "--version"], "Install Rust toolchain"),
        ("cargo", ["cargo", "--version"], "Install Cargo"),
        ("go", ["go", "version"], "Install the Go version named in go.mod"),
        ("node", ["node", "--version"], "Install Node.js 22+"),
        ("pnpm", ["pnpm", "--version"], "Run: npm install -g pnpm@12"),
        ("docker", ["docker", "version", "--format", "{{.Client.Version}}"], "Install Docker/OrbStack for isolated lab"),
    ]
    missing_req = 0
    for name, cmd, fix in checks:
        try:
            out = run(cmd, capture=True, timeout=15)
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
    dinfo = run(["docker", "info", "--format", "{{.ServerVersion}} ({{.OSType}}/{{.Architecture}})"], capture=True, timeout=15) if shutil.which("docker") else None
    if dinfo and dinfo.returncode == 0:
        print(f"  [OK  ] dockerd : {dinfo.stdout.strip()}")
    else:
        print("  [MISS] dockerd : daemon not running (start OrbStack or Docker Desktop for lab-up)")

    # Host guard check (read-only)
    hg = subprocess.run([sys.executable, str(ROOT / "tests" / "lab" / "host_guard.py")],
                        capture_output=True, text=True)
    print(f"  [{'OK  ' if hg.returncode == 0 else 'FAIL'}] hostgrd : {(hg.stdout or hg.stderr).strip()}")

    # What this computer cannot prove. Shared code can be worked on anywhere.
    here = f"{platform.system().lower()}-{platform.machine().lower()}".replace("aarch64", "arm64").replace("amd64", "x86_64")
    for name, title in (("linux-x86_64", "Linux x86_64"), ("linux-arm64", "Linux arm64"), ("darwin-arm64", "macOS arm64"), ("windows-x86_64", "Windows x64")):
        note = "this computer" if name == here else "not this computer: what is built for it here stays unverified"
        print(f"  [INFO] {title:12s}: {note}")
    if platform.system() == "Darwin":
        xcode = subprocess.run(["xcode-select", "-p"], capture_output=True, text=True)
        print(f"  [INFO] Apple tools : {xcode.stdout.strip() if xcode.returncode == 0 else 'missing, run: xcode-select --install'}")
    return 0 if missing_req == 0 and hg.returncode == 0 else 1


def cmd_bootstrap(_args):
    """Installs nothing. The libraries come with `pnpm install --frozen-lockfile`, and Go and Rust fetch their own."""
    required = [
        "go.sum", "Cargo.lock", "pnpm-lock.yaml",
        "go.mod", "Cargo.toml", "package.json", "pnpm-workspace.yaml",
        "packages/contracts/v1/commands.json",
        "tools/contract_check.py", "tests/lab/host_guard.py",
    ]
    missing = [r for r in required if not (ROOT / r).exists()]
    if missing:
        print("bootstrap FAIL — missing required files:", missing)
        return 1
    (ROOT / "reports").mkdir(exist_ok=True)
    r = run([sys.executable, "tools/gen_types.py"], capture=True)
    if r.returncode != 0:
        print("bootstrap FAIL — gen_types:", r.stderr)
        return 1
    print("bootstrap ok: nothing is missing, the generated types are written, nothing was installed")
    return 0


def cmd_test_contracts(_args):
    r1 = run([sys.executable, "tools/contract_check.py"])
    r2 = run(["cargo", "test", "-p", "cavevpn-contracts", "--quiet"])
    r3 = run(["go", "test", "./internal/contracts/..."])
    # A corrupted example must fail, or the check proves nothing.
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


def cmd_lint(_args):
    """What the CI refuses first."""
    rc = 0
    for name, r, _dt in run_parallel([
        ("gofmt", ["gofmt", "-l", "cmd", "internal", "native", "deploy", "tools"]),
        ("go vet", ["go", "vet", "./..."]),
        ("cargo fmt", ["cargo", "fmt", "--all", "--check"]),
        ("clippy", ["cargo", "clippy", "--workspace", "--all-targets", "--locked", "--quiet", "--", "-D", "warnings"]),
        ("types", ["pnpm", "-r", "typecheck"]),
    ]):
        # gofmt names the files that it would change and still ends well.
        ok = r.returncode == 0 and not (name == "gofmt" and r.stdout.strip())
        if not ok:
            print((r.stdout + r.stderr).strip()[-4000:])
        print(f"  [{'OK  ' if ok else 'FAIL'}] {name}")
        rc = rc or (0 if ok else 1)
    return rc


def cmd_test_ui(_args):
    """Unit tests first, then the finished pages in a real browser."""
    pages = ["pnpm", "--filter", "@cavevpn/desktop", "test:e2e"]
    if platform.system() != "Darwin":
        print("  the recorded pictures belong to macOS, so visual.spec.ts stays out here")
        pages += sorted(spec.name.split(".")[0] for spec in (ROOT / "tests" / "ui").glob("*.spec.ts") if spec.name != "visual.spec.ts")
    rc = run(["pnpm", "-r", "test"]).returncode
    for name, r, dt in run_parallel([
        ("desktop pages", pages),
        ("admin pages", ["pnpm", "--filter", "@cavevpn/admin-web", "test:e2e"]),
    ]):
        if r.returncode != 0:
            print((r.stdout + r.stderr).strip()[-6000:])
        print(f"  [{('OK  ' if r.returncode == 0 else 'FAIL')}] {name} ({dt:.0f} s)")
        rc = rc or r.returncode
    return rc


def cmd_build(_args):
    # The pages come first, because the window holds them.
    steps = [
        ["pnpm", "-r", "build"],
        ["cargo", "build", "--workspace", "--release", "--locked", "--quiet"],
        ["go", "build", "-trimpath", "-mod=readonly", "./..."],
    ]
    return next((rc for rc in (run(step).returncode for step in steps) if rc), 0)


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
        ("feature rules", [sys.executable, "tests/feature_matrix_test.py"]),
        ("release rules", [sys.executable, "tests/release_check_test.py"]),
        ("secret rules", [sys.executable, "tests/secret_scan_test.py"]),
        ("tests of real systems", [sys.executable, "tests/real_systems_test.py"]),
        ("this tool", [sys.executable, "tests/task_test.py"]),
        ("the check before the lab", [sys.executable, "tests/lab/test_host_guard.py"]),
    ]
    steps += [(name, cmd) for name, cmd, _ in (OWN.CHECKS if OWN else [])]
    rc = 0
    for name, r, _dt in run_parallel(steps):
        if r.returncode != 0:
            print((r.stdout + r.stderr).strip()[-4000:])
        print(f"  [{('OK  ' if r.returncode == 0 else 'FAIL')}] {name}")
        rc = rc or r.returncode
    # These write into the workspace, so they never overlap the checks above.
    for name, cmd, _ in (OWN.LAST if OWN else []):
        r = run(cmd)
        print(f"  [{('OK  ' if r.returncode == 0 else 'FAIL')}] {name}")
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
        ("contracts", [sys.executable, "tools/task.py", "test-contracts"], "no drift, and a corrupted example fails"),
        ("rust-tests", ["cargo", "test", "--workspace"], "all Rust workspace tests pass"),
        ("go-tests", ["go", "test", "./..."], "all Go packages pass"),
        ("host-guard", [sys.executable, "tests/lab/host_guard.py"], "0 host collisions"),
    ]
    if OWN:
        checks += [*OWN.CHECKS, *OWN.LAST]
    if (ROOT / "tools" / "secret_scan.py").exists():
        checks.append(("secret-scan", [sys.executable, "tools/secret_scan.py"], "no secret, home folder or address of a person"))
    if (ROOT / "tools" / "gen_sbom.py").exists():
        checks.append(("sbom-check", [sys.executable, "tools/gen_sbom.py", "--check"], "CycloneDX SBOM + notices match lockfiles"))
    if (ROOT / "apps" / "desktop" / "package.json").exists():
        checks.append(("lint", [sys.executable, "tools/task.py", "lint"], "format, vet, clippy and types are clean"))
        checks.append(("ui-tests", [sys.executable, "tools/task.py", "test-ui"], "UI & atlas tests pass"))

    all_ok = True
    expected_by_name = {name: expected for name, _cmd, expected in checks}
    cmd_by_name = {name: cmd for name, cmd, _expected in checks}
    # These write files, so they run on their own.
    writers = {"contracts", *(name for name, _cmd, _expected in (OWN.LAST if OWN else []))}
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

    own_report, own_lines = OWN.summary() if OWN else ({}, [])
    rev = run(["git", "rev-parse", "--short", "HEAD"], capture=True).stdout.strip() or "none"
    if run(["git", "status", "--porcelain"], capture=True).stdout.strip():
        rev += " with local changes"
    report = {
        "schemaVersion": 1,
        "at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "environment": f"{platform.system()} {platform.release()} ({platform.machine()})",
        "revision": rev,
        "localChecksPassed": all_ok,
        **own_report,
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
        *own_lines,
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
        print(__doc__ + (f"\nYour own actions:\n{OWN.HELP}\n" if OWN else ""))
        return 2
    action, args = sys.argv[1], sys.argv[2:]
    handlers = {
        "doctor": cmd_doctor,
        "bootstrap": cmd_bootstrap,
        "build": cmd_build,
        "test": cmd_test,
        "lint": cmd_lint,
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
        **(OWN.ACTIONS if OWN else {}),
    }
    fn = handlers.get(action)
    if action in ("-h", "--help", "help"):
        print(__doc__ + (f"\nYour own actions:\n{OWN.HELP}\n" if OWN else ""))
        return 0
    if fn is None:
        print(f"unknown action: {action}. Run without an action to see them all.")
        return 2
    return fn(args)


if __name__ == "__main__":
    sys.exit(main())
