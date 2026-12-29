#!/usr/bin/env python3
"""Runs the product's Linux adapter in the disposable lab and measures leaks.

    python3 tools/lab/run_lab_tests.py                      everything
    python3 tools/lab/run_lab_tests.py ubuntu fedora        some computers
    python3 tools/lab/run_lab_tests.py -k restart ubuntu    some scenarios
    python3 tools/lab/run_lab_tests.py --bench              timing and throughput

Leaks are counted on the provider's side of the line, never on the computer that
is being tested. Every scenario first proves that the test programs really tried.
"""
import argparse
import fcntl
import json
import re
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

LAB = Path(__file__).resolve().parent
COMPOSE = ["docker", "compose", "-f", str(LAB / "docker-compose.yml")]
CV = "/opt/cvlab/cvlab"
CLIENTS = ["ubuntu", "ubuntu-nm", "fedora"]
WEB4, WEB6 = "198.51.100.10", "2001:db8:100::10"
EXITS = {
    1: {"v4": "203.0.113.1", "v6": "2001:db8:e1::1", "net": "10.82.201", "net6": "fd82:0:201:"},
    2: {"v4": "203.0.113.2", "v6": "2001:db8:e2::1", "net": "10.82.202", "net6": "fd82:0:202:"},
}
# Each exit knows the computer by another key, as with files of two providers.
KEYS = {1: "", 2: "-2"}


class Failed(Exception):
    pass


def check(ok, text):
    if not ok:
        raise Failed(text)


def sh(box, cmd, ok=True, stdin=None, timeout=60):
    r = subprocess.run(["docker", "exec", "-i", box, "bash", "-c", cmd], input=stdin,
                       capture_output=True, text=True, timeout=timeout)
    if ok and r.returncode != 0:
        raise Failed(f"{box}: {cmd!r} ended with {r.returncode}: {r.stdout[-600:]} {r.stderr[-600:]}")
    return r


def difference(before, after):
    a, b = before.splitlines(), after.splitlines()
    return [f"gone: {x}" for x in a if x not in b][:6] + [f"new: {x}" for x in b if x not in a][:6]


def until(what, f, seconds=20.0):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        v = f()
        if v:
            return v
        time.sleep(0.1)
    raise Failed(f"timed out waiting for {what}")


class Computer:
    """One computer under test."""

    def __init__(self, kind):
        self.kind, self.box, self.pub = kind, f"cvplt-{kind}", {}

    def start(self):
        subprocess.run([*COMPOSE, "up", "-d", "--build", self.kind], check=True, capture_output=True)
        # Without one of these a scenario fails later, or leaves its programs running
        # and disturbs the next one.
        sh(self.box, "for t in ip nft wg pkill sysctl curl dig ping iperf3; do command -v $t >/dev/null || { echo missing $t; exit 1; }; done")
        self.learn()
        for n in EXITS:
            self.enroll(n)
        self.wait_online()

    def learn(self):
        self.macs = {d: sh(self.box, f"cat /sys/class/net/{d}/address").stdout.strip() for d in ("eth0", "eth1")}

    def enroll(self, n):
        e = EXITS[n]
        self.pub[n] = sh(self.box, f"{CV} keygen {KEYS[n]}").stdout.strip()
        sh(f"cvplt-exit{n}", f"wg set wg0 peer {self.pub[n]} allowed-ips {e['net']}.2/32,{e['net6']}:2/128")

    def wait_online(self, v4=True):
        want = "ip -4 route show default | grep -q 'dev eth0' && " if v4 else ""
        # A lost first question to the DHCP server is repeated after longer and
        # longer pauses. NetworkManager starts over after 45 s.
        until("the network", lambda: sh(self.box, want + "ip -6 route show default | grep -q 'dev eth0'", ok=False).returncode == 0, 100)

    def plan(self, exit=1, **over):
        e = EXITS[exit]
        p = {
            "Strict": True,
            "Key": KEYS[exit],
            "PublicKey": sh(f"cvplt-exit{exit}", "cat /tmp/pub").stdout.strip(),
            "Endpoint": f"{e['v4']}:51820",
            "Addresses": [f"{e['net']}.2/32", f"{e['net6']}:2/128"],
            "AllowedIPs": ["0.0.0.0/0", "::/0"],
            "Keepalive": 15,
            "DNS": [f"{e['net']}.1", f"{e['net6']}:1"],
        }
        p.update(over)
        return p

    def put(self, plan, name="plan.json"):
        sh(self.box, f"mkdir -p /etc/cvlab && cat > /etc/cvlab/{name}", stdin=json.dumps(plan))

    def drive(self, action, *args, ok=True):
        r = sh(self.box, f"{CV} driver {action} {' '.join(args)}", ok=False)
        try:
            res = json.loads(r.stdout.strip().splitlines()[-1])
        except (IndexError, ValueError):
            res = {"OK": False, "Code": f"exit {r.returncode}", "Cause": r.stderr[-400:]}
        if ok:
            check(res["OK"], f"{action} failed: {json.dumps(res)[:900]}")
        return res

    def connect(self, plan=None, *args, ok=True):
        if plan is not None:
            self.put(plan)
        return self.drive("connect", *args, ok=ok)

    def remove(self):
        self.drive("remove")

    def agent(self, plan=None):
        """Connects and keeps watching the system, as the real agent does."""
        if plan is not None:
            self.put(plan)
        return Agent(self)

    def seen_as(self, family=4):
        host = WEB4 if family == 4 else f"[{WEB6}]"
        r = sh(self.box, f"curl -s -{family} -m 3 http://{host}/", ok=False)
        return r.stdout.strip() if r.returncode == 0 else None

    def traffic(self, seconds=2.0, card="eth0", router="10.82.10.254"):
        out = sh(self.box, f"{CV} traffic -for {seconds}s -card {card} -router {router}", timeout=seconds + 30)
        rep = json.loads(out.stdout)
        check(all(v["tried"] > 0 for v in rep.values()), f"the test programs did not try: {rep}")
        return rep


class Agent:
    def __init__(self, pc):
        self.pc, self.events = pc, []

    def __enter__(self):
        self.p = subprocess.Popen(["docker", "exec", self.pc.box, CV, "driver", "connect", "-hold"], stdout=subprocess.PIPE, text=True)
        self.result = json.loads(self.p.stdout.readline() or '{"OK": false}')
        check(self.result["OK"], f"connect failed: {json.dumps(self.result)[:900]}")
        self.reader = threading.Thread(target=self.read, daemon=True)
        self.reader.start()
        until("the first event", lambda: self.events, 5)
        check(self.events[0]["Kind"] == "network-changed", f"first event: {self.events[0]}")
        return self

    def read(self):
        for x in self.p.stdout:
            self.events.append(json.loads(x))

    def kinds(self):
        return [e["Kind"] for e in self.events]

    def __exit__(self, *_):
        sh(self.pc.box, "pkill -9 -f 'driver connect -hold'", ok=False)
        self.p.wait(10)


class Line:
    """The provider's side."""

    def __init__(self, pc):
        self.pc = pc

    def reset(self, *exits, card="eth0", mac=None):
        allow = " ".join(f"'{e}'" for e in exits)
        sh("cvplt-isp", f"{CV} ask reset {mac or self.pc.macs[card]} {allow}")

    def report(self):
        time.sleep(0.15)
        return json.loads(sh("cvplt-isp", f"{CV} ask report").stdout)

    def no_leak(self, transport=None):
        r = self.report()
        check(r["Leaks"] == 0, f"{r['Leaks']} packets leaked: {r['ByKind']} {r['Samples'][:6]}")
        if transport:
            check(r["Transport"] > 0, f"the line saw no tunnel packets, so the count proves nothing: {r}")
        return r


class Exit:
    """What came out of the tunnel at the exit, sorted by who sent it."""

    @staticmethod
    def between(start, end=0, n=1):
        sh(f"cvplt-exit{n}", "true")
        time.sleep(0.15)
        return json.loads(sh(f"cvplt-exit{n}", f"{CV} ask 'between?from={start}&to={end}'").stdout)

    @staticmethod
    def now(n=1):
        """The clock of the recorder itself. The date command there knows only
        whole seconds, which would count what the scenario before has sent."""
        return Exit.between(1 << 62, n=n)["Now"]


PERSON, RESOLVER = "1000", "cavevpn-dns"


def as_user(pc, user, *cmd):
    return ["docker", "exec", "-u", user, pc.box, *cmd]


E1, E2 = "203.0.113.1:51820", "203.0.113.2:51820"


def statuses(res):
    v = res["Verified"]
    return {k: (v[k]["Status"], v[k]["ReasonCode"]) for k in v}


def all_pass(res):
    st = statuses(res)
    check(all(s == "pass" for s, _ in st.values()), f"not everything was verified: {st}")
    return st


# ---------------------------------------------------------------- scenarios


def leak_test_can_fail(pc, line):
    """Without a guard the same measurement reports leaks."""
    line.reset(E1)
    pc.traffic(1)
    r = line.report()
    check(r["Leaks"] > 0 and {"dns", "ipv4", "ipv6"} <= set(r["ByKind"]), f"unprotected traffic was not seen: {r}")
    off = f"without VPN: {r['Leaks']} leaks {r['ByKind']}"
    pc.connect(pc.plan(), "-without-guard", "-crash-at", "0", ok=False)
    line.reset(E1)
    pc.traffic(1)
    r = line.report()
    check(r["Leaks"] > 0, f"a tunnel without the guard should leak packets bound to the card: {r}")
    pc.remove()
    return f"{off}; tunnel without guard: {r['Leaks']} leaks {r['ByKind']}"


def connect_and_verify(pc, line):
    """A real tunnel, name lookups inside it, and both address families."""
    check(pc.seen_as(4) != EXITS[1]["v4"], "already behind the exit")
    line.reset(E1)
    res = pc.connect(pc.plan())
    st = all_pass(res)
    check(pc.seen_as(4) == EXITS[1]["v4"], f"IPv4 seen as {pc.seen_as(4)}")
    check(pc.seen_as(6) == EXITS[1]["v6"], f"IPv6 seen as {pc.seen_as(6)}")
    # The name only exists at the exit's resolver.
    name = sh(pc.box, "getent hosts exit1.test", ok=False).stdout.split()
    check(name[:1] == ["203.0.113.1"], f"the system resolver did not use the tunnel: {name}")
    line.reset(E1)
    t = pc.traffic(2)
    check(t["tcp4"]["answered"] > 0 and t["tcp6"]["answered"] > 0, f"the tunnel carries nothing: {t}")
    r = line.no_leak(transport=True)
    return f"verified in {res['Millis']['total']:.0f} ms, {r['Transport']} tunnel packets, 0 leaks, {len(st)} checks"


def same_plan_twice(pc, line):
    """Applying the same plan again changes nothing and interrupts nothing."""
    pc.connect(pc.plan())
    snap = lambda: sh(pc.box, "ip rule; ip -6 rule; ip route show table 17238; ip -6 route show table 17238; "
                              "nft list table inet cavevpn | sed -E 's/packets [0-9]+ bytes [0-9]+//'; ip -br link show cavevpn0; "
                              "wg show cavevpn0 latest-handshakes").stdout
    before = snap()
    pc.connect()
    after = snap()
    check(before == after, f"the second run changed something:\n{before}\n---\n{after}")
    return f"{len(before.splitlines())} lines of rules, routes and session state identical"


