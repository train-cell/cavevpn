#!/usr/bin/env python3
"""Drives the real app, with a real window, against the test agent.

    python3 e2e.py APP TEST_AGENT [--only TEXT | --released]

With --released it tests a build as people get it. That needs root, because
such a build only talks to the system's own address.

Otherwise APP must be built with the probe page and either as a debug build or with the
dev-agent feature. On Linux it needs a display, a window manager, a session
bus and the desktop stand-in, which `scripts/desktop/test-linux.sh` provides.
Nothing outside a temporary home folder is touched.
"""
import json
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from stage import AGENT, APP, LINUX, Program, Stage, home_folder

RELEASED = "--released" in sys.argv
ONLY = sys.argv[4] if len(sys.argv) > 4 else ""
SYSTEM_ADDRESS = "/run/cavevpn/agent.sock"


def key(*keys):
    subprocess.run(["xdotool", "key", "--clearmodifiers", *keys], check=True)


def windows(name):
    found = subprocess.run(["xdotool", "search", "--onlyvisible", "--name", name], capture_output=True, text=True)
    return found.stdout.split()


def explanation():
    """The window that says once what closing does."""
    return windows("Closing the window")


def close_for_the_first_time(s):
    # A slow computer can lose the keys while the window comes up.
    for _ in range(3):
        key("alt+F4")
        if s.until(explanation, 5):
            break
    assert explanation(), "the explanation appeared"
    key("Return")
    assert s.until(lambda: not s.window()), "the window is hidden"


def processes():
    listed = subprocess.run(["ps", "-eo", "pid,ppid,stat,etimes,rss,comm"], capture_output=True, text=True, check=True)
    return listed.stdout.splitlines()[1:]


def pages_of(app):
    """The processes that show the pages of this app. Those of other programs do
    not count, and one that has ended keeps no memory."""
    rows = [(line, *line.split(None, 5)) for line in processes()]
    family = {str(app)}
    while more := {pid for _, pid, parent, *_ in rows if parent in family} - family:
        family |= more
    return [line for line, pid, _, state, _, _, name in rows if pid in family and name.startswith("WebKitWebProc") and state[0] != "Z"]


# --- both systems -----------------------------------------------------------


def the_page_cannot_leave_its_box():
    with Stage() as s:
        s.up().page("boundaries", "popup")
        time.sleep(1)
        names = (
            "shell-only-inspect shell-only-save unknown-command unknown-topic unknown-format shell-plugin "
            "fs-plugin open-window emit remote-fetch inline-eval inline-script popup"
        ).split()
        for name in names:
            answer = s.said(name, 3)
            assert answer and answer.startswith("refused:"), f"{name}: {answer}"
        assert s.page("navigate") in ("tauri://localhost", "http://tauri.localhost")
        assert not s.requests("exits.inspect") and not s.requests("diagnostics.save")


def a_late_page_gets_the_full_state_first():
    with Stage("EXIT_ACTIVE") as s:
        s.up()
        first = s.said("state")
        assert first.startswith("EXIT_ACTIVE/stream-1/"), first
        assert s.said("link") == "ready"


def without_an_agent_the_last_state_is_shown_without_proof():
    with home_folder() as home:
        with Stage("EXIT_ACTIVE", home=home) as s:
            s.up()
            assert s.said("state"), "the page saw the state"
            if not LINUX:
                return "only on Linux: this system gives no way to quit cleanly from here"
            quit_from_tray(s)
            code = s.ended()
            assert code == 0, f"it ended with {code}"
        with Stage("OFF", home=home, agent=False) as s:
            time.sleep(3)
            s.start_agent()
            s.up()
            assert s.until(lambda: len(s.all_said("state")) >= 2), s.all_said("state")
            first, *_, last = s.all_said("state")
            assert first == "EXIT_ACTIVE/last-known/0/0" and last.startswith("OFF/"), s.all_said("state")
            assert s.until(lambda: s.all_said("link")[-1:] == ["ready"]), s.all_said("link")
            assert s.all_said("link")[0] in ("connecting", "unreachable"), s.all_said("link")


