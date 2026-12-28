#!/usr/bin/env python3
"""Runs the real agent as a systemd service on a computer in a disposable lab.

    python3 tools/lab-engine/agent_lab.py up            build and start
    python3 tools/lab-engine/agent_lab.py test [-k X]   run the scenarios
    python3 tools/lab-engine/agent_lab.py down          remove everything

The computers, the provider that counts leaks and the exits come from tools/lab.
This script makes a copy of that lab with names and addresses of its own, so both
can run at the same time. Every network in it is internal.
"""
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
WORK = Path(tempfile.gettempdir()) / "cveng-lab"
PC, ISP, EXITS = "cveng-ubuntu", "cveng-isp", {1: "cveng-exit1", 2: "cveng-exit2"}
SERVICES = ["inet", "isp", "exit1", "exit2", "ubuntu"]
COMPOSE = ["docker", "compose", "-f", str(WORK / "docker-compose.yml")]
CV = "/opt/cvlab/cvlab"


class Failed(Exception):
    pass


def check(ok, text):
    if not ok:
        raise Failed(text)


def sh(box, cmd, ok=True, user=None, timeout=90):
    who = ["-u", user] if user else []
    r = subprocess.run(["docker", "exec", "-i", *who, box, "bash", "-c", cmd], capture_output=True, text=True, timeout=timeout)
    if ok and r.returncode != 0:
        raise Failed(f"{box}: {cmd!r} ended with {r.returncode}: {r.stdout[-800:]} {r.stderr[-800:]}")
    return r


def until(what, f, seconds=30.0):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        v = f()
        if v:
            return v
        time.sleep(0.05)
    raise Failed(f"timed out waiting for {what}")


def ours(text):
    """The other lab with our names and addresses."""
    text = text.replace("cvplt", "cveng").replace("cavevpn-lab", "cveng").replace("10.82.", "10.81.").replace("fd82:", "fd81:")
    # The agent proves that names are looked up by asking for one that does not
    # exist below this domain. In the lab nobody else could answer that.
    return text.replace('  local-zone: "ok.test." redirect\n', '  local-zone: "ok.test." redirect\n  local-zone: "example.com." static\n')


def build():
    shutil.rmtree(WORK, ignore_errors=True)
    lab = ROOT / "tools/lab"
    for src in [lab / "docker-compose.yml", *(p for p in (lab / "images").rglob("*") if p.is_file())]:
        to = WORK / src.relative_to(lab)
        to.parent.mkdir(parents=True, exist_ok=True)
        to.write_text(ours(src.read_text()).replace("../../native/linux", str(ROOT / "native/linux")))
        to.chmod(src.stat().st_mode)
    overlay = {}
    for src in (lab / "cvlab").glob("*.go"):
        to = WORK / "src" / src.name
        to.parent.mkdir(exist_ok=True)
        to.write_text(ours(src.read_text()))
        overlay[str(src)] = str(to)
    (WORK / "overlay.json").write_text(json.dumps({"Replace": overlay}))
    out = WORK / "bin"
    out.mkdir()
    arch = subprocess.run(["docker", "version", "--format", "{{.Server.Arch}}"], capture_output=True, text=True, check=True).stdout.strip()
    env = {**os.environ, "GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0"}
    for args in (["-overlay", str(WORK / "overlay.json"), "-o", str(out / "cvlab"), "./tools/lab/cvlab"],
                 ["-o", str(out / "cavevpn-guard"), "./native/linux/cavevpn-guard"],
                 ["-o", str(out / "cavevpn-agent"), "./cmd/cavevpn-agent"],
                 ["-o", str(out / "ask"), "./tools/lab-engine/ask"]):
        subprocess.run(["go", "build", "-trimpath", *args], cwd=ROOT, env=env, check=True)
    shutil.copy(ROOT / "native/linux/cavevpn-guard.service", out)
    shutil.copy(ROOT / "cmd/cavevpn-agent/cavevpn-agent.service", out)