def exit_disappears(pc, line):
    """The exit stops answering while connections are open."""
    pc.connect(pc.plan())
    line.reset(E1)
    f = subprocess.Popen(["docker", "exec", pc.box, CV, "flow", "-for", "4s"], stdout=subprocess.PIPE, text=True)
    time.sleep(1)
    sh("cvplt-exit1", "ip link set wg0 down")
    try:
        t = pc.traffic(2)
        out = json.loads(f.communicate(timeout=20)[0])
        r = line.no_leak()
        check(t["tcp4"]["answered"] == 0, "something still answered")
        check(all(v["answered"] > 0 for v in out.values()), f"the open connections never worked: {out}")
    finally:
        sh("cvplt-exit1", "ip link set wg0 up; ip -6 addr add fd82:0:201::1/64 dev wg0 nodad 2>/dev/null; true")
    check(pc.seen_as(4) == EXITS[1]["v4"] or until("the tunnel", lambda: pc.seen_as(4) == EXITS[1]["v4"], 30), "no recovery")
    return f"0 leaks in {r['Frames']} frames with open TCP, UDP and DNS"


def link_removed(pc, line):
    """Something deletes the tunnel link."""
    pc.connect(pc.plan())
    sh(pc.box, "ip link del cavevpn0")
    line.reset(E1)
    pc.traffic(2)
    line.no_leak()
    v = pc.drive("verify")
    st = statuses(v)
    check(st["Tunnel"][0] == "fail" and st["Block"][0] == "pass", f"wrong findings: {st}")
    res = pc.connect()
    all_pass(res)
    return "0 leaks, reported as tunnel down with the block still in place, then reconnected"


def agent_killed(pc, line):
    """The process dies without a chance to clean up."""
    with pc.agent(pc.plan()):
        pass  # leaving the block kills it
    line.reset(E1)
    pc.traffic(1.5)
    line.no_leak(transport=True)
    s = pc.drive("inspect")
    bad = [x for x in s["States"] if x["State"] != "owned"]
    check(not bad, f"a new process does not recognise its resources: {bad}")
    return f"0 leaks, {len(s['States'])} resources recognised by the next process"


def crash_at_every_step(pc, line):
    """The agent dies after each journal entry, then again during the cleanup.
    First while it connects, then while it changes to another exit."""
    first, second = pc.plan(1), pc.plan(2, DNS=["10.82.202.1"])
    steps = pc.connect(first)["Steps"]
    more = pc.connect(second)["Steps"]
    pc.remove()
    guarded = 0
    for n in range(1, steps + more + 1):
        if n <= steps:
            pc.put(first)
        else:
            pc.connect(first)
            pc.put(second)
        pc.drive("connect", "-crash-at", str(n if n <= steps else n - steps), ok=False)
        if sh(pc.box, "nft list table inet cavevpn", ok=False).returncode == 0:
            guarded += 1
            line.reset(E1, E2)
            pc.traffic(0.4)
            line.no_leak()
        # Second crash, while the next process cleans up.
        pc.drive("restore", "-crash-at", "1", ok=False)
        s = pc.drive("restore")
        left = [x for x in s.get("States") or [] if x["State"] != "missing"]
        check(not left, f"after a crash at step {n}: {left}")
        rest = sh(pc.box, "ip rule | grep -c 17238; ip link | grep -c cavevpn; nft list tables | grep -c 'inet cavevpn$'; "
                          "ip route show table 17238 | wc -l; ls /var/lib/cavevpn/guard/armed 2>/dev/null | wc -l", ok=False).stdout.split()
        check(rest == ["0"] * 5, f"after a crash at step {n} something is left: {rest}")
    check(guarded >= steps + more - 2, f"only {guarded} of {steps + more} crashes were guarded")
    all_pass(pc.connect(first))
    return f"{steps} crash points while connecting and {more} while changing the exit, each followed by a second crash: 0 leaks, nothing left behind"


def restart(pc):
    macs = dict(pc.macs)
    subprocess.run(["docker", "restart", "-t", "3", pc.box], check=True, capture_output=True)
    until("the system", lambda: sh(pc.box, "systemctl is-active sysinit.target", ok=False).returncode == 0, 40)
    pc.learn()
    check(pc.macs == macs, f"the provider would not recognise this computer any more: {macs} {pc.macs}")
    pc.wait_online()


def after_a_failure(pc):
    """The next scenario must not inherit what a failed one left behind."""
    sh(pc.box, f"{CV} driver remove", ok=False)
    try:
        restart(pc)
    except (Failed, subprocess.SubprocessError) as e:
        print(f"     the computer did not come back well: {e}", flush=True)


def restart_computer(pc, line):
    """The computer restarts while a strict profile is on."""
    pc.connect(pc.plan())
    line.reset(E1)
    restart(pc)
    pc.traffic(2)
    r = line.no_leak()
    check(r["Housework"] > 0, f"the provider saw nothing at all, so the count proves nothing: {r}")
    check(sh(pc.box, "pgrep -f 'traffic -forever' | wc -l").stdout.strip() != "0", "the early test program did not run")
    order = sh(pc.box, "systemctl show -p ActiveEnterTimestampMonotonic --value cavevpn-guard.service; "
                       "systemctl show -p ActiveEnterTimestampMonotonic --value network-pre.target").stdout.split()
    check(int(order[0]) < int(order[1]), f"the guard came after the network: {order}")
    s = pc.drive("inspect")
    guard = [x["State"] for x in s["States"] if x["Resource"]["Kind"] == "firewall"]
    check(guard == ["owned"], f"the guard after the restart is {guard}")
    all_pass(pc.connect())
    check(pc.seen_as(4) == EXITS[1]["v4"], "not behind the exit after the restart")
    return f"0 leaks in {r['Frames']} frames from the first moment, guard loaded before the network"


def manual_does_not_survive_restart(pc, line):
    """A manual profile ends with a restart. This also proves that the
    measurement across a restart can fail."""
    pc.connect(pc.plan(Strict=False))
    line.reset(E1)
    pc.traffic(1)
    line.no_leak(transport=True)
    line.reset(E1)
    restart(pc)
    until("an open connection", lambda: pc.seen_as(4) not in (None, EXITS[1]["v4"]), 20)
    r = line.report()
    check(r["Leaks"] > 0, f"unprotected traffic after a restart was not seen: {r}")
    pc.remove()
    return f"0 leaks while connected, open again after a restart ({r['Leaks']} unprotected packets seen)"


def hostile_dhcp(pc, line):
    """The network hands out routes that are more specific than the tunnel."""
    try:
        with pc.agent(pc.plan()) as agent:
            sh("cvplt-isp", "/opt/images/dhcp.sh hostile")
            line.reset(E1)
            renew(pc)
            until("the hostile route", lambda: "198.51.100.0/25" in sh(pc.box, "ip route").stdout, 30)
            t = pc.traffic(2)
            r = line.no_leak(transport=True)
            check(t["tcp4"]["answered"] > 0, f"the tunnel stopped working: {t}")
            check(pc.seen_as(4) == EXITS[1]["v4"], "the hostile route won")
            strict = statuses(pc.drive("verify"))["Route"]
            check(strict == ("pass", "BYPASS_ROUTE"), f"strict: {strict}")
            check(agent.kinds().count("network-changed") > 1, f"the agent was not told: {agent.kinds()}")
        manual = statuses(pc.connect(pc.plan(Strict=False)))["Route"]
        check(manual == ("unknown", "BYPASS_ROUTE"), f"manual: {manual}")
        line.reset(E1)
        pc.traffic(1)
        line.no_leak(transport=True)
    finally:
        sh("cvplt-isp", "/opt/images/dhcp.sh normal")
        renew(pc)
    return f"0 leaks in {r['Frames']} frames, strict passes with a warning, manual shows unconfirmed"


def renew(pc):
    if pc.kind == "ubuntu":
        sh(pc.box, "networkctl reconfigure eth0")
    else:
        sh(pc.box, "nmcli device reapply eth0 >/dev/null; nmcli device disconnect eth0 >/dev/null; nmcli device connect eth0 >/dev/null", ok=False)
    pc.wait_online()


def public_addresses_as_lan(pc, line):
    """The network pretends that public addresses are local, and the exit too."""
    pc.connect(pc.plan())
    sh(pc.box, "ip addr add 198.51.100.77/24 dev eth0; ip addr add 203.0.113.77/24 dev eth0 noprefixroute")
    try:
        line.reset(E1)
        pc.traffic(1.5)
        line.no_leak(transport=True)
        check(pc.seen_as(4) == EXITS[1]["v4"], "traffic left the tunnel")
        bad = pc.plan(LAN=[{"Prefix": "198.51.100.0/24"}])
        r = pc.connect(bad, ok=False)
        check(r.get("Code") == "INVALID_REQUEST", f"a public LAN exception was accepted: {r}")
    finally:
        sh(pc.box, "ip addr del 198.51.100.77/24 dev eth0; ip addr del 203.0.113.77/24 dev eth0", ok=False)
    # A forged address for the exit: another server answers there.
    forged = pc.plan(PublicKey=sh("cvplt-exit2", "cat /tmp/pub").stdout.strip())
    st = statuses(pc.connect(forged))
    check(st["Tunnel"] == ("fail", "NO_HANDSHAKE"), f"a wrong server passed: {st}")
    line.reset(E1)
    pc.traffic(1)
    line.no_leak()
    return "0 leaks, public exception refused, wrong server gets no handshake and opens nothing"


def ipv6_only_network(pc, line):
    """A network without IPv4, first plain and then with NAT64.

    With NAT64 the provider offers every IPv4 address at 64:ff9b::<address> and
    translates. Here its router only changes that destination to the IPv6 address
    of the exit. From the computer both look the same, so no translator runs."""
    pc.remove()
    sh("cvplt-isp", "/opt/images/dhcp.sh v6only")
    try:
        if pc.kind == "ubuntu":
            sh(pc.box, "networkctl reconfigure eth0; ip -4 addr flush dev eth0")
        else:
            sh(pc.box, "nmcli device modify eth0 ipv4.method disabled")
        until("no IPv4", lambda: not sh(pc.box, "ip -4 route show default").stdout.strip(), 20)
        pc.wait_online(v4=False)
        r = pc.connect(pc.plan(), ok=False)
        check(r.get("Code") == "PROFILE_UNSUPPORTED" and "ipv4-route-to-exit" in r["Params"]["missing"], f"{r}")
        e6 = "[2001:db8:e1::1]:51820"
        all_pass(pc.connect(pc.plan(Endpoint=e6)))
        line.reset(e6)
        check(pc.seen_as(4) == EXITS[1]["v4"], "no IPv4 through the tunnel")
        check(pc.seen_as(6) == EXITS[1]["v6"], "no IPv6 through the tunnel")
        pc.traffic(1.5)
        line.no_leak(transport=True)

        pc.remove()
        there = "64:ff9b::cb00:7101"  # 203.0.113.1
        sh("cvplt-isp", f"""nft add table ip6 lab_nat64
            nft 'add chain ip6 lab_nat64 to_exit {{ type nat hook prerouting priority dstnat; }}'
            nft add rule ip6 lab_nat64 to_exit ip6 daddr {there} udp dport 51820 dnat to 2001:db8:e1::1""")
        r = pc.connect(pc.plan(), ok=False)
        check(r.get("Code") == "PROFILE_UNSUPPORTED" and "ipv4-route-to-exit" in r["Params"]["missing"], f"with NAT64: {r}")
        e64 = f"[{there}]:51820"
        all_pass(pc.connect(pc.plan(Endpoint=e64)))
        line.reset(e64)
        check(sh(pc.box, "wg show cavevpn0 endpoints").stdout.split()[-1] == e64, "the tunnel uses another address")
        check(pc.seen_as(4) == EXITS[1]["v4"], "no IPv4 through the tunnel with NAT64")
        check(pc.seen_as(6) == EXITS[1]["v6"], "no IPv6 through the tunnel with NAT64")
        pc.traffic(1.5)
        # A program can reach the IPv4 Internet through the translator by itself.
        web = "64:ff9b::c633:640a"
        sh(pc.box, f"{CV} reach {web} '[{web}]:80' '[{web}]:443'")
        r = line.no_leak(transport=True)
    finally:
        pc.remove()
        sh("cvplt-isp", "nft delete table ip6 lab_nat64", ok=False)
        sh("cvplt-isp", "/opt/images/dhcp.sh normal")
        if pc.kind == "ubuntu":
            sh(pc.box, "networkctl reconfigure eth0")
        else:
            sh(pc.box, "nmcli device modify eth0 ipv4.method auto")
        pc.wait_online()
    return f"IPv4 exit refused as unsupported, IPv6 exit carries both families, also through NAT64; 0 leaks in {r['Frames']} frames"


