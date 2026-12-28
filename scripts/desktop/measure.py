#!/usr/bin/env python3
"""Measures the desktop app: start, answers, processor, wake-ups and memory.

    python3 scripts/desktop/measure.py APP TEST_AGENT [--starts 10] [--seconds 20] [--json FILE]

APP needs the dev-agent feature, see apps/desktop/src-tauri/tests/stage.py.
With the probe page as its web view the time of an answer is measured too.
With the real one the other numbers mean more.

How the numbers come about:

start      milliseconds since the process began, as the app itself notes them.
answer     from the call in the page to the answer in the page. Page clocks
           are coarse on purpose, often a full millisecond.
processor  time used by the app and its web processes, in percent of one core.
wake-ups   how often per second a thread of those processes had to be woken.
memory     PSS on Linux and the footprint on macOS. Both count shared pages
           only once or not at all, unlike RSS.

Under Xvfb the globe is drawn by the processor. The numbers for a visible page
are then far higher than on a computer with a screen.
"""
import argparse
import ctypes
import json
import statistics
import sys
import time
from pathlib import Path

parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
parser.add_argument("app")
parser.add_argument("agent")
parser.add_argument("--starts", type=int, default=10)
parser.add_argument("--seconds", type=float, default=20)
parser.add_argument("--json", type=Path)
options = parser.parse_args()

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "apps/desktop/src-tauri/tests"))
from stage import LINUX, Stage  # noqa: E402 - needs the path above


class Linux:
    @staticmethod
    def family(root):
        """The app and everything it started."""
        parents = {}
        for stat in Path("/proc").glob("[0-9]*/stat"):
            try:
                parents[int(stat.parent.name)] = int(stat.read_text().rpartition(")")[2].split()[1])
            except (OSError, ValueError, IndexError):
                pass
        found = {root}
        while True:
            more = {p for p, parent in parents.items() if parent in found} - found
            if not more:
                return found
            found |= more

    @staticmethod
    def use(pid):
        """Seconds of processor time and wake-ups of each thread, and bytes."""
        busy, wakes = {}, {}
        for task in Path(f"/proc/{pid}/task").iterdir():
            try:
                nanoseconds = int((task / "schedstat").read_text().split()[0])
                status = (task / "status").read_text()
            except (OSError, IndexError):
                continue
            busy[task.name] = nanoseconds / 1e9
            wakes[task.name] = int(status.split("\nvoluntary_ctxt_switches:")[1].split()[0])
        rollup = Path(f"/proc/{pid}/smaps_rollup").read_text()
        return busy, wakes, int(rollup.split("\nPss:")[1].split()[0]) * 1024


class Mac:
    system = ctypes.CDLL(None)

    class Usage(ctypes.Structure):  # rusage_info_v2
        _fields_ = [("uuid", ctypes.c_uint8 * 16)] + [
            (name, ctypes.c_uint64)
            for name in (
                "user system idle_wakes interrupt_wakes pageins wired resident footprint "
                "start exit child_user child_system child_idle child_interrupt child_pageins child_elapsed read written"
            ).split()
        ]

    class Timebase(ctypes.Structure):
        _fields_ = [("numerator", ctypes.c_uint32), ("denominator", ctypes.c_uint32)]

    @classmethod
    def usage(cls, pid):
        usage = cls.Usage()
        if cls.system.proc_pid_rusage(pid, 2, ctypes.byref(usage)) != 0:
            raise ProcessLookupError(pid)
        return usage

    @classmethod
    def family(cls, root):
        """The system starts the web processes, so the app is not their parent.

        They answer to the same program as the app and are younger. Other
        copies of WebKit, such as those of browser tests, live elsewhere.
        """
        pids = (ctypes.c_int * 8192)()
        count = cls.system.proc_listallpids(pids, ctypes.sizeof(pids))
        responsible = cls.system.responsibility_get_pid_responsible_for_pid
        born, found = cls.usage(root).start, {root}
        for pid in pids[:count]:
            path = ctypes.create_string_buffer(4096)
            cls.system.proc_pidpath(pid, path, 4096)
            if not path.value.startswith(b"/System/") or b"/com.apple.WebKit." not in path.value:
                continue
            try:
                if responsible(pid) in (root, responsible(root)) and cls.usage(pid).start > born:
                    found.add(pid)
            except ProcessLookupError:
                pass
        return found

    @classmethod
    def use(cls, pid):
        usage, base = cls.usage(pid), cls.Timebase()
        cls.system.mach_timebase_info(ctypes.byref(base))
        ticks = usage.user + usage.system
        seconds = ticks * base.numerator / base.denominator / 1e9
        return {pid: seconds}, {pid: usage.idle_wakes + usage.interrupt_wakes}, usage.footprint


SYSTEM = Linux if LINUX else Mac


def watch(root, seconds):
    """What the app does on its own for a while."""

    def look():
        uses = {}
        for pid in SYSTEM.family(root):
            try:
                uses[pid] = SYSTEM.use(pid)
            except (OSError, ProcessLookupError):
                pass
        return uses

    before, begin = look(), time.monotonic()
    time.sleep(seconds)
    after, passed = look(), time.monotonic() - begin
    if root not in after:
        sys.exit("the app ended while it was measured")

    def grown(pids, what):
        """Threads come and go. One that ended takes its last bit with it."""
        return sum(now - before[p][what].get(t, 0) for p in pids for t, now in after[p][what].items()) / passed

    def part(pids):
        pids = [p for p in pids if p in before and p in after]
        return {
            "processorPercent": round(grown(pids, 0) * 100, 3),
            "wakeupsPerSecond": round(grown(pids, 1), 1),
            "memoryMiB": round(sum(after[p][2] for p in pids) / 2**20, 1),
        }

    return {"app": part([root]), "web": part([p for p in after if p != root]), "processes": len(after)}


def start_times(stage):
    marks = {}
    for line in stage.errors:
        words = line.split()
        if len(words) == 3 and words[0] == "timing":
            marks[words[1]] = float(words[2])
    return marks


def ready(stage):
    assert stage.until(lambda: "page-asks" in start_times(stage), 20), f"the page never asked: {stage.errors}"


result = {"system": sys.platform, "appBytes": Path(options.app).stat().st_size}

starts = []
for _ in range(options.starts):
    with Stage("EXIT_ACTIVE") as s:
        ready(s)
        starts.append(start_times(s))
result["startMs"] = {
    name: {
        "median": round(statistics.median(times), 1),
        "least": min(times),
        "most": max(times),
    }
    for name in ("window-visible", "page-loaded", "page-asks")
    if (times := [m[name] for m in starts if name in m])
}
result["starts"] = options.starts

with Stage("EXIT_ACTIVE") as s:
    s.agent.order("prefer onboardingDone")
    ready(s)
    result["answerMs"] = s.page("round-trip", seconds=20) if s.said("started", 1) else "needs the probe page"
    s.agent.order("tick 1000")  # the agent reports once a second to a visible page
    time.sleep(5)
    result["visible"] = watch(s.app.pid, options.seconds)

with Stage("EXIT_ACTIVE", arguments=["--hidden"]) as s:
    assert s.agent.wait(lambda l: l if l.get("request") == "core.snapshot" else None)
    time.sleep(5)
    result["trayOnly"] = watch(s.app.pid, options.seconds)

print(json.dumps(result, indent=2))
if options.json:
    options.json.write_text(json.dumps(result, indent=2) + "\n")
