#!/usr/bin/env python3
"""The entry point for developers keeps to itself and tells the truth about this computer."""
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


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


def test_an_unknown_action_is_refused():
    r = task("no-such-action")
    assert r.returncode == 2 and "unknown action" in r.stdout, r.stdout + r.stderr


if __name__ == "__main__":
    tests = [value for name, value in list(globals().items()) if name.startswith("test_")]
    for test in tests:
        test()
    print(f"task_test ok ({len(tests)} tests)")
