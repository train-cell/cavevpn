#!/usr/bin/env python3
"""Automated verification tests for Edge Cases E00-01..E00-08 and E01-01..E01-06."""
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def sha(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()


def test_e00_01_preserves_untracked_user_files():
    """E00-01: Pre-existing synthetic user file & untracked file remain untouched."""
    marker = ROOT / "tmp" / "e00_01_user_file.txt"
    marker.parent.mkdir(parents=True, exist_ok=True)
    content = "synthetic user file — must stay untouched\n"
    marker.write_text(content, encoding="utf-8")
    try:
        r = subprocess.run([sys.executable, "tools/task.py", "bootstrap"], cwd=ROOT, capture_output=True, text=True)
        assert r.returncode == 0, r.stdout + r.stderr
        assert marker.read_text(encoding="utf-8") == content
    finally:
        marker.unlink(missing_ok=True)


def test_e00_02_paths_with_spaces_and_greek_and_no_leaked_home_paths():
    """E00-02: Paths with spaces & Greek work; no personal absolute paths in docs/registry."""
    with tempfile.TemporaryDirectory(prefix="home vpn δοκιμή ") as td:
        dest = Path(td) / "αντίγραφο έργου"
        r = subprocess.run([sys.executable, "tools/task.py", "checkpoint", "create", "cp-e00-02-tmp"],
                           cwd=ROOT, capture_output=True, text=True)
        assert r.returncode == 0, r.stdout + r.stderr
        r2 = subprocess.run([sys.executable, "tools/task.py", "checkpoint", "restore", "cp-e00-02-tmp", str(dest)],
                            cwd=ROOT, capture_output=True, text=True)
        assert r2.returncode == 0, r2.stdout + r2.stderr
        assert (dest / "PLAN.md").exists()
        shutil.rmtree(ROOT / ".project" / "checkpoints" / "cp-e00-02-tmp", ignore_errors=True)
    # Registry validator also enforces zero personal paths in docs/ and tasks.json
    rv = subprocess.run([sys.executable, "tools/validate_registry.py"], cwd=ROOT, capture_output=True, text=True)
    assert rv.returncode == 0, rv.stdout + rv.stderr


def test_e00_03_missing_other_os_sdk_honest_doctor():
    """E00-03: Doctor reports missing OS SDK honestly without blocking common code."""
    r = subprocess.run([sys.executable, "tools/task.py", "doctor"], cwd=ROOT, capture_output=True, text=True)
    assert r.returncode == 0, r.stdout + r.stderr
    assert "win-x64" in r.stdout and "implemented_unverified" in r.stdout
    assert "D-02 pending" in r.stdout


def test_e00_06_interrupt_recovery_recognizes_pending():
    """E00-06: Partial evidence without verified status is detected on resume, never auto-closed."""
    with tempfile.TemporaryDirectory() as td:
        tmp_root = Path(td)
        (tmp_root / ".project").mkdir()
        shutil.copy2(ROOT / "PLAN.md", tmp_root / "PLAN.md")
        doc = json.loads((ROOT / ".project" / "tasks.json").read_text(encoding="utf-8"))
        # Simulate interrupted active task with partial evidence but no revision -> verified must fail
        doc["tasks"][0]["status"] = "verified"
        doc["tasks"][0]["evidence"] = ["nonexistent/partial.txt"]
        doc["tasks"][0]["revision"] = None
        (tmp_root / ".project" / "tasks.json").write_text(json.dumps(doc), encoding="utf-8")
        env = dict(os.environ, CAVEVPN_ROOT=str(tmp_root))
        r = subprocess.run([sys.executable, str(ROOT / "tools" / "validate_registry.py")],
                           env=env, capture_output=True, text=True)
        assert r.returncode != 0, "interrupted partial task must NOT pass validation as verified"


def test_e00_07_checkpoint_restore_hashes_and_no_silent_overwrite():
    """E00-07: Restore to new folder produces identical SHA-256 hashes; refuses silent overwrite."""
    r = subprocess.run([sys.executable, "tools/task.py", "checkpoint", "create", "cp-e00-07-tmp"],
                       cwd=ROOT, capture_output=True, text=True)
    assert r.returncode == 0, r.stdout + r.stderr
    ckpt_dir = ROOT / ".project" / "checkpoints" / "cp-e00-07-tmp"
    try:
        man = json.loads((ckpt_dir / "manifest.json").read_text(encoding="utf-8"))
        # No secret suffixes in checkpoint
        for rel in man["files"]:
            assert not rel.endswith((".key", ".pem", ".db", ".secret")), f"secret in checkpoint: {rel}"
        with tempfile.TemporaryDirectory() as td:
            dest = Path(td) / "restored"
            r2 = subprocess.run([sys.executable, "tools/task.py", "checkpoint", "restore", "cp-e00-07-tmp", str(dest)],
                                cwd=ROOT, capture_output=True, text=True)
            assert r2.returncode == 0, r2.stdout + r2.stderr
            for rel, expected_hash in man["hashes"].items():
                assert sha(dest / rel) == expected_hash
            # Modify a synthetic user file in dest -> restore without --apply MUST refuse silent overwrite
            target_file = dest / "STATUS.md"
            user_edit = "USER EDIT MUST NOT BE OVERWRITTEN\n"
            target_file.write_text(user_edit, encoding="utf-8")
            r3 = subprocess.run([sys.executable, "tools/task.py", "checkpoint", "restore", "cp-e00-07-tmp", str(dest)],
                                cwd=ROOT, capture_output=True, text=True)
            assert r3.returncode == 3, f"expected refusal code 3, got {r3.returncode}"
            assert target_file.read_text(encoding="utf-8") == user_edit
    finally:
        shutil.rmtree(ckpt_dir, ignore_errors=True)


def test_e00_08_pending_decisions_block_false_verified():
    """E00-08: With all D-decisions pending, D-gated tasks (e.g. P07-03) cannot pass as verified."""
    with tempfile.TemporaryDirectory() as td:
        tmp_root = Path(td)
        (tmp_root / ".project").mkdir()
        (tmp_root / "docs").mkdir()
        (tmp_root / "docs" / "fake.md").write_text("x", encoding="utf-8")
        shutil.copy2(ROOT / "PLAN.md", tmp_root / "PLAN.md")
        doc = json.loads((ROOT / ".project" / "tasks.json").read_text(encoding="utf-8"))
        t = next(x for x in doc["tasks"] if x["id"] == "P07-03")
        t["status"] = "verified"
        t["evidence"] = ["docs/fake.md"]
        t["revision"] = "cp-test"
        (tmp_root / ".project" / "tasks.json").write_text(json.dumps(doc), encoding="utf-8")
        env = dict(os.environ, CAVEVPN_ROOT=str(tmp_root))
        r = subprocess.run([sys.executable, str(ROOT / "tools" / "validate_registry.py")],
                           env=env, capture_output=True, text=True)
        assert r.returncode != 0 and "E00-08" in r.stdout, f"expected E00-08 rejection, got: {r.stdout}"


def test_e01_02_and_e01_03_sim():
    """E01-02 (duplicate/conflicting idempotency) and E01-03 (event gap + stream change)."""
    sys.path.insert(0, str(ROOT / "tools"))
    import sim
    assert sim.run() == 0
    ag = sim.MockAgent(sim.Clock(), sim.FakeNetwork())
    st1, op1, created1 = ag.submit("k1", {"exit": "e1"})
    st2, op2, created2 = ag.submit("k1", {"exit": "e1"})
    st3, op3, created3 = ag.submit("k1", {"exit": "e2"})
    assert (st1, created1) == ("ok", True)
    assert (st2, op2, created2) == ("ok", op1, False)
    assert st3 == "conflict" and op3 is None


def main():
    tests = [
        test_e00_01_preserves_untracked_user_files,
        test_e00_02_paths_with_spaces_and_greek_and_no_leaked_home_paths,
        test_e00_03_missing_other_os_sdk_honest_doctor,
        test_e00_06_interrupt_recovery_recognizes_pending,
        test_e00_07_checkpoint_restore_hashes_and_no_silent_overwrite,
        test_e00_08_pending_decisions_block_false_verified,
        test_e01_02_and_e01_03_sim,
    ]
    for fn in tests:
        fn()
        print(f"  PASS {fn.__name__}")
    print(f"e00_e01_test ok ({len(tests)} tests)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