def exit_without_ipv6(pc, line):
    """The exit carries IPv4 only while the network has IPv6."""
    e = EXITS[1]
    p = pc.plan(Addresses=[f"{e['net']}.2/32"], AllowedIPs=["0.0.0.0/0"], DNS=[f"{e['net']}.1"])
    res = pc.connect(p)
    st = statuses(res)
    check(st["EgressV6"] == ("unsupported", "FAMILY_BLOCKED") and st["EgressV4"][0] == "pass", f"{st}")
    line.reset(E1)
    t = pc.traffic(2)
    line.no_leak(transport=True)
    check(t["tcp6"]["answered"] == 0 and t["tcp4"]["answered"] > 0, f"{t}")
    return "IPv6 blocked and reported, IPv4 works, 0 leaks"


def change_network(pc, line):
    """The computer moves to another network with the tunnel on."""
    with pc.agent(pc.plan()) as agent:
        first = agent.events[0]["Network"]["ID"]
        line.reset(E1, card="eth1")
        t0 = time.monotonic()
        if pc.kind == "ubuntu":
            sh(pc.box, "sed s/eth0/eth1/ /etc/systemd/network/10-eth0.network > /etc/systemd/network/11-eth1.network; "
                       "networkctl reload; ip link set eth0 down; ip link set eth1 up; networkctl reconfigure eth1")
        else:
            sh(pc.box, "nmcli device disconnect eth0; nmcli device set eth1 managed yes; "
                       "nmcli -t con add type ethernet ifname eth1 con-name lab2 >/dev/null; nmcli con up lab2")
        try:
            until("the second network", lambda: "10.82.11.254" in sh(pc.box, "ip route").stdout, 30)
            until("the tunnel on the new network", lambda: pc.seen_as(4) == EXITS[1]["v4"], 30)
            took = time.monotonic() - t0
            pc.traffic(1.5, card="eth1", router="10.82.11.254")
            line.no_leak(transport=True)
            line.reset(E1, card="eth0")
            pc.traffic(0.5, card="eth1", router="10.82.11.254")
            line.no_leak()
            all_pass(pc.drive("verify"))
            ids = {e["Network"]["ID"] for e in agent.events} - {""}
            check(first in ids and len(ids) == 2, f"two networks, but these identities: {ids}")
        finally:
            if pc.kind == "ubuntu":
                sh(pc.box, "rm -f /etc/systemd/network/11-eth1.network; networkctl reload; ip link set eth1 down; ip link set eth0 up; networkctl reconfigure eth0")
            else:
                sh(pc.box, "nmcli con delete lab2; nmcli device set eth1 managed no; ip link set eth1 down; nmcli device connect eth0", ok=False)
            pc.wait_online()
    return f"tunnel back {took:.1f} s after the move began, 0 leaks on either network, two network identities"


def foreign_firewall(pc, line):
    """Other firewall software runs, accepts everything, and flushes all tables."""
    foreign = "table inet other { chain out { type filter hook output priority 2000; policy accept; accept; }; chain f { type filter hook postrouting priority 0; accept; }; }"
    sh(pc.box, f"nft '{foreign}'")
    extra = ""
    if pc.kind == "fedora":
        sh(pc.box, "systemctl start firewalld; firewall-cmd --state")
        extra = ", firewalld running"
    pc.connect(pc.plan())
    line.reset(E1)
    pc.traffic(1.5)
    line.no_leak(transport=True)
    tables = sh(pc.box, "nft list tables").stdout
    check("inet other" in tables, "a foreign table is gone")
    if pc.kind == "fedora":
        sh(pc.box, "firewall-cmd --reload")
        check("firewalld" in sh(pc.box, "nft list tables").stdout, "firewalld lost its table")
        line.reset(E1)
        pc.traffic(1)
        line.no_leak(transport=True)
    # Now somebody flushes everything, while the agent watches.
    p = subprocess.Popen(["docker", "exec", pc.box, CV, "driver", "observe", "-for", "5"], stdout=subprocess.PIPE, text=True)
    first = json.loads(p.stdout.readline())
    check(first["Kind"] == "network-changed", f"first event: {first}")
    time.sleep(0.5)
    sh(pc.box, "nft flush ruleset")
    time.sleep(0.2)
    line.reset(E1)
    pc.traffic(1.5)
    line.no_leak(transport=True)
    ev = [json.loads(x) for x in p.communicate(timeout=20)[0].splitlines()]
    check(any(e.get("Kind") == "guard-tampered" for e in ev), f"nobody noticed: {ev}")
    sh(pc.box, "nft delete table inet other", ok=False)
    return f"0 leaks beside foreign tables{extra}, flushed guard repaired and reported"


def lan_exception(pc, line):
    """One local service is allowed for a few seconds."""
    pc.connect(pc.plan(LAN=[{"Prefix": "10.82.10.254/32", "Protocol": "udp", "Port": 9999, "Seconds": 4}]))
    send = f"exec 3<>/dev/udp/10.82.10.254/$P; echo x >&3"
    line.reset(E1)
    sh(pc.box, "P=9999; " + send)
    r = line.report()
    check(r["ByKind"] == {"ipv4": 1}, f"the allowed packet did not arrive: {r}")
    sh(pc.box, "P=9998; " + send, ok=False)
    time.sleep(4)
    line.reset(E1)
    sh(pc.box, "P=9999; " + send, ok=False)
    line.no_leak()
    pc.connect(pc.plan())
    return "the allowed port worked, its neighbour did not, and it closed by itself without a process running"


def local_filters_only(pc, line):
    """Filters on this computer without a tunnel."""
    pc.remove()
    for ip in ("127.0.0.1", "127.0.77.1"):
        conf = (f"server:\n interface: {ip}\n do-daemonize: no\n username: \"\"\n chroot: \"\"\n pidfile: \"\"\n use-syslog: no\n"
                " module-config: \"iterator\"\n local-zone: \"filtered.test.\" always_nxdomain\n local-zone: \"mine.test.\" redirect\n"
                " local-data: \"mine.test. A 192.0.2.44\"\n")
        sh(pc.box, "cat > /tmp/u.conf; (unbound -c /tmp/u.conf >/dev/null 2>&1 &) ; sleep 0.3", stdin=conf)
        res = pc.connect({"Strict": False, "DNS": [ip], "Bootstrap": [{"Address": "9.9.9.9:853", "Protocol": "tcp"}]})
        st = statuses(res)
        check(st["DNS"][0] == "pass" and st["Block"][0] == "pass" and st["Tunnel"][0] == "unsupported", f"{ip}: {st}")
        got = sh(pc.box, "getent hosts www.mine.test", ok=False).stdout.split()
        check(got[:1] == ["192.0.2.44"], f"{ip}: the system resolver did not ask the local one: {got}")
        check(sh(pc.box, "getent hosts filtered.test", ok=False).returncode != 0, "a blocked name resolved")
        line.reset()
        t = pc.traffic(1.5)
        r = line.report()
        check(t["tcp4"]["answered"] > 0, "local filters must not block the web")
        check("dns" not in r["ByKind"], f"plain DNS left the computer: {r['Samples']}")
        pc.remove()
        sh(pc.box, "pkill unbound; sleep 0.2", ok=False)
    until("the old resolver", lambda: sh(pc.box, "getent hosts www.ok.test", ok=False).stdout.split()[:1] == [WEB4], 10)
    return "127.0.0.1 and 127.0.77.1 both answer for the whole system, 0 plain DNS packets, web stays open"


def tunnel_lost_then_filters(pc, line):
    """The link is deleted, then the person turns the tunnel off."""
    pc.connect(pc.plan())
    sh(pc.box, "ip link del cavevpn0")
    pc.connect({"Strict": False, "DNS": ["127.0.0.1"]}, ok=False)
    left = sh(pc.box, "ip rule | grep -c 17238; ip route show table 17238 | wc -l", ok=False).stdout.split()
    check(left == ["0", "0"], f"old rules still block the network: {left}")
    pc.remove()
    until("the open connection", lambda: pc.seen_as(4) not in (None, EXITS[1]["v4"]), 10)
    return "no rule or route of the lost tunnel is left"


def packets_waiting_for_the_router(pc, line):
    """Packets that passed before the guard, and still wait in the kernel for the
    router's hardware address, must not leave once the guard is on."""
    pc.remove()
    pc.put(pc.plan())
    mac = pc.macs["eth0"]
    mute = ("table netdev quiet { chain in { type filter hook ingress device \"$LAN\" priority 0; "
            f"ether saddr {mac} ether type arp drop; ether saddr {mac} icmpv6 type nd-neighbor-solicit drop; }}; }}")
    sh("cvplt-isp", f". /etc/lab/links; nft \"{mute.replace(chr(34), chr(92) + chr(34))}\"")
    try:
        sh(pc.box, "ip neigh flush dev eth0; ip -6 neigh flush dev eth0")
        pc.traffic(0.4)
        waiting = sh(pc.box, "ip neigh show dev eth0; ip -6 neigh show dev eth0").stdout
        check("INCOMPLETE" in waiting, f"nothing is waiting, so this proves nothing: {waiting}")
        pc.drive("guard")
        line.reset(E1)
    finally:
        sh("cvplt-isp", "nft delete table netdev quiet")
    time.sleep(2.5)
    line.no_leak()
    pc.remove()
    return "0 leaks after the router answered"


def keep_trying(cmd, **how):
    """Test traffic that goes on until `enough` ends it. A fixed time would run
    out before the moment that counts when the computer is busy."""
    at = cmd.index(CV)
    return subprocess.Popen(cmd[:2] + ["-i"] + cmd[2:at] + [CV, "traffic", "-until-closed", "-for", "90s"] + cmd[at + 1:],
                            stdin=subprocess.PIPE, text=True, **how)


def enough(app, more=1.5):
    """What the traffic did, after it had a little more time."""
    time.sleep(more)
    out = app.communicate(timeout=30)[0]
    return json.loads(out) if out else None


def first_answer(driver, ask):
    """Asks for new names until one is answered or the hold is over. How long the
    tunnel takes to stand depends on how busy the computer is."""
    for n in range(1, 100):
        said = ask(n)
        if said.stdout.strip() or driver.poll() is not None:
            return said
        time.sleep(0.1)