def a_lost_answer_never_repeats_the_change():
    with Stage() as s:
        s.up()
        since = s.mark
        s.agent.order("lose-next")
        assert s.page("patch") == "ok"
        sent = s.requests("preferences.patch", since)
        assert len(sent) == 2 and sent[0]["key"] == sent[1]["key"], sent
        done = [l for l in s.agent.lines[since:] if l.get("committed") == "preferences.patch"]
        assert len(done) == 1, done


def a_double_click_connects_once():
    with Stage() as s:
        s.up()
        since = s.mark
        assert s.page("connect-twice") == "fulfilled+fulfilled"
        assert len(s.requests("connection.connect", since)) == 1


def a_missing_event_brings_a_full_snapshot():
    with Stage() as s:
        s.up().said("state")
        since = s.mark
        s.agent.order("gap")
        s.agent.order("state DEGRADED")
        answer = s.said("state", 5, since)
        assert answer and answer.startswith("DEGRADED/"), answer
        assert len(s.requests("core.snapshot", since)) == 1


def a_burst_reaches_the_page_as_a_few_events():
    with Stage() as s:
        s.up().said("state")
        s.agent.order("flood 5000")
        time.sleep(2)
        count = s.page("count")
        events = int(count.split()[1].split("=")[1])
        assert count.endswith(f"last={1_000_000 + 4999 * 4096}"), count
        assert events <= 40, count
        return count


def a_silent_agent_is_noticed_within_five_seconds():
    with Stage("EXIT_ACTIVE") as s:
        s.up().said("state")
        # A busy computer can only make this longer, so one of three has to be in time.
        took = []
        while not took or took[-1] > 6 and len(took) < 3:
            since, start = s.mark, time.time()
            s.agent.order("hang on")
            assert s.agent.wait(lambda l: l.get("disconnected"), 30, since), "it never noticed"
            took.append(time.time() - start)
            s.agent.order("hang off")
            assert s.until(lambda: s.all_said("link", since)[-1:] == ["ready"], 20), s.all_said("link", since)
            assert "unreachable" in s.all_said("link", since)
        assert took[-1] <= 6, took
        return f"after {took[-1]:.1f} s"


def a_frozen_page_is_replaced():
    with Stage("EXIT_ACTIVE") as s:
        s.up()
        time.sleep(1)
        since = s.mark
        s.page("freeze", "")
        time.sleep(1)
        start = time.time()
        s.agent.order("tick 1000")
        assert s.said("started", 30, since) is not None, s.errors
        took = time.time() - start
        assert s.app.poll() is None
        assert len(s.requests("core.snapshot", since)) <= 3
        return f"after {took:.1f} s"


def a_restarted_agent_is_found_again():
    with Stage("EXIT_ACTIVE") as s:
        s.up().said("state")
        s.agent.stop()
        time.sleep(1)
        s.state = "OFF"
        s.start_agent()
        assert (s.said("state", 10) or "").startswith("OFF/"), s.agent.lines[-5:]


def a_second_start_only_brings_the_window_forward():
    with Stage() as s:
        s.up()
        since = s.mark
        second = subprocess.run([APP, "--open=filters"], env=s.env, timeout=20)
        assert second.returncode == 0
        assert s.agent.wait(lambda l: l if l.get("request") == "core.snapshot" else None, 5, since)
        assert s.said("started", 1, since) is None, "no second page"
        assert s.app.poll() is None


# --- Linux, where the whole desktop is ours ---------------------------------


def quit_from_tray(s):
    s.desktop.order(f"click {s.tray()['tray'][-1]}")


