#!/usr/bin/env python3
"""The entry point for developers keeps to itself and tells the truth about this computer."""
import contextlib
import io
import subprocess
import sys
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
import task as tool  # noqa: E402


def task(*args):
    return subprocess.run([sys.executable, "tools/task.py", *args], cwd=ROOT, capture_output=True, text=True)


def test_preparing_touches_no_file_of_the_person():
    mine = ROOT / "tmp" / "a file of the person.txt"
    mine.parent.mkdir(parents=True, exist_ok=True)
    text = "must stay as it is\n"
    mine.write_text(text, encoding="utf-8")
    try:
        r = task("bootstrap")
        assert r.returncode == 0, r.stdout + r.stderr
        assert mine.read_text(encoding="utf-8") == text
    finally:
        mine.unlink(missing_ok=True)


def test_doctor_names_the_systems_that_it_cannot_check():
    r = task("doctor")
    assert r.returncode == 0, r.stdout + r.stderr
    here = [line for line in r.stdout.splitlines() if line.endswith(": this computer")]
    assert len(here) == 1, r.stdout
    assert r.stdout.count("stays unverified") == 3 and "Windows x64" in r.stdout, r.stdout


def started(action, system="Linux", codes=()):
    """The programs that an action starts, without starting them. `codes` says how each one ends."""
    ends = iter(codes)
    did = []

    def run(cmd, **_):
        did.append(cmd)
        return subprocess.CompletedProcess(cmd, next(ends, 0), "", "")

    with mock.patch.object(tool, "run", run), mock.patch.object(tool.platform, "system", lambda: system), contextlib.redirect_stdout(io.StringIO()):
        return action([]), did


def test_a_build_is_one_for_a_release_from_the_locked_versions():
    rc, did = started(tool.cmd_build)
    assert rc == 0 and [cmd[0] for cmd in did] == ["pnpm", "cargo", "go"], did
    assert {"--release", "--locked", "--workspace"} <= set(did[1]) and "-mod=readonly" in did[2], did
    rc, did = started(tool.cmd_build, codes=[0, 101])
    assert rc == 101 and len(did) == 2, "a build that failed goes on, or says that it worked"


def test_the_pages_are_tested_whole_on_every_system():
    every = {path.name.split(".")[0] for path in (ROOT / "tests" / "ui").glob("*.spec.ts")}
    chosen = lambda system: next(set(cmd[4:]) for cmd in started(tool.cmd_test_ui, system)[1] if "@cavevpn/desktop" in cmd)
    assert chosen("Darwin") == set(), "on a Mac nothing is left out"
    assert chosen("Linux") == chosen("Windows") == every - {"visual"} and "first" in every


def test_preparing_asks_for_the_lock_files():
    exists = Path.exists
    for lock in ("go.sum", "Cargo.lock", "pnpm-lock.yaml"):
        with mock.patch.object(Path, "exists", lambda path, lock=lock: path != ROOT / lock and exists(path)):
            rc, did = started(tool.cmd_bootstrap)
        assert rc == 1 and not did, lock


def test_an_unknown_action_is_refused():
    r = task("no-such-action")
    assert r.returncode == 2 and "unknown action" in r.stdout, r.stdout + r.stderr


if __name__ == "__main__":
    tests = [value for name, value in list(globals().items()) if name.startswith("test_")]
    for test in tests:
        test()
    print(f"task_test ok ({len(tests)} tests)")
