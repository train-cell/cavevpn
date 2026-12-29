#!/usr/bin/env python3
"""What must hold when things go wrong, tried on the real agent.

    python3 tools/lab-engine/agent_lab.py up
    python3 tests/lab/agent_scenarios.py [NAME ...]
    python3 tools/lab-engine/agent_lab.py down

Leaks are counted on the provider's side of the line, not on the computer that
is tested. Two scenarios check the measurement itself: without the VPN and
without the guard it has to find leaks.
"""
import subprocess
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "tools" / "lab-engine"))
import agent_lab as lab  # noqa: E402 - needs the path above
from agent_lab import check  # noqa: E402

EXIT, WEB = "203.0.113.1", "http://198.51.100.10/"
UNIT = "/run/systemd/system/cavevpn-agent.service.d"


def pc(command, ok=True):
    return lab.sh(lab.PC, command, ok=ok)


def state():
    return lab.ask("core.snapshot")["state"]


def protected():
    if state() != "EXIT_ACTIVE":
        lab.connect()


def kill_agent():
    pc("kill -9 $(systemctl show -p MainPID --value cavevpn-agent)")


def the_measurement_finds_leaks(line):
    """With the VPN off, the same programs are seen in the open."""
    line.reset(1)
    lab.traffic()
    leaks = line.report()["Leaks"]
    check(leaks > 0, "nothing was counted although the VPN is off")
    return f"{leaks} packets in the open"


def the_guard_is_what_stops_them(line):
    """Somebody deletes the guard: leaks are counted, and the agent repairs it."""
    protected()
    # The agent is faster than any program can start, so it has to stand still
    # for the first part.
    agent = lab.pid()
    pc(f"kill -STOP {agent}")
    try:
        line.reset(1)
        pc("nft delete table inet cavevpn")
        lab.traffic(2)
        leaks = line.report()["Leaks"]
    finally:
        pc(f"kill -CONT {agent}")
    check(leaks > 0, "no leaks without the guard, so the other results prove nothing")
    lab.until("the guard", lambda: pc("nft list table inet cavevpn", ok=False).returncode == 0, 10)
    line.reset(1)
    lab.traffic()
    line.no_leak()

    away = pc("nft delete table inet cavevpn; a=$(date +%s%N); until nft list table inet cavevpn >/dev/null 2>&1; do :; done; echo $(( ($(date +%s%N) - a) / 1000000 ))").stdout.strip()
    return f"{leaks} packets while the agent stood still, 0 afterwards; when it runs, the guard is back after {away} ms"


def the_agent_is_killed(line):
    protected()
    line.reset(1)
    old = lab.pid()
    kill_agent()
    lab.traffic(3)
    lab.until("a new agent", lambda: lab.pid() not in (0, old))
    lab.until("the connection", lambda: state() == "EXIT_ACTIVE")
    lab.traffic()
    frames = line.no_leak()["Frames"]
    check(lab.seen_as() == EXIT, f"seen as {lab.seen_as()}")
    return f"0 leaks in {frames} frames, connected again"


def recovery_works_without_the_agent(line):
    """The agent is gone for good, the tunnel too, and the journal is damaged."""
    pc("nft add table inet foreign; ip link show wgother >/dev/null 2>&1 || ip link add wgother type wireguard")
    protected()
    line.reset(1)
    pc(f"mkdir -p {UNIT} && printf '[Service]\\nRestart=no\\n' > {UNIT}/lab.conf && systemctl daemon-reload")
    try:
        kill_agent()
        lab.until("the end of the agent", lambda: pc("systemctl is-active -q cavevpn-agent", ok=False).returncode != 0)
        pc("ip link del cavevpn0")
        lab.traffic()
        line.no_leak()
        check(lab.seen_as() is None, "the guard went away together with the agent")
        check(pc("cavevpn doctor", ok=False).returncode != 0, "doctor says that all is well")
        pc("find /var/lib/cavevpn -name '*journal*' -type f -exec sh -c 'printf garbage > \"$1\"' _ {} ';'")
        pc("cavevpn recover --yes")
        pc("cavevpn recover --yes")
        check(lab.seen_as() not in (None, EXIT), "the network did not come back")
        check(pc("getent hosts ok.test", ok=False).returncode == 0, "names do not work after the recovery")
        check(lab.ours_left() == "", f"left behind: {lab.ours_left()}")
        pc("nft list table inet foreign && ip link show wgother")
    finally:
        pc(f"rm -rf {UNIT}; systemctl daemon-reload; systemctl start cavevpn-agent")
    lab.until("the agent", lambda: pc("test -S /run/cavevpn/agent.sock", ok=False).returncode == 0)
    check(state() == "OFF" and lab.seen_as() is not None, "the block came back by itself")
    return "open again, other programs untouched, nothing came back"


def strangers_are_refused(line):
    try:
        lab.ask("core.snapshot", user="1001")
    except lab.Refused as e:
        check("PERMISSION_DENIED" in str(e), f"refused for another reason: {e}")
        return "PERMISSION_DENIED for another account of the computer"
    raise lab.Failed("another account could talk to the agent")