def the_tray_follows_the_agent_without_waiting_for_the_page():
    with Stage() as s:
        s.up()
        assert s.until(lambda: s.tray().get("tray") == ["VPN is off", "Open", "Quit"]), s.tray()
        icons = {s.tray()["icon"]}
        for state, words, action in [
            ("CHECKING", "Checking the exit and DNS", None),
            ("EXIT_ACTIVE", "External exit active", "Disconnect"),
            ("BLOCKED", "Internet is cut for protection", "Open"),
            ("DEGRADED", "Limited protection", "Disconnect"),
        ]:
            s.agent.order(f"state {state}")
            assert s.until(lambda: s.tray()["tray"][0] == words, 3), (state, s.tray())
            tray = s.tray()
            assert action is None or tray["tray"][1] == action, tray
            icons.add(tray["icon"])
        assert len(icons) == 5, icons
        s.page("text")
        assert s.until(lambda: s.tray()["tray"] == ["Page words", "Server", "Page action", "Open", "Quit"]), s.tray()
        # The words belong to the old state, so they go with it.
        s.agent.order("state BLOCKED")
        assert s.until(lambda: s.tray()["tray"][0] == "Internet is cut for protection", 3), s.tray()
        begin = time.time()
        s.page("late-text")
        time.sleep(1)
        # Something may still be drawn for the current state, but nothing else.
        after = {t["tray"][0] for _, t in s.tray_history(begin)} | {s.tray()["tray"][0]}
        assert after == {"Internet is cut for protection"}, f"late words replaced those of the current state: {after}"
        s.agent.stop()
        assert s.until(lambda: s.tray()["tray"][0] == "I cannot confirm the current protection"), s.tray()


def without_the_agent_nothing_ever_claims_protection():
    """Killed or frozen in the middle of an active connection, then an app that
    starts again after a clean end and after a crash."""
    notes = []
    with home_folder() as home:
        for blow, limit in ((signal.SIGKILL, 1.0), (signal.SIGSTOP, 6.0)):
            with Stage("EXIT_ACTIVE", home=home) as s:
                s.up()
                assert s.until(lambda: s.tray()["tray"][0] == "External exit active"), s.tray()
                active = s.tray()
                # The page tells the agent what it saw, and tells the next one
                # what this one did not answer. That must not be the old state.
                assert s.until(lambda: s.all_said("state")), "the page heard nothing"
                assert s.page("count")
                begin = time.time()
                s.agent.process.send_signal(blow)
                assert s.until(lambda: s.tray()["tray"][0] == "I cannot confirm the current protection"), s.tray()
                time.sleep(3)
                changes = s.tray_history(begin)
                took = changes[0][0] - begin
                assert took < limit, f"the tray claimed protection for {took:.1f} s after {blow.name}"
                claims = [c for _, c in changes if c["icon"] == active["icon"] or "External exit active" in str(c)]
                assert not claims, claims
                notes.append(f"{blow.name} seen after {took * 1000:.0f} ms")
                if blow == signal.SIGSTOP:
                    # Without waking it: awake, it would truly say active.
                    s.agent.process.kill()
                    s.agent.process.wait()
                # What the page saw meanwhile comes out once an agent answers.
                s.state = "OFF"
                s.start_agent()
                assert s.until(lambda: any(t.startswith("OFF/") for t in s.all_said("state")), 15), s.all_said("state")
                assert not [t for t in s.all_said("state") if not t.startswith("OFF/")], s.all_said("state")
                assert {"connecting", "unreachable"} & set(s.all_said("link")), s.all_said("link")
        for end in ("quit", "crash"):
            with Stage("EXIT_ACTIVE", home=home) as s:
                s.up()
                assert s.until(lambda: s.tray()["tray"][0] == "External exit active"), s.tray()
                s.agent.process.kill()
                if end == "crash":
                    s.app.kill()
                else:
                    quit_from_tray(s)
                assert s.ended() is not None
            with Stage(home=home, agent=False) as s:
                assert s.until(s.window)
                time.sleep(3)
                shown = s.tray_history()
                assert shown and not [c for _, c in shown if c["icon"] == active["icon"]], shown
                assert {c["tray"][0] for _, c in shown} == {"I cannot confirm the current protection"}, shown
                s.state = "OFF"
                s.start_agent()
                s.up()
                assert s.until(lambda: s.all_said("state")[-1:] and s.all_said("state")[-1].startswith("OFF/"))
                early = [t for t in s.all_said("state") if not t.startswith("OFF/")]
                assert all(t.endswith("/last-known/0/0") for t in early), early
    return ", ".join(notes)