def held_until_checked(pc, line):
    """Applications try all the time and get nothing out until the second call."""
    pc.remove()
    pc.put(pc.plan())
    app = keep_trying(as_user(pc, PERSON, CV), stdout=subprocess.PIPE)
    p = subprocess.Popen(["docker", "exec", pc.box, CV, "driver", "held", "-for", "3"], stdout=subprocess.PIPE, text=True)
    server = f"{EXITS[1]['net']}.1"
    until("the hold", lambda: sh(pc.box, "nft list chain inet cavevpn leaving", ok=False).returncode == 0)
    line.reset(E1)
    child = first_answer(p, lambda n: subprocess.run(as_user(pc, RESOLVER, CV, "lookup", "-server", server, f"child{n}.ok.test"), capture_output=True, text=True))
    other = subprocess.run(as_user(pc, PERSON, CV, "lookup", "-server", server, "someapp.ok.test"), capture_output=True, text=True)
    web = subprocess.run(as_user(pc, PERSON, "curl", "-s", "-m", "1", f"http://{WEB4}/"), capture_output=True, text=True)
    res = json.loads(p.communicate(timeout=30)[0])
    check(res["OK"], f"{res}")
    all_pass(res)
    line.no_leak(transport=True)
    tries = enough(app)
    held = Exit.between(res["HeldAt"], res["ReleaseAt"])
    after = Exit.between(res["ReleaseAt"])
    check(held["Applications"] == 0, f"applications got through during the hold: {held}")
    check(held["Own"] > 0, f"the exit saw nothing of the check itself, so the count proves nothing: {held}")
    check(child.stdout.strip() != "", f"the resolver account cannot use the tunnel: {child.stderr}")
    check(other.returncode != 0 and web.returncode != 0, "an application got an answer during the hold")
    check(after["Applications"] > 100, f"applications stay blocked after the hold: {after}")
    check(sum(v["tried"] for v in tries.values()) > 500, f"the applications hardly tried: {tries}")
    return (f"0 application packets at the exit in {(res['ReleaseAt'] - res['HeldAt']) / 1e9:.1f} s of hold, {held['Own']} of the agent and its resolver, "
            f"first application packet {(after['First'] - res['ReleaseAt']) / 1e6:.1f} ms after the second call began")


def held_on_a_running_tunnel(pc, line):
    """Connections that were open before the hold wait as well."""
    pc.connect(pc.plan())
    down = subprocess.Popen(as_user(pc, PERSON, "curl", "-s", "-m", "20", "--limit-rate", "8M", "-o", "/dev/null", "-w", "%{size_download}", f"http://{WEB4}/blob"),
                            stdout=subprocess.PIPE, text=True)
    app = keep_trying(as_user(pc, PERSON, CV, "-quiet"))
    time.sleep(1)
    before = Exit.now()
    res = pc.drive("held", "-for", "2")
    enough(app, 0.5)
    held, after = Exit.between(res["HeldAt"], res["ReleaseAt"]), Exit.between(res["ReleaseAt"])
    earlier = Exit.between(before - 500_000_000, before)
    check(earlier["Applications"] > 50, f"nothing was running before the hold: {earlier}")
    late = (held["Last"] - res["HeldAt"]) / 1e6 if held["Applications"] else 0
    check(held["Applications"] == 0, f"{held['Applications']} packets during the hold, the last after {late:.2f} ms: {held['Samples']}")
    check(after["Applications"] > 20, f"the applications had stopped trying, so the count proves nothing: {after}")
    size = down.communicate(timeout=30)[0]
    check(size == str(64 << 20), f"the download did not go on after the hold: {size}")
    return "0 application packets during the hold, the open download finished afterwards"


def held_packets_queued_earlier(pc, line):
    """Packets WireGuard kept for a silent exit do not leave with the first
    handshake of a held tunnel."""
    pc.remove()
    cut = "table inet cut { chain f { type filter hook forward priority 0; udp dport 51820 drop; }; }"
    sh("cvplt-isp", f"nft '{cut}'")
    try:
        st = statuses(pc.connect(pc.plan()))
        check(st["Tunnel"][0] == "fail", f"the exit was not silent: {st}")
        subprocess.run(as_user(pc, PERSON, CV, "traffic", "-for", "0.5s", "-quiet"), check=True)
        pc.put(pc.plan(Hold=True))
        pc.drive("guard")
        start = Exit.now()
    finally:
        sh("cvplt-isp", "nft delete table inet cut")
    until("a handshake", lambda: sh(pc.box, "wg show cavevpn0 latest-handshakes").stdout.split()[1] != "0", 25)
    time.sleep(1)
    held = Exit.between(start)
    check(held["Applications"] == 0, f"{held['Applications']} old packets left with the handshake: {held['Samples']}")
    pc.remove()
    return "tunnel came up, 0 of the queued application packets left"


def hold_survives_a_crash(pc, line):
    """The agent dies while it checks the tunnel."""
    pc.remove()
    pc.put(pc.plan(Hold=True))
    all_pass(pc.connect())
    start = Exit.now()
    line.reset(E1)
    subprocess.run(as_user(pc, PERSON, CV, "traffic", "-for", "2s", "-quiet"), check=True)
    held = Exit.between(start)
    check(held["Applications"] == 0, f"applications got through without an agent: {held}")
    line.no_leak()
    with pc.agent():  # the next agent finds the hold and keeps it
        subprocess.run(as_user(pc, PERSON, CV, "traffic", "-for", "1s", "-quiet"), check=True)
        held = Exit.between(start)
        check(held["Applications"] == 0, f"the next agent let applications through: {held}")
    pc.connect(pc.plan())
    check(pc.seen_as(4) == EXITS[1]["v4"], "applications stay blocked")
    return "0 application packets at the exit without an agent and with the next one"


def held_local_resolver(pc, line):
    """With filters on this computer, names of applications wait too, although
    the resolver itself may already use the tunnel."""
    pc.remove()
    conf = ("server:\n interface: 127.0.0.1\n do-daemonize: no\n username: \"\"\n chroot: \"\"\n pidfile: \"\"\n use-syslog: no\n"
            " module-config: \"iterator\"\n local-zone: \"test.\" nodefault\nforward-zone:\n name: \".\"\n"
            f" forward-addr: {EXITS[1]['net']}.1\n")
    sh(pc.box, "sysctl -qw net.ipv4.ip_unprivileged_port_start=53; cat > /tmp/h.conf", stdin=conf)
    subprocess.run(["docker", "exec", "-d", "-u", RESOLVER, pc.box, "unbound", "-c", "/tmp/h.conf"], check=True)
    try:
        time.sleep(0.5)
        pc.put(pc.plan(DNS=["127.0.0.1"]))
        p = subprocess.Popen(["docker", "exec", pc.box, CV, "driver", "held", "-for", "3"], stdout=subprocess.PIPE, text=True)
        agent = first_answer(p, lambda n: sh(pc.box, f"{CV} lookup -server 127.0.0.1 agent{n}.ok.test", ok=False))
        direct = subprocess.run(as_user(pc, PERSON, CV, "lookup", "-server", "127.0.0.1", "direct.ok.test"), capture_output=True, text=True)
        system = subprocess.run(as_user(pc, PERSON, CV, "lookup", "waiting.ok.test"), capture_output=True, text=True)
        res = json.loads(p.communicate(timeout=30)[0])
        check(res["OK"], f"{res}")
        all_pass(res)
        held = Exit.between(res["HeldAt"], res["ReleaseAt"])
        check(WEB4 in agent.stdout, f"the agent cannot check the resolver: {agent.stderr}")
        check(direct.returncode != 0 and system.returncode != 0, "an application got a name during the hold")
        check(held["Applications"] == 0, f"names of applications reached the exit: {held}")
        later = subprocess.run(as_user(pc, PERSON, CV, "lookup", "later.ok.test"), capture_output=True, text=True)
        check(later.stdout.strip() != "", f"names do not work after the hold: {later.stderr}")
    finally:
        sh(pc.box, "pkill unbound; sleep 0.2", ok=False)
    pc.remove()
    return "the agent's question got through, those of applications did not, also not through the system resolver"


def hold_needs_the_account(pc, line):
    """Without an account of its own the resolver looks like any other program."""
    pc.remove()
    before = sh(pc.box, f"{CV} state").stdout
    sh(pc.box, "cp /etc/passwd /tmp/passwd; sed -i /^cavevpn-dns:/d /etc/passwd")
    try:
        for plan in (pc.plan(Hold=True), pc.plan(DNS=["127.0.0.1"])):
            r = pc.connect(plan, ok=False)
            check(r.get("Code") == "PROFILE_UNSUPPORTED" and r["Params"]["missing"] == ["cavevpn-dns-account"], f"{r}")
        caps = {i["name"]: i for i in pc.drive("caps")["Caps"]["items"]}
        check(not caps["hold-until-verified"]["supported"], f"{caps['hold-until-verified']}")
        after = sh(pc.box, f"{CV} state").stdout
        check(after == before, f"a refused plan changed something: {difference(before, after)}")
    finally:
        sh(pc.box, "cat /tmp/passwd > /etc/passwd")
    caps = {i["name"]: i for i in pc.drive("caps")["Caps"]["items"]}
    check(caps["hold-until-verified"]["supported"], f"{caps['hold-until-verified']}")
    return "refused before any change, capability names the missing account"


def switch_exit(pc, line):
    """Change the exit under running traffic. The driver is a new process, which
    knows nothing about the exit before, so it first sets the guard that the
    running service has."""
    pc.connect(pc.plan(1))
    pc.put(pc.plan(1), "before.json")
    pc.put(pc.plan(2))
    line.reset(E1, E2)
    f = subprocess.Popen(["docker", "exec", pc.box, CV, "flow", "-for", "3s"], stdout=subprocess.PIPE, text=True)
    time.sleep(1)
    t = subprocess.Popen(["docker", "exec", pc.box, CV, "traffic", "-for", "2s", "-quiet"])
    res = pc.drive("connect", "-after", "/etc/cvlab/before.json")
    all_pass(res)
    out = json.loads(f.communicate(timeout=20)[0])
    t.wait(20)
    r = line.no_leak(transport=True)
    v4 = out[f"{WEB4}:443"]
    check(v4["seen_as"].split() == ["203.0.113.1", "203.0.113.2"], f"{out}")
    line.reset(E2)
    pc.traffic(1)
    line.no_leak(transport=True)
    gaps = [v["worst_gap_ms"] for v in out.values()]
    return f"longest gap {max(gaps):.0f} ms, 0 leaks in {r['Frames']} frames, old exit closed afterwards"


def exits_on_the_link(pc):
    """The numbers of the exits that the kernel has for our link."""
    of = {sh(f"cvplt-exit{n}", "cat /tmp/pub").stdout.strip(): n for n in EXITS}
    return sorted(of.get(k, 0) for k in sh(pc.box, "wg show cavevpn0 peers").stdout.split())


def tunnel_changed(pc, line):
    """Another program puts an earlier exit on our link, or the key for it. The
    handshake of that exit can be fresh, so only the keys tell."""
    first, second = pc.plan(1), pc.plan(2)
    pc.connect(first)
    other = f"wg set cavevpn0 peer {first['PublicKey']} endpoint {first['Endpoint']} allowed-ips"
    for name, change in {
        "beside it": f"{other} 10.82.99.0/24",
        "in its place": f"wg set cavevpn0 peer {second['PublicKey']} remove && {other} 0.0.0.0/0,::/0",
        "the key": f"cat /var/lib/cvlab/client{KEYS[1]}.key | wg set cavevpn0 private-key /dev/stdin",
        "the address": f"wg set cavevpn0 peer {second['PublicKey']} endpoint {first['Endpoint']}",
        "what it may carry": f"wg set cavevpn0 peer {second['PublicKey']} allowed-ips 10.82.99.0/24",
    }.items():
        all_pass(pc.connect(second))
        line.reset(E2)
        sh(pc.box, change)
        pc.traffic(1)
        line.no_leak()  # the guard lets the tunnel go to the exit of the plan only
        if name not in ("the address", "what it may carry"):
            st = statuses(pc.drive("verify"))
            check(st["Tunnel"] == ("fail", "TUNNEL_CHANGED"), f"{name}: {st}")
        all_pass(pc.connect())
        check(exits_on_the_link(pc) == [2] and pc.seen_as() == EXITS[2]["v4"], f"{name}: not repaired, the link has {exits_on_the_link(pc)}")
    return "three changes of the keys noticed, all five repaired by the next attempt, 0 leaks"


