#!/usr/bin/env python3
"""The matrix refuses a claim that its proof cannot carry."""
import copy
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tools"))
from feature_matrix import page, problems  # noqa: E402

DATA = json.loads((ROOT / "features.json").read_text(encoding="utf-8"))


def refused(change):
    """What is wrong after `change` to a copy. The row with its ID comes from the real file."""
    data = copy.deepcopy(DATA)
    change({row["id"]: row for key in ("services", "tools", "own", "suites") for row in data[key]}, data)
    return problems(data)


def test_the_real_file_is_fine():
    assert problems(DATA) == []


def test_a_status_cannot_say_more_than_the_proof():
    def says(name, platform, status, proof=None):
        def change(rows, _):
            rows[name]["platforms"][platform] = status
            if proof is not None:
                rows[name]["proof"] = proof
        return refused(change)

    # A test of the pages in a browser is no lab, and a lab is no computer in daily use.
    assert any("linux-x64" in x for x in says("F-GLOBE-SEARCH", "linux-x64", "lab"))
    assert says("T-WIREGUARD", "linux-arm64", "desktop")
    # What ran on a hosted Mac says nothing about Windows, and Linux nothing about a Mac.
    assert says("T-WIREGUARD", "windows-x64", "hosted", ["tools/real-systems/macos.py::connected"])
    assert says("F-SPEED-TEST", "macos-arm64", "lab")
    assert says("T-WIREGUARD", "linux-arm64", "tests", [])
    assert says("T-WIREGUARD", "linux-arm64", "lab", ["tools/lab/run_lab_tests.py::no_such_scenario"])


def test_every_studied_service_keeps_a_row():
    def without(name):
        return refused(lambda _, data: data.update(services=[row for row in data["services"] if row["source"] != name]))

    assert without("AirVPN")
    assert refused(lambda rows, _: rows["F-SPLIT-TUNNEL"].update(also=["Nobody VPN"]))


def test_what_is_not_built_says_what_is_missing_or_why():
    assert refused(lambda rows, _: rows["F-ANTIVIRUS"].pop("why"))
    assert refused(lambda rows, _: rows["F-SPLIT-TUNNEL"]["needs"].pop("el"))
    assert refused(lambda rows, _: rows["F-SPLIT-TUNNEL"]["platforms"].update({"linux-x64": "implemented_unverified"}))
    for lang, later, never in (("en", "## Later", "## Will not be built"), ("el", "## Αργότερα", "## Δεν θα γίνουν")):
        text = page(DATA, lang)
        assert later in text and never in text
        assert text.index(later) < text.index("`F-SPLIT-TUNNEL`") < text.index(never) < text.index("`F-ANTIVIRUS`")


if __name__ == "__main__":
    tests = [value for name, value in list(globals().items()) if name.startswith("test_")]
    for test in tests:
        test()
    print(f"feature_matrix_test ok ({len(tests)} tests)")