def the_tray_can_stop_the_vpn_with_a_frozen_page():
    with Stage("EXIT_ACTIVE") as s:
        s.up()
        assert s.until(lambda: s.tray()["tray"][1] == "Disconnect")
        s.page("freeze", "")
        time.sleep(0.5)
        since = s.mark
        s.desktop.order("click Disconnect")
        assert s.agent.wait(lambda l: l if l.get("committed") == "connection.disconnect" else None, 3, since)


def one_failure_is_one_notification():
    with Stage("EXIT_ACTIVE", arguments=["--hidden"]) as s:
        def shown():
            return [l for l in s.desktop.lines if "notification" in l or "withdrawn" in l]

        assert s.until(lambda: s.tray()["tray"][0] == "External exit active"), s.tray()
        for state in ["DEGRADED", "BLOCKED", "CONNECTING", "BLOCKED", "CHECKING", "BLOCKED"]:
            s.agent.order(f"state {state}")
            time.sleep(0.4)
        first, second = shown()
        assert first["notification"] == second["notification"] == second["replaces"], shown()
        s.agent.order("state EXIT_ACTIVE")
        assert s.until(lambda: len(shown()) == 3) and shown()[2]["replaces"] == first["notification"], shown()
        for line in shown():
            text = line["title"] + line["body"]
            assert not any(c.isdigit() for c in text) and "exit-example" not in text and "/" not in text
        # A click on it opens the window.
        assert not s.window()
        s.desktop.order("press")
        assert s.until(s.window), "the window opened"


def closing_hides_the_window_and_says_so_once():
    with Stage("EXIT_ACTIVE") as s:
        s.up()
        assert s.until(s.window)
        assert s.until(s.in_front), "the window has the focus"
        key("alt+F4")
        assert s.until(explanation), "the explanation appeared"
        since = s.mark
        key("Return")
        assert s.until(lambda: not s.window()), "the window is hidden"
        assert s.app.poll() is None
        assert s.agent.wait(lambda l: l if l.get("visible") is False else None, 3, since), "the agent knows"
        assert not [l for l in s.agent.lines if "committed" in l], "closing changes nothing"
        s.desktop.order("click Open")
        assert s.until(s.window), "the window is back"
        time.sleep(0.5)
        assert s.until(s.in_front), "the window has the focus"
        key("alt+F4")
        assert s.until(lambda: not s.window()) and not explanation(), "no second explanation"


def without_a_tray_closing_ends_only_the_app():
    with Stage("EXIT_ACTIVE", tray=False) as s:
        s.up()
        assert s.until(s.window)
        assert s.until(s.in_front), "the window has the focus"
        key("alt+F4")
        time.sleep(1)
        key("Return")
        assert s.ended() == 0
        assert not [l for l in s.agent.lines if "committed" in l], "the connection stays"


def a_tray_that_disappears_does_not_hide_the_app():
    with Stage() as s:
        s.up()
        assert s.until(s.window)
        s.desktop.order("leave")
        time.sleep(0.3)
        assert s.until(s.in_front), "the window has the focus"
        key("alt+F4")
        time.sleep(1)
        key("Return")
        assert s.ended() == 0