def network_manager_starts_again(pc, line):
    """NetworkManager ends after a change of the exit and starts again. What it
    keeps has to be the exit in use, or it brings the first one back."""
    if sh(pc.box, "systemctl is-active NetworkManager", ok=False).returncode:
        return "there is no NetworkManager here"
    for strict in False, True:
        for name, order in {
            "restart": "systemctl restart NetworkManager",
            "crash": "systemctl kill -s KILL NetworkManager; sleep 1; systemctl start NetworkManager",
            "reapply": "nmcli device reapply cavevpn0",
            "up": "nmcli connection up uuid $(nmcli -g GENERAL.CON-UUID device show cavevpn0)",
        }.items():
            pc.connect(pc.plan(1, Strict=strict))
            all_pass(pc.connect(pc.plan(2, Strict=strict)))  # both have the same MTU, or the link is made anew
            sh(pc.box, order)
            until("NetworkManager", lambda: sh(pc.box, "nmcli -t -f RUNNING general", ok=False).stdout.strip() == "running")
            time.sleep(5)  # it looks at every link first
            when = f"{name}, {'strict' if strict else 'manual'}"
            check(exits_on_the_link(pc) == [2], f"{when}: the link has {exits_on_the_link(pc)}")
            all_pass(pc.drive("verify"))
            check(pc.seen_as() == EXITS[2]["v4"], f"{when}: seen as {pc.seen_as()}")
            pc.remove()
    return "after a restart, a crash, a reapply and an activation by hand the link has the chosen exit and no other"


def distant_exit(pc, line):
    """The exit is 40 ms away, as on a real line. Every connection and every
    change needs one handshake. A second one while the first is under way makes
    the answer to the first useless, and WireGuard asks again only after 5 s."""
    pc.remove()
    pc.put(pc.plan(1), "a.json")
    pc.put(pc.plan(2), "b.json")
    card = sh("cvplt-isp", "ip -o -4 addr | awk '/10.82.20.254/{print $2}'").stdout.strip()
    sh("cvplt-isp", f"tc qdisc add dev {card} root netem delay 40ms")
    try:
        subprocess.run(["docker", "exec", "-d", "cvplt-isp", "tcpdump", "--immediate-mode", "-i", card, "-U", "-w", "/tmp/distant", "udp port 51820"], check=True)
        until("the capture", lambda: sh("cvplt-isp", "test -s /tmp/distant", ok=False).returncode == 0)
        r = sh(pc.box, f"{CV} bench -n 10 -plan /etc/cvlab/a.json -switch-to /etc/cvlab/b.json", ok=False, timeout=200)
        sh("cvplt-isp", "sleep 0.3; pkill tcpdump; sleep 0.2")
        # The exits still look for computers of earlier scenarios. Those do not count.
        asked = int(sh("cvplt-isp", "tcpdump -r /tmp/distant -nn 'src net 10.82.10 and udp[8:4] = 0x01000000' 2>/dev/null | wc -l").stdout)
    finally:
        sh("cvplt-isp", f"tc qdisc del dev {card} root; pkill tcpdump; rm -f /tmp/distant", ok=False)
    check(r.returncode == 0, f"a connection failed after {asked} handshakes: {r.stderr[-700:]}")
    ms = json.loads(r.stdout)
    first, change = max(ms["until_verified"]), max(ms["switch_until_verified"])
    check(asked == 20, f"{asked} handshakes for 10 connections and 10 changes, the slowest took {first:.0f} and {change:.0f} ms")
    return f"10 connections and 10 changes with one handshake each, the slowest took {first:.0f} and {change:.0f} ms"


def smaller_mtu(pc, line):
    """The network card gets a smaller MTU while connected."""
    pc.connect(pc.plan())
    big = f"curl -s -m 10 -o /dev/null -w '%{{size_download}}' http://{WEB4}/blob"
    check(sh(pc.box, big).stdout == str(64 << 20), "large download failed")
    sh(pc.box, "ip link set eth0 mtu 1400")
    try:
        res = pc.connect()
        all_pass(res)
        mtu = sh(pc.box, "cat /sys/class/net/cavevpn0/mtu").stdout.strip()
        check(mtu == "1320", f"tunnel MTU is {mtu}")
        line.reset(E1)
        check(sh(pc.box, big).stdout == str(64 << 20), "large download failed after the change")
        line.no_leak(transport=True)
    finally:
        sh(pc.box, "ip link set eth0 mtu 1500")
    return "tunnel follows to 1320 bytes, 64 MiB download complete, 0 leaks"


PRIVATE = "private"


def serving(box, *cmd):
    """Starts a program that listens on every address and waits until it does."""
    p = subprocess.Popen(["docker", "exec", *cmd, CV, "serve", "-text", PRIVATE], stdout=subprocess.PIPE, text=True)
    check(p.stdout.readline().strip() == "listening", f"the test server did not start in {box}")
    return p


def reached(box, clear=True):
    who = sh(box, "cat /tmp/reached" + ("; truncate -c -s 0 /tmp/reached" if clear else "")).stdout.split("\n")
    return [w for w in who if w]


def from_exit(*targets, n=1):
    return json.loads(sh(f"cvplt-exit{n}", f"{CV} reach {' '.join(targets)}").stdout)


def only_answers_off(pc):
    """Takes away the one rule that is tested and leaves the rest of the guard."""
    sh(pc.box, "nft flush chain inet cavevpn answering")


def own_firewall(pc, open_):
    """firewalld would hide what the guard does, so it lets everything through
    while this is tested. A person may have set it up like that."""
    if sh(pc.box, "systemctl is-active -q firewalld", ok=False).returncode == 0:
        sh(pc.box, "firewall-cmd --get-default-zone > /tmp/zone; firewall-cmd -q --set-default-zone=trusted" if open_
           else "firewall-cmd -q --set-default-zone=$(cat /tmp/zone)")


def exit_starts_a_connection(pc, line):
    """The exit looks for programs that listen on every address of the computer."""
    here = ["10.82.201.2:8000", "[fd82:0:201::2]:8000", "10.82.201.2", "fd82:0:201::2"]
    server = serving(pc.box, "-u", PERSON, pc.box)
    own_firewall(pc, True)
    try:
        for mode in ({"Strict": True}, {"Strict": False}, {"Strict": False, "Hold": True}, {"Strict": False, "DNS": []}):
            pc.connect(pc.plan(**mode))
            reached(pc.box)
            got = from_exit(*here)
            check(not any(got.values()), f"{mode}: the exit reached {got}")
            check(not reached(pc.box), f"{mode}: packets of the exit reached the program")
            drops = int(sh(pc.box, "nft list counter inet cavevpn arrival_drops").stdout.split("packets ")[1].split()[0])
            check(drops >= len(got), f"{mode}: only {drops} packets were refused, so the exit hardly tried")
            if mode.get("Hold"):
                continue
            t = pc.traffic(1)
            for kind in ("tcp4", "tcp6", "udp4", "udp6", "ping4", "ping6"):
                check(t[kind]["answered"] > 0, f"{mode}: no answers to {kind}: {t}")
        # The same guard without that one rule. If nothing got through here, the
        # checks above would prove nothing.
        pc.connect(pc.plan())
        only_answers_off(pc)
        got = from_exit(*here)
        check(all(got.values()) and got["tcp 10.82.201.2:8000"] == PRIVATE, f"without the rule: {got}")
        kinds = {w.split()[0] for w in reached(pc.box)}
        check(kinds == {"tcp", "udp"}, f"without the rule the program saw {kinds}")
        check(all_pass(pc.connect()) and not any(from_exit(*here).values()), "still open after the guard was set again")
        # A plan that needs no guard: the tunnel must not outlive it.
        pc.put({"Strict": False})
        pc.drive("guard")
        left = sh(pc.box, "ip link | grep -c cavevpn0; nft list tables | grep -c 'inet cavevpn$'", ok=False).stdout.split()
        check(left == ["0", "0"], f"tunnel and guard that are left without a plan: {left}")
    finally:
        own_firewall(pc, False)
        sh(pc.box, "pkill -f '[c]vlab serve'; rm -f /tmp/reached", ok=False)
        server.wait(10)
    return f"refused with every kind of profile, TCP, UDP and ping over both families; without the rule {len(got)} of {len(got)} got through"


# What a container engine sets up: a bridge, a namespace per container, address
# translation and a firewall that forwards only for its own bridges. The names say
# nothing on purpose.
CONTAINERS = """
set -e
net() { # bridge, IPv4 and IPv6 network
  ip link add $1 type bridge; ip addr add $2.1/24 dev $1; ip -6 addr add $3::1/64 dev $1 nodad; ip link set $1 up
  nft -f - <<NFT
table inet cvboxes {
  chain pre { type nat hook prerouting priority dstnat; }
  chain post { type nat hook postrouting priority srcnat;
    ip saddr $2.0/24 oifname != "$1" masquerade
    ip6 saddr $3::/64 oifname != "$1" masquerade
  }
  chain through { type filter hook forward priority filter; policy drop;
    oifname "$1" ct state established,related accept
    oifname "$1" ct status dnat accept
    iifname "$1" accept
  }
}
NFT
}
box() { # name, bridge, IPv4 network, IPv6 network, last number
  ip netns add $1; ip link add v$1 type veth peer name eth0 netns $1
  [ $2 = - ] || ip link set v$1 master $2; ip link set v$1 up
  ip netns exec $1 sh -c "sysctl -qw net.ipv4.ping_group_range='0 65535'; ip link set lo up; ip link set eth0 up
    ip addr add $3.$5/24 dev eth0; ip -6 addr add $4::$5/64 dev eth0 nodad; ip route add default via $3.1; ip -6 route add default via $4::1"
}
gone() { # everything named here
  # The card goes first. Together with its namespace it would go later, when the next
  # test may already want one with the same name.
  for b in $*; do ip link del v$b 2>/dev/null || true; ip netns del $b 2>/dev/null || ip link del $b 2>/dev/null || true; done
}
[ -e /tmp/forwarding ] || sysctl -n net.ipv4.ip_forward net.ipv6.conf.all.forwarding > /tmp/forwarding
sysctl -qw net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1
"""


OWN_RESOLVER = """server:
 interface: 172.30.7.2
 access-control: 172.30.7.0/24 allow
 username: ""
 chroot: ""
 pidfile: ""
 use-syslog: no
 logfile: /dev/null
 module-config: "iterator"
 local-zone: "test." static
"""