def install():
    """What a package does."""
    sh(PC, "install -D -m 755 /opt/cvlab/cavevpn-agent /usr/libexec/cavevpn/cavevpn-agent && "
           "ln -sf /usr/libexec/cavevpn/cavevpn-agent /usr/bin/cavevpn && "
           "install -m 644 /opt/cvlab/cavevpn-agent.service /etc/systemd/system/ && systemctl daemon-reload && "
           "/usr/libexec/cavevpn/cavevpn-agent allow 1000 && systemctl enable cavevpn-agent && systemctl restart cavevpn-agent")


def up():
    build()
    subprocess.run([*COMPOSE, "up", "-d", "--build", *SERVICES], check=True)
    until("the network", lambda: sh(PC, "ip -4 route show default | grep -q . && ip -6 route show default | grep -q .", ok=False).returncode == 0, 60)
    install()


def down():
    if (WORK / "docker-compose.yml").exists():
        subprocess.run([*COMPOSE, "down", "-v", "--remove-orphans", "-t", "2"], check=True)
    shutil.rmtree(WORK, ignore_errors=True)


# ------------------------------------------------------------------ the app


class Refused(Failed):
    def __init__(self, text):
        super().__init__(text)
        try:
            self.error = json.loads(text)
        except ValueError:
            self.error = {}


def ask(*args, user="1000"):
    r = subprocess.run(["docker", "exec", "-u", user, PC, "/opt/cvlab/ask",
                        *(a if isinstance(a, str) else json.dumps(a) for a in args)], capture_output=True, text=True, timeout=130)
    if r.returncode != 0:
        raise Refused(r.stderr.strip())
    return json.loads(r.stdout) if args[0] != "states" else r.stdout.splitlines()


def add_exit(n):
    """Somebody runs a WireGuard server and hands over its file."""
    net, net6 = f"10.81.20{n}", f"fd81:0:20{n}:"
    keys = sh(EXITS[n], "wg genkey | tee /dev/stderr | wg pubkey")
    private, public = keys.stderr.strip(), keys.stdout.strip()
    sh(EXITS[n], f"wg set wg0 peer {public} allowed-ips {net}.2/32,{net6}:2/128")
    server = sh(EXITS[n], "cat /tmp/pub").stdout.strip()
    conf = (f"[Interface]\nPrivateKey = {private}\nAddress = {net}.2/32, {net6}:2/128\nDNS = {net}.1\n"
            f"[Peer]\nPublicKey = {server}\nEndpoint = 203.0.113.{n}:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 15\n")
    d = ask("exits.inspect", {"format": "wireguard", "content": conf})
    return ask("exits.save", {"handle": d["handle"], "label": f"Exit {n}", "locationId": None, "locationKind": "unknown", "costNote": None})["exitId"]