def a_restart_stays_closed(line):
    protected()
    line.reset(1)
    subprocess.run(["docker", "restart", "-t", "5", lab.PC], check=True, capture_output=True)
    lab.until("the agent", lambda: pc("test -S /run/cavevpn/agent.sock", ok=False).returncode == 0, 40)
    lab.traffic()
    seen = lab.seen_as()
    check(seen in (None, EXIT), f"open after the restart: seen as {seen}")
    lab.until("the connection", lambda: state() == "EXIT_ACTIVE")
    frames = line.no_leak()["Frames"]
    lab.disconnect()
    check(lab.ours_left() == "", f"left behind: {lab.ours_left()}")
    return f"0 leaks in {frames} frames, connected again by itself"


def the_power_goes_while_it_connects(line):
    """The computer dies at seven moments of a connection. It comes back closed or protected, and the console works."""
    kept, seen = 0, []
    for delay in (0.15, 0.3, 0.45, 0.6, 0.8, 1.1, 1.5):
        if state() != "OFF":
            lab.disconnect()
        asked = subprocess.Popen(["docker", "exec", "-u", "1000", lab.PC, "/opt/cvlab/ask", "run", "connection.connect", '{"profileId":"strict"}'],
                                 stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(delay)
        subprocess.run(["docker", "kill", lab.PC], check=True, capture_output=True)
        asked.wait()
        files = subprocess.run(["sh", "-c", f"docker cp {lab.PC}:/var/lib/cavevpn/guard - 2>/dev/null | tar t"], capture_output=True, text=True).stdout.split()
        guard = any(f.rstrip("/") != "guard" and "key" not in f for f in files)
        line.reset(1)
        subprocess.run(["docker", "start", lab.PC], check=True, capture_output=True)
        lab.until("the agent", lambda: pc("test -S /run/cavevpn/agent.sock", ok=False).returncode == 0, 40)
        check("Cave VPN" in pc("cavevpn doctor --lang en", ok=False).stdout, "the console says nothing")
        lab.until("a decision", lambda: state() in ("EXIT_ACTIVE", "OFF"), 60)
        if guard:
            kept += 1
            lab.traffic()
            line.no_leak()  # from the first packet after the start
        if state() == "EXIT_ACTIVE":
            line.reset(1)
            lab.traffic()
            line.no_leak()
            check(lab.seen_as() == EXIT, f"seen as {lab.seen_as()}")
        else:
            check(lab.ours_left() == "", f"off, but this is left: {lab.ours_left()}")
        seen.append(state())
    check(0 < kept, "the guard never reached the disk, so this proves nothing")
    lab.disconnect()
    check(lab.ours_left() == "", f"left behind: {lab.ours_left()}")
    return f"guard on the disk {kept} of {len(seen)} times and then 0 leaks from the start on, afterwards {', '.join(seen)}"


def a_dead_exit_is_noticed(line):
    protected()
    line.reset(1)
    # Otherwise the exit comes back without its IPv6 address.
    lab.sh(lab.EXITS[1], "sysctl -qw net.ipv6.conf.wg0.keep_addr_on_down=1")
    lab.sh(lab.EXITS[1], "ip link set wg0 down")
    began = time.monotonic()
    try:
        lab.traffic(3)
        lab.until("the end of 'protected'", lambda: state() != "EXIT_ACTIVE", 95)
        took = time.monotonic() - began
        lab.traffic()
        check(lab.seen_as() is None, "the Internet is open although the exit is dead")
    finally:
        lab.sh(lab.EXITS[1], "ip link set wg0 up")
    lab.until("the connection", lambda: state() == "EXIT_ACTIVE", 60)
    line.no_leak()
    lab.disconnect()
    return f"noticed after {took:.0f} s, 0 leaks, back by itself"


SCENARIOS = [the_measurement_finds_leaks, the_guard_is_what_stops_them, the_agent_is_killed, recovery_works_without_the_agent,
             strangers_are_refused, a_restart_stays_closed, the_power_goes_while_it_connects, a_dead_exit_is_noticed]


def main():
    wanted = sys.argv[1:]
    if unknown := set(wanted) - {f.__name__ for f in SCENARIOS}:
        sys.exit(f"no such scenario: {', '.join(sorted(unknown))}")
    if "Exit 1" not in {e["label"] for e in lab.ask("exits.list")["items"]}:
        lab.add_exit(1)
    if "strict" not in {p["profileId"] for p in lab.ask("profiles.list")["items"]}:
        lab.add_profile("strict")
    if not wanted or SCENARIOS[0].__name__ in wanted:
        if state() != "OFF":
            lab.disconnect()
    line, failed = lab.Line(), 0
    for f in SCENARIOS:
        if wanted and f.__name__ not in wanted:
            continue
        try:
            print(f"PASS {f.__name__}: {f(line)}", flush=True)
        except (lab.Failed, subprocess.TimeoutExpired) as e:
            failed += 1
            print(f"FAIL {f.__name__}: {e}", flush=True)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
