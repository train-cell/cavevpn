"""How fast the Linux adapter is, measured inside the lab.

Everything runs on one kernel, so the numbers compare ways of doing the same
thing. They say nothing about a real line. Every step is measured with the
safety steps in place.
"""
import json
import platform
import statistics
import subprocess
import time
from pathlib import Path

import run_lab_tests as lab
from run_lab_tests import CV, Failed, WEB4, check, sh

CONNECTS = 30
SWITCHES = 10
ROUNDS = 5
SECONDS = 4
IDLE = 30


def spread(values):
    v = sorted(values)
    return {"n": len(v), "median": round(statistics.median(v), 2),
            "p95": round(v[min(len(v) - 1, int(len(v) * 0.95))], 2), "max": round(v[-1], 2), "min": round(v[0], 2)}


def steps(pc):
    """Milliseconds for every step of a connection and of a change of exit."""
    pc.put(pc.plan(1), "a.json")
    pc.put(pc.plan(2), "b.json")
    r = sh(pc.box, f"{CV} bench -n {CONNECTS} -plan /etc/cvlab/a.json -switch-to /etc/cvlab/b.json", timeout=300)
    return {k: spread(v) for k, v in json.loads(r.stdout).items()}


def waiting_for_the_disk(pc):
    """Milliseconds until the tunnel is verified, with the journal and the other
    files on the disk and in memory. The difference is what a crash-safe record
    costs. They take turns, so that a busy moment hits both."""
    pc.put(pc.plan(1))
    folders = "/var/lib/cvlab /var/lib/cavevpn"
    seen = {"on_disk": [], "in_memory": []}
    for i in range(4):
        for way in sorted(seen, reverse=bool(i % 2)):
            if way == "in_memory":
                sh(pc.box, f"set -e; for d in {folders}; do cp -a $d /tmp/keep; mount -t tmpfs none $d; "
                           "cp -a /tmp/keep/. $d/; rm -rf /tmp/keep; done")
            try:
                r = sh(pc.box, f"{CV} bench -n {CONNECTS // 3}", timeout=300)
            finally:
                if way == "in_memory":
                    sh(pc.box, f"umount {folders}")
            seen[way] += json.loads(r.stdout)["until_verified"]
    return {k: spread(v) for k, v in seen.items()}


def switch_gap(pc):
    """The longest pause between answered packets when the exit changes, with one
    packet every 2 ms, and how many got no answer."""
    gaps, lost = [], []
    for i in range(SWITCHES):
        pc.connect(pc.plan(1 + i % 2))
        pc.put(pc.plan(2 - i % 2))
        f = subprocess.Popen(["docker", "exec", pc.box, CV, "flow", "-for", "2s"], stdout=subprocess.PIPE, text=True)
        time.sleep(0.7)
        lab.all_pass(pc.drive("connect"))
        out = json.loads(f.communicate(timeout=20)[0]).values()
        gaps.append(max(v["worst_gap_ms"] for v in out))
        lost.append(sum(v["tried"] - v["answered"] for v in out))
    return {"gap_ms": spread(gaps), "lost_packets": spread(lost)}


def iperf(pc, reverse):
    sh("cvplt-inet", "pkill iperf3; iperf3 -s -1 -D --logfile /dev/null; sleep 0.3", ok=False)
    r = sh(pc.box, f"iperf3 -c {WEB4} -t {SECONDS} -O 1 -J {'-R' if reverse else ''}", ok=False)
    out = json.loads(r.stdout)
    check("end" in out and "sum_received" in out["end"], f"iperf3: {out.get('error')}")
    return out["end"]["sum_received"]["bits_per_second"] / 1e9


def plain_wireguard(pc):
    """The same tunnel by hand: no guard, no checks, no resolver."""
    p = pc.plan(1)
    sh(pc.box, f"""set -e
      ip link add plain type wireguard
      cat /var/lib/cvlab/client.key | wg set plain fwmark 77 private-key /dev/stdin peer {p['PublicKey']} endpoint {p['Endpoint']} allowed-ips 0.0.0.0/0,::/0
      ip addr add {p['Addresses'][0]} dev plain
      ip link set plain mtu 1420 up
      ip route add default dev plain table 77
      ip rule add not fwmark 77 table 77 priority 77
      sysctl -qw net.ipv4.conf.all.src_valid_mark=1
      ping -c1 -W3 {WEB4} >/dev/null""")


def undo_plain(pc):
    sh(pc.box, "ip rule del priority 77; ip link del plain; sysctl -qw net.ipv4.conf.all.src_valid_mark=0", ok=False)


def throughput(pc):
    """Gigabits per second over one connection. The order changes every round, so
    that a busy moment of the computer does not always hit the same one."""
    seen = {}
    ways = ["no_tunnel", "plain_wireguard", "cave_vpn"]
    for i in range(ROUNDS):
        for way in ways[i % 3:] + ways[:i % 3]:
            pc.remove()
            if way == "plain_wireguard":
                plain_wireguard(pc)
            elif way == "cave_vpn":
                lab.all_pass(pc.connect(pc.plan(1)))
            try:
                for name, rev in (("up", False), ("down", True)):
                    seen.setdefault(f"{way}_{name}", []).append(iperf(pc, rev))
            finally:
                if way == "plain_wireguard":
                    undo_plain(pc)
    pc.remove()
    return {k: spread(v) for k, v in seen.items()}


def idle(pc):
    """Processor time and wake-ups while connected and nothing happens."""
    with pc.agent(pc.plan(1)):
        time.sleep(3)
        find = "pgrep -nx cvlab"
        def look():
            # Every thread has its own line. The file of the process itself only
            # covers the first one.
            out = sh(pc.box, f"p=$({find}); cat /proc/$p/task/*/schedstat; grep VmRSS /proc/$p/status").stdout.splitlines()
            threads = [list(map(int, l.split())) for l in out[:-1]]
            return sum(t[0] for t in threads), sum(t[2] for t in threads), int(out[-1].split()[1])
        a = look()
        time.sleep(IDLE)
        b = look()
    return {"seconds": IDLE, "cpu_ms": round((b[0] - a[0]) / 1e6, 2), "wakeups": b[1] - a[1],
            "cpu_percent": round((b[0] - a[0]) / 1e7 / IDLE, 4), "memory_kib": b[2]}


def main(computers, path):
    out = {"kernel": platform.release(), "computers": {}}
    for kind in computers:
        print(f"\n== {kind}", flush=True)
        pc = lab.Computer(kind)
        pc.start()
        pc.remove()
        got = out["computers"][kind] = {}
        out["kernel"] = sh(pc.box, "uname -r").stdout.strip()
        for f in (steps, waiting_for_the_disk, switch_gap, throughput, idle):
            try:
                got[f.__name__] = f(pc)
            except (Failed, subprocess.SubprocessError, ValueError, KeyError) as e:
                got[f.__name__] = {"failed": f"{type(e).__name__}: {e}"}
            print(f.__name__, json.dumps(got[f.__name__]), flush=True)
        pc.remove()
        subprocess.run([*lab.COMPOSE, "stop", kind], capture_output=True)
    if path:
        Path(path).write_text(json.dumps(out, indent=1))
    return 1 if any("failed" in r for c in out["computers"].values() for r in c.values()) else 0