def a_window_whose_screen_is_gone_opens_in_sight():
    """Once with the place from the last run, once with a window that was only
    hidden. The screen of the test is 1440 by 900."""

    def place(s):
        out = subprocess.run(["xwininfo", "-id", *s.window()], capture_output=True, text=True).stdout
        found = [re.search(rf"{name}:\s+(-?\d+)", out) for name in ("Absolute upper-left X", "Absolute upper-left Y", "Width", "Height")]
        return tuple(int(f[1]) for f in found) if all(found) else None

    def in_sight(s):
        at = place(s)
        if at is None:  # it can go and come back while it is asked for
            return False
        x, y, width, height = at
        return x >= 0 and y >= 0 and x + width <= 1440 and y + height <= 900

    with home_folder() as home:
        with Stage("EXIT_ACTIVE", home=home) as s:
            s.up()
            assert s.until(s.window)
            assert s.until(s.in_front), "the window has the focus"
            close_for_the_first_time(s)
        saved = next(Path(home).rglob("app-state.json"))
        text = json.loads(saved.read_text())
        text["window"].update(x=5000, y=300, width=1000.0, height=700.0)
        saved.write_text(json.dumps(text))
        with Stage("EXIT_ACTIVE", home=home) as s:
            s.up()
            assert s.until(s.window)
            assert s.until(lambda: in_sight(s)), place(s)
            assert s.until(s.in_front), "the window has the focus"
            before = place(s)
            window = s.window()[0]
            key("alt+F4")
            assert s.until(lambda: not s.window()), "the window is hidden"
            subprocess.run(["xdotool", "windowmove", window, "5000", "300"], timeout=10)
            time.sleep(0.5)
            s.desktop.order("click Open")
            assert s.until(s.window)
            assert s.until(lambda: in_sight(s)), place(s)
            assert s.until(s.in_front), "the window has the focus"
            assert place(s)[2:] == before[2:], (place(s), before)


def a_hidden_start_opens_no_window():
    with Stage(arguments=["--hidden"]) as s:
        assert s.agent.wait(lambda l: l if l.get("request") == "core.snapshot" else None)
        time.sleep(1.5)
        assert not s.window() and s.said("started", 0.1) is None
        s.desktop.order("click Open")
        s.up()
        assert s.until(s.window)


def a_page_hidden_for_long_gives_its_memory_back():
    with Stage("EXIT_ACTIVE", env={"CAVEVPN_KEEP_HIDDEN": "2"}) as s:
        s.up()
        assert s.until(s.window)
        assert pages_of(s.app.pid), "the page has a process"
        assert s.until(s.in_front), "the window has the focus"
        close_for_the_first_time(s)
        assert s.until(lambda: not pages_of(s.app.pid), 10), "\n".join(["a page is still there", *pages_of(s.app.pid), "", *processes()])
        assert s.app.poll() is None
        since = s.mark
        s.desktop.order("click Open")
        assert s.said("started", 15, since) is not None, "a new page"


def starting_at_login_is_written_only_on_request():
    with Stage() as s:
        s.up()
        entry = s.home / ".config/autostart/cave-vpn.desktop"
        assert not entry.exists()
        assert s.page("autostart") == "on"
        assert entry.exists() and f'Exec="{APP}" --hidden' in entry.read_text(), entry.read_text()
        assert s.page("autostart-off", "autostart") == "off"
        assert not entry.exists()


def a_picked_file_goes_to_the_agent_and_not_to_the_page():
    with Stage() as s:
        s.up()
        assert s.until(s.window)
        path = s.home / "private-name.conf"
        path.write_text("[Interface]\n# made up\n")
        since = s.mark
        s.count += 1
        s.agent.order(f"order import#{s.count}")
        assert s.until(lambda: windows("Add an exit from a file"), 15), "no window to choose a file"
        time.sleep(1)  # until it takes the keys
        key("ctrl+l")
        subprocess.run(["xdotool", "type", "--delay", "15", str(path)], check=True)
        time.sleep(0.5)
        key("Return")
        answer = s.said("import", 8, since)
        assert answer and answer.startswith("keys:handle") or "handle" in (answer or ""), answer
        inspected = [l for l in s.agent.lines[since:] if "inspected" in l]
        assert inspected == [{"inspected": len(path.read_text()), "format": "wireguard"}], inspected
        assert "private-name" not in json.dumps(s.agent.lines)