class Boxes:
    """Containers on the computer under test."""

    def __init__(self, pc):
        self.pc, self.servers = pc, []

    def __enter__(self):
        own_firewall(self.pc, True)
        try:
            self.run("net office7 172.30.7 fd82:0:30; box web office7 172.30.7 fd82:0:30 2; box job office7 172.30.7 fd82:0:30 3\n"
                     "nft add rule inet cvboxes pre meta l4proto { tcp, udp } th dport 8080 fib daddr type local dnat ip to 172.30.7.2:8000\n"
                     "nft add rule inet cvboxes pre meta l4proto { tcp, udp } th dport 8080 fib daddr type local dnat ip6 to '[fd82:0:30::2]:8000'")
            self.serve("web")
            self.inside("web", "sh -c 'cat > /tmp/web.conf; unbound -c /tmp/web.conf'", ok=True, stdin=OWN_RESOLVER)
        except BaseException:
            self.__exit__()
            raise
        return self

    def run(self, text):
        sh(self.pc.box, "bash", stdin=CONTAINERS + text)

    def serve(self, name):
        self.servers.append(serving(name, self.pc.box, "ip", "netns", "exec", name))

    def inside(self, name, cmd, ok=False, **more):
        return sh(self.pc.box, f"ip netns exec {name} {cmd}", ok=ok, **more).stdout.strip()

    def seen_as(self, name, family=4, wait=3):
        return self.inside(name, f"curl -s -{family} -m {wait} http://{WEB4 if family == 4 else f'[{WEB6}]'}/")

    def private(self, *targets, by="ip netns exec job"):
        """Which of these programs answer, over TCP and UDP."""
        got = json.loads(sh(self.pc.box, f"{by} {CV} reach {' '.join(targets)}").stdout)
        return [t for t in targets if got[f"tcp {t}"] == PRIVATE and got[f"udp {t}"]]

    def __exit__(self, *_):
        sh(self.pc.box, "pkill -f '[c]vlab serve'; pkill -f '[c]vlab traffic'; pkill -f '[t]mp/web.conf'; rm -f /tmp/reached", ok=False)
        self.run("gone web job late lone vlone docker0 office7 office8 office9; nft delete table inet cvboxes || true\n"
                 "sysctl -qw net.ipv4.ip_forward=$(sed -n 1p /tmp/forwarding) net.ipv6.conf.all.forwarding=$(sed -n 2p /tmp/forwarding); rm -f /tmp/forwarding")
        own_firewall(self.pc, False)
        for s in self.servers:
            s.wait(10)


# Sends a packet about every millisecond to an address that the bridge does not
# know, so it goes out of every card. After a moment a real one joins. Prints how
# many were sent, and how many of them since then.
CARD_JOINS = """
mkfifo /tmp/tick; exec 4<>/tmp/tick 3<>/dev/udp/172.30.7.250/9; rm /tmp/tick; n=0; joined=0; end=$((SECONDS + 3))
while [ $SECONDS -lt $end ]; do
  echo x >&3; n=$((n + 1)); read -rt 0.001 -u 4
  if [ $n = 200 ]; then ip link set eth1 up master office7; joined=$n; start=${EPOCHREALTIME/./}; fi
  [ $joined = 0 ] || [ $((${EPOCHREALTIME/./} - start)) -lt 1500000 ] || break
done 2>/dev/null
echo $n $((n - joined))
"""

OF_BOXES = ["172.30.7.2:8000", "[fd82:0:30::2]:8000"]


def inside_routes(pc):
    """The networks that are reached without the tunnel, with their links."""
    out = sh(pc.box, "ip route show table 17238; ip -6 route show table 17238").stdout
    return {l.split()[0]: l.split("dev ")[1].split()[0] for l in out.splitlines() if "metric 20 " in l + " "}


def containers(pc, line):
    """Containers go out through the tunnel, and the computer reaches them. No
    exception is needed, because this traffic never leaves the computer."""
    pc.remove()
    with Boxes(pc) as boxes:
        direct = boxes.seen_as("job")
        check(direct and direct != EXITS[1]["v4"] and len(boxes.private(*OF_BOXES, by="")) == 2, f"the containers do not work without a VPN either: {direct!r}")
        boxes.servers.append(serving(pc.box, pc.box))
        own = [f"{a}:8000" for a in ("172.30.7.1", "[fd82:0:30::1]")]
        published = ["172.30.7.1:8080", "[fd82:0:30::1]:8080", sh(pc.box, "ip -4 -o addr show eth0").stdout.split()[3].split("/")[0] + ":8080"]
        until("the published ports without a VPN, which need the kernel module br_netfilter", lambda: boxes.private(*published) == published, 5)
        for mode in ({"Strict": True}, {"Strict": False}):
            all_pass(pc.connect(pc.plan(**mode)))
            line.reset(E1)
            for f in (4, 6):
                check(boxes.seen_as("job", f) == EXITS[1][f"v{f}"], f"{mode}: a container is seen as {boxes.seen_as('job', f)!r} over IPv{f}")
            size = boxes.inside("job", f"curl -s -m 20 -o /dev/null -w '%{{size_download}}' http://{WEB4}/blob")
            check(size == str(64 << 20), f"{mode}: a container got {size} bytes")
            # The container still asks the router, as it was told when it started. Only
            # the resolver of the exit knows this name.
            for ask in ("@10.82.10.254", "+tcp @10.82.10.254", f"@{WEB6}", f"@{EXITS[1]['net']}.1"):
                name = boxes.inside("job", f"dig +short +time=2 +tries=1 {ask} exit1.test")
                check(name == "203.0.113.1", f"{mode}: a container that asks {ask} gets {name!r}")
            check("NXDOMAIN" in boxes.inside("job", "dig +time=2 +tries=1 @172.30.7.2 exit1.test"), f"{mode}: a resolver in another container was not left alone")
            got = boxes.private(*OF_BOXES, by="")
            check(got == OF_BOXES, f"{mode}: the computer reaches only {got} of its containers")
            got = boxes.private(*OF_BOXES, *own, *published)
            check(got == OF_BOXES + own + published, f"{mode}: a container reaches only {got}")
            boxes.inside("job", f"{CV} traffic -for 1.5s -router 172.30.7.1")
            r = line.no_leak(transport=True)
            check(not any(from_exit(*OF_BOXES).values()), f"{mode}: the exit reaches a container")
        pc.remove()
        check(not inside_routes(pc) and boxes.seen_as("job") == direct, "something is left after the VPN was turned off")
    return f"IPv4, IPv6, names, a download, published ports and the computer itself, strict and manual; 0 leaks in {r['Frames']} frames"


def containers_wait(pc, line):
    """During the check of a new tunnel, containers wait like every program."""
    pc.remove()
    with Boxes(pc) as boxes:
        pc.put(pc.plan())
        app = keep_trying(["docker", "exec", pc.box, "ip", "netns", "exec", "job", CV, "-router", "172.30.7.1"], stdout=subprocess.PIPE)
        time.sleep(0.5)
        p = subprocess.Popen(["docker", "exec", pc.box, CV, "driver", "held", "-for", "3"], stdout=subprocess.PIPE, text=True)
        until("the hold", lambda: sh(pc.box, "nft list chain inet cavevpn leaving", ok=False).returncode == 0)
        line.reset(E1)
        own = boxes.private(*OF_BOXES, by="")
        res = json.loads(p.communicate(timeout=30)[0])
        check(res["OK"], f"{res}")
        line.no_leak()
        tries = enough(app)
        line.no_leak(transport=True)
        held, after = Exit.between(res["HeldAt"], res["ReleaseAt"]), Exit.between(res["ReleaseAt"])
        check(held["Applications"] == 0, f"a container got through during the check: {held}")
        check(after["Applications"] > 50 and sum(v["tried"] for v in tries.values()) > 200, f"the container hardly tried: {after} {tries}")
        check(own == OF_BOXES, f"the computer lost its own containers during the check: {own}")
    return f"0 packets of a container at the exit in {(res['ReleaseAt'] - res['HeldAt']) / 1e9:.1f} s, {after['Applications']} afterwards"


def containers_come_and_go(pc, line):
    """Networks appear, disappear and get a real card while the tunnel is up."""
    with Boxes(pc) as boxes, pc.agent(pc.plan()):
        want = {"172.30.7.0/24": "office7", "fd82:0:30::/64": "office7"}
        check(inside_routes(pc) == want, f"routes at first: {inside_routes(pc)}")
        boxes.run("net office8 172.30.8 fd82:0:31; box late office8 172.30.8 fd82:0:31 2")
        t = time.monotonic()
        until("the new container", lambda: boxes.seen_as("late", wait=1) == EXITS[1]["v4"], 10)
        came = time.monotonic() - t
        check(boxes.seen_as("late", 6) == EXITS[1]["v6"], "the new container has no IPv6")
        # A pair of cards without any bridge.
        boxes.run("box lone - 172.30.9 fd82:0:32 2; ip addr add 172.30.9.1/24 dev vlone; ip -6 addr add fd82:0:32::1/64 dev vlone nodad\n"
                  "nft add rule inet cvboxes post iifname vlone masquerade; nft add rule inet cvboxes through iifname vlone accept\n"
                  "nft add rule inet cvboxes through oifname vlone ct state established accept")
        until("the container without a bridge", lambda: boxes.seen_as("lone", wait=1) == EXITS[1]["v4"], 10)
        boxes.run("gone late office8 lone")
        until("the routes to go away", lambda: inside_routes(pc) == want, 5)

        # The second card joins the bridge. Everything sent there would now reach
        # the network behind it, so nothing may be sent any more. Flooded packets
        # show how long that takes.
        mac = "02:82:07:00:00:01"
        sh(pc.box, f"ip link set office7 address {mac}; ip neigh replace 172.30.7.250 lladdr ff:ff:ff:ff:ff:ff dev office7")
        until("the routes again", lambda: inside_routes(pc) == want, 5)
        try:
            sh(pc.box, "nmcli device set eth1 managed no; true", ok=False)
            line.reset(E1, mac=mac)
            sent, late = (int(x) for x in sh(pc.box, CARD_JOINS, timeout=30).stdout.split())
            check(sent - late > 100 and late > 300, f"hardly any packet was sent: {sent} {late}")
            past = line.report()["Leaks"]
            check(past < late / 10, f"{past} of {late} packets went to the real network")
            check(inside_routes(pc) == {}, f"a bridge with a real card still has routes: {inside_routes(pc)}")
            check("cavevpn: inside" not in sh(pc.box, "nft list chain inet cavevpn leaving").stdout, "the guard still lets everything out there")
            line.reset(E1, mac=mac)
            sh(pc.box, "for i in $(seq 200); do echo x > /dev/udp/172.30.7.250/9; done 2>/dev/null; true")
            line.no_leak()
        finally:
            sh(pc.box, "ip link set eth1 nomaster; ip link set eth1 down; ip neigh del 172.30.7.250 dev office7", ok=False)
        until("the routes after the card left", lambda: inside_routes(pc) == want, 5)
        check(boxes.seen_as("job") == EXITS[1]["v4"] and boxes.private(*OF_BOXES, by="") == OF_BOXES, "the containers do not work again")
    return f"a new network works after {came:.1f} s, one that is gone leaves nothing; when a real card joined, {past} of the {late} packets sent there in 1.5 s got out"