def add_profile(name, **change):
    p = {"profileId": name, "displayName": name, "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": "strict", "preferredExitId": None,
         "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0,
         "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}, **change}
    ask("profiles.save", {"profile": p})


def connect(profile="strict"):
    o = ask("run", "connection.connect", {"profileId": profile})
    check(o["result"] == "ok", f"connecting ended with {o}")
    return ask("until", "EXIT_ACTIVE")


def disconnect():
    ask("run", "connection.disconnect", {})
    ask("until", "OFF")


def seen_as(family=4):
    host = "198.51.100.10" if family == 4 else "[2001:db8:100::10]"
    r = sh(PC, f"curl -s -{family} -m 3 http://{host}/", ok=False, user="1000")
    return r.stdout.strip() if r.returncode == 0 else None


class Line:
    """The provider's side of the line, where leaks are counted."""

    def __init__(self):
        self.mac = sh(PC, "cat /sys/class/net/eth0/address").stdout.strip()

    def reset(self, *exits):
        allow = " ".join(f"203.0.113.{n}:51820" for n in exits or (1, 2))
        sh(ISP, f"{CV} ask reset {self.mac} {allow}")

    def report(self):
        time.sleep(0.15)
        return json.loads(sh(ISP, f"{CV} ask report").stdout)

    def no_leak(self):
        r = self.report()
        check(r["Leaks"] == 0, f"{r['Leaks']} packets leaked: {r['ByKind']} {r['Samples'][:6]}")
        check(r["Frames"] > 0, "the line saw nothing at all")
        return r


def traffic(seconds=1.0):
    out = json.loads(sh(PC, f"{CV} traffic -for {seconds}s -card eth0 -router 10.81.10.254").stdout)
    check(all(v["tried"] > 0 for v in out.values()), f"the test programs did not try: {out}")
    return out


def ours_left():
    return sh(PC, "nft list table inet cavevpn 2>/dev/null; ip link show cavevpn0 2>/dev/null; ip rule | grep 17238; "
                  "ls /var/lib/cavevpn/guard 2>/dev/null | grep -v key", ok=False).stdout.strip()


def pid():
    return int(sh(PC, "systemctl show -p MainPID --value cavevpn-agent").stdout)


# ---------------------------------------------------------------- scenarios


def connects(line):
    """The app connects through the service, and everything goes through the exit."""
    check(seen_as() != "203.0.113.1", "already behind the exit")
    began = time.monotonic()
    s = connect()
    took = time.monotonic() - began
    check((seen_as(4), seen_as(6)) == ("203.0.113.1", "2001:db8:e1::1"), f"seen as {seen_as(4)} and {seen_as(6)}")
    name = sh(PC, "getent hosts exit1.test", ok=False).stdout.split()
    check(name[:1] == ["203.0.113.1"], f"names do not go through the tunnel: {name}")
    line.reset(1)
    traffic()
    r = line.no_leak()
    check(r["Transport"] > 0, "no tunnel packets")
    check(set(s["checks"].values()) == {"pass"}, f"checks: {s['checks']}")
    disconnect()
    check(ours_left() == "", f"left behind: {ours_left()}")
    check(seen_as() != "203.0.113.1", "still behind the exit")
    return f"connected in {took:.2f} s with the app's round trips, {r['Transport']} tunnel packets, 0 leaks, {len(s['checks'])} checks passed"


SCENARIOS = [connects]


def test(only):
    ids = {e["label"] for e in ask("exits.list")["items"]}
    for n in EXITS:
        if f"Exit {n}" not in ids:
            add_exit(n)
    have = {p["profileId"] for p in ask("profiles.list")["items"]}
    if "strict" not in have:
        add_profile("strict")
    line, bad = Line(), 0
    for f in SCENARIOS:
        if only and only not in f.__name__:
            continue
        try:
            print(f"PASS {f.__name__}: {f(line)}", flush=True)
        except (Failed, subprocess.TimeoutExpired) as e:
            bad += 1
            print(f"FAIL {f.__name__}: {e}", flush=True)
            print(sh(PC, "journalctl -u cavevpn-agent --no-pager -n 15 -o cat", ok=False).stdout)
    return bad


def main():
    what = sys.argv[1] if len(sys.argv) > 1 else ""
    if what == "up":
        up()
    elif what == "install":
        build_agent_again()
    elif what == "down":
        down()
    elif what == "test":
        sys.exit(1 if test(sys.argv[3] if len(sys.argv) > 3 else "") else 0)
    else:
        sys.exit(__doc__)


def build_agent_again():
    build_dir = WORK / "bin"
    arch = subprocess.run(["docker", "version", "--format", "{{.Server.Arch}}"], capture_output=True, text=True, check=True).stdout.strip()
    env = {**os.environ, "GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0"}
    for name, src in (("cavevpn-agent", "./cmd/cavevpn-agent"), ("ask", "./tools/lab-engine/ask")):
        subprocess.run(["go", "build", "-trimpath", "-o", str(build_dir / name), src], cwd=ROOT, env=env, check=True)
    shutil.copy(ROOT / "cmd/cavevpn-agent/cavevpn-agent.service", build_dir)
    install()


if __name__ == "__main__":
    main()