# --- the build as people get it ---------------------------------------------


def a_released_app_only_listens_to_the_system():
    """The variable points at another agent, which must hear nothing."""
    os.makedirs(os.path.dirname(SYSTEM_ADDRESS), exist_ok=True)
    with home_folder() as folder:
        decoy_address = f"{folder}/decoy.sock"
        decoy = Program(AGENT, decoy_address, "OFF")
        assert decoy.wait(lambda l: l.get("ready"))
        env = {"CAVEVPN_AGENT_SOCKET": decoy_address, "WEBKIT_INSPECTOR_SERVER": "127.0.0.1:19222"}
        with Stage("EXIT_ACTIVE", address=SYSTEM_ADDRESS, env=env) as s:
            s.up()
            assert s.said("state").startswith("EXIT_ACTIVE/")
            assert not [l for l in decoy.lines if "connected" in l], decoy.lines
            assert not s.errors, f"it still prints {s.errors}"
            time.sleep(1)
            listening = open("/proc/net/tcp").read() + open("/proc/net/tcp6").read()
            assert ":4B06" not in listening, "the inspector listens"
        decoy.stop()


def another_user_cannot_play_the_agent():
    folder = os.path.dirname(SYSTEM_ADDRESS)
    os.makedirs(folder, exist_ok=True)
    os.chmod(folder, 0o777)
    if os.path.exists(SYSTEM_ADDRESS):
        os.remove(SYSTEM_ADDRESS)
    with Stage("EXIT_ACTIVE", address=SYSTEM_ADDRESS, user="65534") as s:
        assert s.until(lambda: s.tray()["tray"][0] == "I cannot confirm the current protection"), s.tray()
        assert s.agent.wait(lambda l: l.get("connected")), "it did try"
        time.sleep(1)
        assert not [l for l in s.agent.lines if "request" in l], s.agent.lines


ON_RELEASE = [a_released_app_only_listens_to_the_system, another_user_cannot_play_the_agent]
BOTH = [
    the_page_cannot_leave_its_box,
    a_late_page_gets_the_full_state_first,
    without_an_agent_the_last_state_is_shown_without_proof,
    a_lost_answer_never_repeats_the_change,
    a_double_click_connects_once,
    a_missing_event_brings_a_full_snapshot,
    a_burst_reaches_the_page_as_a_few_events,
    a_silent_agent_is_noticed_within_five_seconds,
    a_frozen_page_is_replaced,
    a_restarted_agent_is_found_again,
    a_second_start_only_brings_the_window_forward,
]
ONLY_LINUX = [
    the_tray_follows_the_agent_without_waiting_for_the_page,
    without_the_agent_nothing_ever_claims_protection,
    the_tray_can_stop_the_vpn_with_a_frozen_page,
    one_failure_is_one_notification,
    closing_hides_the_window_and_says_so_once,
    without_a_tray_closing_ends_only_the_app,
    a_tray_that_disappears_does_not_hide_the_app,
    a_window_whose_screen_is_gone_opens_in_sight,
    a_hidden_start_opens_no_window,
    a_page_hidden_for_long_gives_its_memory_back,
    starting_at_login_is_written_only_on_request,
    a_picked_file_goes_to_the_agent_and_not_to_the_page,
]

failed = 0
for test in ON_RELEASE if RELEASED else BOTH + (ONLY_LINUX if LINUX else []):
    name = test.__name__.replace("_", " ")
    if ONLY not in name:
        continue
    begin = time.time()
    try:
        note = test()
        print(f"ok    {name} ({time.time() - begin:.1f} s){': ' + note if note else ''}", flush=True)
    except Exception as error:  # noqa: BLE001 - every failure is reported
        failed += 1
        print(f"FAIL  {name}: {type(error).__name__} {error}", flush=True)
print(f"{failed} failed")
sys.exit(1 if failed else 0)