def containers_beside_real_networks(pc, line):
    """What a hostile network or a careless choice of addresses must not gain."""
    try:
        with Boxes(pc) as boxes, pc.agent(pc.plan()):
            want = {"172.30.7.0/24": "office7", "fd82:0:30::/64": "office7"}
            # The DHCP server claims the addresses of the containers for itself.
            sh("cvplt-isp", "/opt/images/dhcp.sh hostile")
            line.reset(E1)
            renew(pc)
            until("the hostile route", lambda: "172.30.7.0/25" in sh(pc.box, "ip route").stdout, 30)
            until("the tunnel", lambda: boxes.seen_as("job", wait=1) == EXITS[1]["v4"], 15)
            check(boxes.private(*OF_BOXES, by="") == OF_BOXES, "the computer lost its containers")
            boxes.inside("job", f"{CV} traffic -for 1.5s -router 172.30.7.1")
            pc.traffic(1)
            r = line.no_leak(transport=True)
            check(inside_routes(pc) == want, f"routes beside a hostile network: {inside_routes(pc)}")

            # A bridge with a real card in it is a real network, whatever its name.
            sh(pc.box, "nmcli device set eth1 managed no; true", ok=False)
            boxes.run("ip link add docker0 type bridge; ip link set eth1 master docker0; ip addr add 172.17.0.1/16 dev docker0; ip link set docker0 up")
            time.sleep(0.5)
            check(inside_routes(pc) == want, f"a real network counts as one of containers: {inside_routes(pc)}")
            boxes.run("ip link set eth1 nomaster; gone docker0")

            # Networks of containers with the addresses of something else.
            card = sh(pc.box, "ip -4 -o addr show eth0").stdout.split()[3]
            for what, address in (("the resolver of the exit", f"{EXITS[1]['net']}.77/24"), ("the exit", "203.0.113.77/24"),
                                  ("the local network", "10.82.10.130/25")):
                boxes.run(f"ip link add office8 type bridge; ip link set office8 up; ip addr add {address} dev office8")
                time.sleep(0.5)
                check(inside_routes(pc) == want, f"{what} is covered by containers: {inside_routes(pc)} beside {card}")
                if what != "the exit":  # there the tunnel itself loses its way, with or without us
                    check(pc.seen_as(4) == EXITS[1]["v4"], f"the tunnel does not work beside a network with the addresses of {what}")
                    name = sh(pc.box, "getent hosts exit1.test", ok=False).stdout.split()
                    check(name[:1] == ["203.0.113.1"], f"{what}: names do not reach the exit: {name}")
                boxes.run("gone office8")

            # A container that leads on, for example another VPN in a container.
            sh(pc.box, "ip route add 192.0.2.0/24 via 172.30.7.2")
            until("the bridge to count as a way out", lambda: inside_routes(pc) == {}, 5)
            sh(pc.box, "ip route del 192.0.2.0/24 via 172.30.7.2")
            until("the routes again", lambda: inside_routes(pc) == want, 5)
    finally:
        sh("cvplt-isp", "/opt/images/dhcp.sh normal")
        sh(pc.box, "ip link set eth1 nomaster; ip link set eth1 down", ok=False)
        renew(pc)
    return f"a route from DHCP for the containers changes nothing, 0 leaks in {r['Frames']} frames; no route for a bridge with a real card, or for the addresses of the exit, its resolver or the local network"


GUEST = """
set -e
ip netns add guest
ip link add cvguest type veth peer name eth0 netns guest
ip addr add 172.31.5.1/24 dev cvguest
ip -6 addr add fd82:0:31::1/64 dev cvguest nodad
ip link set cvguest up
ip netns exec guest sh -c 'sysctl -qw net.ipv4.ping_group_range="0 65535"; ip link set lo up; ip link set eth0 up; ip addr add 172.31.5.2/24 dev eth0;
  ip -6 addr add fd82:0:31::2/64 dev eth0 nodad; ip route add default via 172.31.5.1; ip -6 route add default via fd82:0:31::1'
sysctl -qw net.ipv4.ip_forward=1 net.ipv6.conf.all.forwarding=1
nft -f - <<NFT
table inet cvguest {
  chain pre {
    type nat hook prerouting priority dstnat;
    meta l4proto { tcp, udp } th dport 8080 dnat ip to 172.31.5.2:8000
    meta l4proto { tcp, udp } th dport 8080 dnat ip6 to [fd82:0:31::2]:8000
  }
  chain post {
    type nat hook postrouting priority srcnat;
    iifname "cvguest" masquerade
    iifname "cavevpn0" oifname "eth0" masquerade
  }
}
NFT
"""


def exit_reaches_through(pc, line):
    """The computer also forwards: to a container with a published port, and to a
    device on the local network that has an exception. Without one nothing leaves
    towards it, and the exit could not get an answer anyway."""
    published = ["10.82.201.2:8080", "[fd82:0:201::2]:8080"]
    direct = ["172.31.5.2:8000", "[fd82:0:31::2]:8000", "172.31.5.2", "fd82:0:31::2"]
    neighbour = "10.82.10.254:8000"
    e = EXITS[1]
    sh(pc.box, "sysctl -n net.ipv4.ip_forward net.ipv6.conf.all.forwarding > /tmp/forwarding")
    servers = []
    own_firewall(pc, True)
    try:
        sh(pc.box, "bash", stdin=GUEST)
        pc.connect(pc.plan(LAN=[{"Prefix": "10.82.10.254/32", "Protocol": "tcp", "Port": 8000}]))
        # A dishonest exit simply sends these addresses into the tunnel.
        sh("cvplt-exit1", f"wg set wg0 peer {pc.pub[1]} allowed-ips {e['net']}.2/32,{e['net6']}:2/128,172.31.5.0/24,fd82:0:31::/64,10.82.10.254/32 && "
           "ip route add 172.31.5.0/24 dev wg0 && ip -6 route add fd82:0:31::/64 dev wg0 && ip route add 10.82.10.254/32 dev wg0")
        servers = [subprocess.Popen(["docker", "exec", pc.box, "ip", "netns", "exec", "guest", CV, "serve", "-text", PRIVATE], stdout=subprocess.PIPE, text=True),
                   serving("cvplt-isp", "cvplt-isp")]
        check(servers[0].stdout.readline().strip() == "listening", "the container does not listen")

        def look():
            reached(pc.box), reached("cvplt-isp")
            got = from_exit(*published, *direct, neighbour)
            return got, reached(pc.box), reached("cvplt-isp")

        got, guest, beside = look()
        check(not any(got.values()) and not guest and not beside, f"the exit got through: {got} {guest} {beside}")
        # What the container starts itself works, in both families.
        for family, host in ((4, WEB4), (6, f"[{WEB6}]")):
            seen = sh(pc.box, f"ip netns exec guest curl -s -{family} -m 5 http://{host}/").stdout
            check(seen == EXITS[1][f"v{family}"], f"the container is seen as {seen!r} over IPv{family}")
        size = sh(pc.box, f"ip netns exec guest curl -s -m 20 -o /dev/null -w '%{{size_download}}' http://{WEB4}/blob").stdout
        check(size == str(64 << 20), f"the container got {size} bytes")
        t = json.loads(sh(pc.box, f"ip netns exec guest {CV} reach {WEB4}:443 [{WEB6}]:443 {WEB4} {WEB6}").stdout)
        check(t[f"udp {WEB4}:443"] and t[f"udp [{WEB6}]:443"] and t[f"ping {WEB4}"] and t[f"ping {WEB6}"], f"no answers for the container: {t}")

        only_answers_off(pc)
        got, guest, beside = look()
        want = {k: v for k, v in got.items() if k != f"udp {neighbour}"}  # the exception is for TCP
        check(all(want.values()) and guest and beside, f"without the rule: {got} {guest} {beside}")
    finally:
        sh("cvplt-exit1", "ip route del 172.31.5.0/24 dev wg0; ip -6 route del fd82:0:31::/64 dev wg0; ip route del 10.82.10.254/32 dev wg0", ok=False)
        pc.enroll(1)
        sh("cvplt-isp", "pkill -f '[c]vlab serve'; rm -f /tmp/reached", ok=False)
        sh(pc.box, "pkill -f '[c]vlab serve'; rm -f /tmp/reached; nft delete table inet cvguest; ip link del cvguest; ip netns del guest; "
           "sysctl -qw net.ipv4.ip_forward=$(sed -n 1p /tmp/forwarding) net.ipv6.conf.all.forwarding=$(sed -n 2p /tmp/forwarding)", ok=False)
        own_firewall(pc, False)
        for s in servers:
            s.wait(10)
    pc.wait_online()
    return f"published port, direct address and a neighbour with an exception: refused; without the rule {len(want)} of {len(want)} got through; the container's own connections work"


def smaller_path_behind_exit(pc, line):
    """Somewhere behind the exit only smaller packets fit. The computer learns it
    from an error message that arrives through the tunnel."""
    size = 8 << 20
    up = f"head -c {size} /dev/zero | curl -s -m %d --data-binary @- http://%s/sink"
    route = ("ip route replace 198.51.100.0/24 via 10.82.20.10 {0}; ip -6 route replace 2001:db8:100::/64 via fd82:0:20::10 {0}")
    pc.connect(pc.plan())
    sh("cvplt-exit1", route.format("mtu 1300"))
    try:
        # Without these messages an upload hangs, so the test can fail.
        sh(pc.box, "nft -f -", stdin="table inet cvicmp { chain in { type filter hook prerouting priority -140; "
           "icmp type destination-unreachable drop; icmpv6 type packet-too-big drop; }; }")
        for host in (WEB4, f"[{WEB6}]"):
            r = sh(pc.box, up % (3, host), ok=False)
            check(r.stdout != str(size), f"{host}: the path is not smaller")
        sh(pc.box, "nft delete table inet cvicmp; ip route flush cache; ip -6 route flush cache")
        for host in (WEB4, f"[{WEB6}]"):
            r = sh(pc.box, up % (15, host), ok=False)
            check(r.stdout == str(size), f"{host}: {r.stdout or 0} of {size} bytes arrived")
        known = sh(pc.box, f"ip route get {WEB4}; ip -6 route get {WEB6}").stdout
        check(known.count("mtu 1300") == 2, f"the computer did not learn the size: {known}")
    finally:
        sh(pc.box, "nft delete table inet cvicmp 2>/dev/null; ip route flush cache; ip -6 route flush cache", ok=False)
        sh("cvplt-exit1", route.format(""))
    return "learned 1300 bytes over both families, uploads complete; without the messages they hang"


def strict_reverse_path(pc, line):
    """The computer checks reverse paths strictly."""
    pc.remove()
    was = sh(pc.box, "cat /proc/sys/net/ipv4/conf/all/src_valid_mark").stdout
    sh(pc.box, "sysctl -qw net.ipv4.conf.all.rp_filter=1 net.ipv4.conf.eth0.rp_filter=1")
    try:
        all_pass(pc.connect(pc.plan()))
        check(pc.seen_as(4) == EXITS[1]["v4"], "no traffic")
        pc.drive("restore")
        check(sh(pc.box, "cat /proc/sys/net/ipv4/conf/all/src_valid_mark").stdout == was, "the kernel setting was not restored")
    finally:
        sh(pc.box, "sysctl -qw net.ipv4.conf.all.rp_filter=2 net.ipv4.conf.eth0.rp_filter=2")
    return "works and puts the setting back"


def overlapping_network(pc, line):
    """The tunnel uses the subnet of the local network."""
    before = sh(pc.box, f"{CV} state").stdout
    r = pc.connect(pc.plan(Addresses=["10.82.10.200/24"], AllowedIPs=["0.0.0.0/0"], DNS=["10.82.201.1"]), ok=False)
    check(r.get("Code") == "CONFLICT", f"{r}")
    after = sh(pc.box, f"{CV} state").stdout
    check(after == before, f"a refused plan changed something: {difference(before, after)}")
    return "refused before any change"


def remove_everything(pc, line):
    """Complete removal leaves the computer as it was."""
    pc.remove()
    until("a quiet system", lambda: sh(pc.box, "sleep 0.5; true").returncode == 0)
    before = sh(pc.box, f"{CV} state").stdout
    pc.connect(pc.plan())
    pc.remove()
    pc.remove()  # twice is fine
    time.sleep(0.5)
    after = sh(pc.box, f"{CV} state").stdout
    check(before == after, "difference:\n" + "\n".join(sorted(set(before.splitlines()) ^ set(after.splitlines()))))
    until("the open connection", lambda: pc.seen_as(4) not in (None, EXITS[1]["v4"]), 10)
    return f"{len(before.splitlines())} lines of system state identical before and after"


def forget_journal(pc):
    sh(pc.box, "rm -f /var/lib/cvlab/journal")


def leftovers(pc):
    return sh(pc.box, "ip rule | grep 17238; ip -6 rule | grep 17238; ip link | grep cavevpn; nft list tables | grep 'inet cavevpn$'; "
                      "ip route show table 17238; ip -6 route show table 17238; ls /var/lib/cavevpn/guard/armed", ok=False).stdout.strip()


def recover_without_a_journal(pc, line):
    """A fresh process that knows nothing finds and removes everything."""
    pc.remove()
    pc.connect(pc.plan())
    known = {r["Resource"]["ID"] for r in pc.drive("inspect")["States"]}
    forget_journal(pc)
    found = pc.drive("inspect")["States"]
    check({r["Resource"]["ID"] for r in found} == known, f"recorded {known}, but found {found}")
    check(all(r["State"] == "owned" for r in found), f"{found}")
    pc.drive("remove")
    check(not leftovers(pc), leftovers(pc))
    check(not pc.drive("inspect").get("States"), "something is still reported after the removal")
    pc.drive("remove")
    until("the open connection", lambda: pc.seen_as(4) not in (None, EXITS[1]["v4"]), 10)
    # A journal that lost only one entry is no reason to forget the rest.
    pc.connect(pc.plan())
    sh(pc.box, "sed -i /nft-table-inet-cavevpn/d /var/lib/cvlab/journal")
    ids = [r["Resource"]["ID"] for r in pc.drive("inspect")["States"]]
    check("nft-table-inet-cavevpn" in ids, f"the guard is not reported: {ids}")
    pc.drive("remove")
    return f"{len(known)} resources found by their marks, removed twice, nothing left"


def recover_after_a_restart(pc, line):
    """The boot guard blocks, there is no network and no journal."""
    pc.connect(pc.plan())
    restart(pc)
    forget_journal(pc)
    down = "networkctl down eth0" if pc.kind == "ubuntu" else "nmcli device disconnect eth0"
    sh(pc.box, f"{down} >/dev/null; ip link set eth0 down; systemctl stop systemd-resolved")
    check(not sh(pc.box, "ip route show default").stdout.strip(), "there is still a network")
    found = {r["Resource"]["ID"]: r["State"] for r in pc.drive("inspect")["States"]}
    check(found == {"nft-table-inet-cavevpn": "owned", "boot-guard": "owned"}, f"{found}")
    t = time.monotonic()
    pc.drive("remove")
    took = time.monotonic() - t
    pc.drive("remove")
    check(not leftovers(pc), leftovers(pc))
    line.reset(E1)
    restart(pc)
    check(not leftovers(pc), f"the guard came back by itself: {leftovers(pc)}")
    until("the open connection", lambda: pc.seen_as(4) not in (None, EXITS[1]["v4"]), 20)
    check(line.report()["Leaks"] > 0, "the network did not open")
    # It returns only with the next connection.
    pc.connect(pc.plan())
    restart(pc)
    found = {r["Resource"]["ID"] for r in pc.drive("inspect")["States"]}
    check("boot-guard" in found and "nft-table-inet-cavevpn" in found, f"a new strict connection did not arm the guard: {found}")
    pc.remove()
    return f"recovered offline in {took:.1f} s, stays open after the next start, armed again by the next connection"


def recover_beside_foreign_changes(pc, line):
    """Another program put its own things among ours."""
    pc.remove()
    pc.connect(pc.plan())
    sh(pc.box, "nft add rule inet cavevpn leaving ip daddr 192.0.2.99 counter comment '\"theirs\"'; "
               "ip route add 192.0.2.128/25 dev lo table 17238; ip link add cavevpn-dns type dummy")
    forget_journal(pc)
    states = {r["Resource"]["ID"]: r["State"] for r in pc.drive("inspect")["States"]}
    check(states["nft-table-inet-cavevpn"] == "changed-by-other", f"{states}")
    check(states["dns-cavevpn-dns"] == "changed-by-other", f"{states}")
    want = {"nft-table-inet-cavevpn", "routes-table-17238", "link-cavevpn0", "dns-cavevpn-dns"}
    for _ in range(2):  # the second run says and does the same
        r = pc.drive("remove", ok=False)
        check(r.get("Code") == "RESTORE_CONFLICT", f"{r}")
        named = set(r["Params"]["resources"])
        check({"nft-table-inet-cavevpn", "routes-table-17238", "dns-cavevpn-dns"} <= named <= want, f"{named}")
        check("theirs" in sh(pc.box, "nft list table inet cavevpn").stdout, "a foreign rule is gone")
        check("192.0.2.128/25" in sh(pc.box, "ip route show table 17238").stdout, "a foreign route is gone")
        check("cavevpn-dns" in sh(pc.box, "ip link").stdout, "a foreign link is gone")
        check("cavevpn0" not in sh(pc.box, "ip link").stdout, "our own link is still there")
        until("the open connection", lambda: pc.seen_as(4) not in (None, EXITS[1]["v4"]), 10)
    r = pc.connect(ok=False)
    check(r.get("Code") == "CONFLICT", f"{r}")
    sh(pc.box, "nft delete table inet cavevpn; ip route del 192.0.2.128/25 table 17238; ip link del cavevpn-dns")
    pc.remove()
    all_pass(pc.connect())
    return "network open again, the foreign rule, route and link untouched and named"


def observe_events(pc, line):
    """Events arrive without polling."""
    pc.connect(pc.plan())
    p = subprocess.Popen(["docker", "exec", pc.box, CV, "driver", "observe", "-for", "8"], stdout=subprocess.PIPE, text=True)
    first = json.loads(p.stdout.readline())
    check(first["Kind"] == "network-changed" and first["AfterMs"] < 100, f"{first}")
    check(first["Network"]["ID"].startswith("net_"), f"no network identity: {first}")
    time.sleep(0.5)
    t0 = time.monotonic()
    sh(pc.box, "ip addr add 10.82.10.222/24 dev eth0")
    changed = json.loads(p.stdout.readline())
    check(changed.get("Kind") == "network-changed", f"{changed}")
    took = (time.monotonic() - t0) * 1000
    sh(pc.box, "ip addr del 10.82.10.222/24 dev eth0; sleep 0.4; ip link del cavevpn0")
    rest = [json.loads(x) for x in p.communicate(timeout=20)[0].splitlines()]
    kinds = [e.get("Kind") for e in rest]
    check("tunnel-lost" in kinds, f"{rest}")
    pc.connect()
    return f"first event after {first['AfterMs']} ms, change within {took:.0f} ms, tunnel loss reported"


SCENARIOS = [leak_test_can_fail, connect_and_verify, same_plan_twice, exit_disappears, link_removed, agent_killed,
             crash_at_every_step, restart_computer, manual_does_not_survive_restart, hostile_dhcp, public_addresses_as_lan,
             ipv6_only_network, exit_without_ipv6, change_network, foreign_firewall, lan_exception, local_filters_only, tunnel_lost_then_filters, packets_waiting_for_the_router,
             held_until_checked, held_on_a_running_tunnel, held_packets_queued_earlier, hold_survives_a_crash, held_local_resolver, hold_needs_the_account,
             exit_starts_a_connection, exit_reaches_through, containers, containers_wait, containers_come_and_go, containers_beside_real_networks,
             switch_exit, tunnel_changed, network_manager_starts_again, distant_exit, smaller_mtu, smaller_path_behind_exit, strict_reverse_path, overlapping_network,
             recover_without_a_journal, recover_after_a_restart, recover_beside_foreign_changes, observe_events, remove_everything]


def bare_computer():
    pc = Computer("ubuntu-bare")
    subprocess.run([*COMPOSE, "up", "-d", "--build", pc.kind], check=True, capture_output=True)
    pc.learn()
    pc.enroll(1)
    pc.wait_online()
    before = sh(pc.box, f"{CV} state; sha256sum /etc/resolv.conf").stdout
    r = pc.connect(pc.plan(), ok=False)
    check(r.get("Code") == "PROFILE_UNSUPPORTED" and r["Params"]["missing"] == ["systemd-resolved"], f"{r}")
    check(sh(pc.box, f"{CV} state; sha256sum /etc/resolv.conf").stdout == before, "something changed")
    caps = {i["name"]: i for i in pc.drive("caps")["Caps"]["items"]}
    check(caps["dns"]["requirements"] == ["systemd-resolved"] and caps["wireguard"]["supported"], f"{caps}")
    return "unsupported, names systemd-resolved, resolv.conf and everything else untouched"


def only_one():
    """A second run would replace the containers under the first one. The name of
    the compose project decides, so a renamed copy runs beside the original."""
    project = re.search(r"^name:\s*(\S+)", (LAB / "docker-compose.yml").read_text(), re.M).group(1)
    held = open(Path(tempfile.gettempdir()) / f"{project}.lock", "w")
    try:
        fcntl.flock(held, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        sys.exit(f"The lab {project} is already in use by another run. Nothing was changed.")
    return held  # the lock ends with the process, however it ends


def prepare():
    subprocess.run([str(LAB / "build.sh")], check=True)
    infra = ["inet", "isp", "exit1", "exit2"]
    # Always from the start, so that they run the binary that was just built.
    r = subprocess.run([*COMPOSE, "up", "-d", "--build", "--force-recreate", *infra], capture_output=True, text=True)
    if r.returncode:
        sys.exit(f"The lab did not start:\n{r.stderr[-2000:]}")
    try:
        for n in EXITS:
            until(f"exit {n}", lambda: sh(f"cvplt-exit{n}", "test -e /tmp/ready", ok=False).returncode == 0, 30)
    except Failed as e:
        r = subprocess.run([*COMPOSE, "logs", "--no-color", "--tail", "30"], capture_output=True, text=True)
        sys.exit(f"The lab did not start, {e}:\n{r.stdout}{r.stderr}")
    sh("cvplt-isp", "/opt/images/dhcp.sh normal")


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("computers", nargs="*", help=f"any of {CLIENTS + ['ubuntu-bare']}")
    ap.add_argument("-k", default="", help="only scenarios whose name matches this expression")
    ap.add_argument("--bench", action="store_true")
    ap.add_argument("--json", help="write the results here")
    args = ap.parse_args()
    wanted = re.compile(args.k)
    lock = only_one()  # kept until the end
    prepare()
    if args.bench:
        import bench
        return bench.main(args.computers or CLIENTS, args.json)
    results = []
    for kind in args.computers or CLIENTS + ["ubuntu-bare"]:
        print(f"\n== {kind}", flush=True)
        if kind == "ubuntu-bare":
            todo, pc, line = [bare_computer], None, None
        else:
            pc = Computer(kind)
            pc.start()
            line = Line(pc)
            pc.remove()
            todo = [s for s in SCENARIOS if wanted.search(s.__name__)]
        for s in todo:
            t = time.monotonic()
            try:
                note, ok = (s() if pc is None else s(pc, line)), True
            except (Failed, subprocess.SubprocessError, ValueError, KeyError) as e:
                note, ok = f"{type(e).__name__}: {e}", False
            secs = time.monotonic() - t
            results.append({"computer": kind, "scenario": s.__name__, "ok": ok, "seconds": round(secs, 1), "note": note})
            print(f"{'PASS' if ok else 'FAIL'} {s.__name__} ({secs:.1f}s): {note}", flush=True)
            if not ok and pc is not None:
                after_a_failure(pc)
        if pc is not None:
            sh(pc.box, f"{CV} driver remove", ok=False)
        subprocess.run([*COMPOSE, "stop", kind], capture_output=True)
    bad = [r for r in results if not r["ok"]]
    print(f"\n{len(results) - len(bad)} passed, {len(bad)} failed")
    if args.json:
        Path(args.json).write_text(json.dumps(results, indent=1, ensure_ascii=False))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
