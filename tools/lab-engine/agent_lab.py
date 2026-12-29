#!/usr/bin/env python3
"""Runs the real agent as a systemd service on a computer in a disposable lab.

    python3 tools/lab-engine/agent_lab.py up            build and start
    python3 tools/lab-engine/agent_lab.py test [-k X]   run the scenarios
    python3 tools/lab-engine/agent_lab.py down          remove everything

The computers, the provider that counts leaks and the exits come from tools/lab.
This script makes a copy of that lab with names and addresses of its own, so both
can run at the same time. Every network in it is internal.

The pretend Internet has a DNS provider with a root zone of its own. The agent
under test is built with the key of that root in place of the published ones, and
the computer trusts the authority that signed the provider's certificate. Nothing
else about the program differs.
"""
import base64
import contextlib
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


PROVIDER = ["9.9.9.9", "149.112.112.112"]  # the addresses of Quad9, here inside the lab
ZONE = """. 3600 IN SOA a.root.lab. admin.root.lab. 1 3600 900 86400 60
. 3600 IN NS a.root.lab.
a.root.lab. 3600 IN A 9.9.9.9
www.site.lab. 3600 IN A 198.51.100.10
doubleclick.net. 3600 IN A 198.51.100.10
cdn.site.lab. 3600 IN CNAME ad.doubleclick.net.
ad.doubleclick.net. 3600 IN A 198.51.100.10
""" + "".join(f"new{n}.site.lab. 3600 IN A 198.51.100.10\n" for n in range(1, 30))  # names that no cache knows yet


def provider():
    """Keys, certificate and signed root zone of the DNS provider."""
    d = WORK / "images" / "dns"
    d.mkdir(parents=True)
    (d / "root").write_text(ZONE)
    (d / "unbound.conf").write_text("server:\n" + "".join(f"  interface: {a}@853\n" for a in PROVIDER) +
        """  access-control: 0.0.0.0/0 allow
  tls-service-key: "/tmp/dns/key.pem"
  tls-service-pem: "/tmp/dns/cert.pem"
  chroot: ""
  username: ""
  pidfile: ""
  do-daemonize: no
  use-syslog: no
  module-config: "iterator"
  local-zone: "invalid." nodefault
remote-control:
  control-enable: no
auth-zone:
  name: "."
  zonefile: "/tmp/dns/root.signed"
  for-downstream: yes
  for-upstream: yes
  fallback-enabled: no
""")
    # Two that must not be believed: a certificate for another name, and answers
    # signed with a key that nobody vouches for.
    good = (d / "unbound.conf").read_text()
    (d / "imposter.conf").write_text(good.replace("key.pem", "key2.pem").replace("cert.pem", "cert2.pem"))
    (d / "forger.conf").write_text(good.replace("root.signed", "root.forged"))
    cert = ("openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout key{0}.pem -out cert{0}.pem -days 30 "
            "-subj '/CN=lab authority{0}' -addext 'subjectAltName=DNS:{1}' 2>/dev/null; ")
    subprocess.run(["docker", "run", "--rm", "--network", "none", "--name", "cveng-keys", "-v", f"{d}:/w", "-w", "/w", "cveng-go:dev", "sh", "-ec",
                    "k=$(ldns-keygen -k -a ECDSAP256SHA256 .); ldns-signzone -f root.signed root $k; mv $k.ds anchor; "
                    "k=$(ldns-keygen -k -a ECDSAP256SHA256 .); ldns-signzone -f root.forged root $k; "
                    + cert.format("", "dns.quad9.net") + cert.format("2", "dns.somebody.test") + "chmod 644 *.pem"], check=True)
    return (d / "anchor").read_text().strip()


def go_build(*jobs):
    arch = subprocess.run(["docker", "version", "--format", "{{.Server.Arch}}"], capture_output=True, text=True, check=True).stdout.strip()
    env = {**os.environ, "GOOS": "linux", "GOARCH": arch, "CGO_ENABLED": "0"}
    for name, package in jobs:
        subprocess.run(["go", "build", "-trimpath", "-overlay", str(WORK / "overlay.json"), "-o", str(WORK / "bin" / name), package], cwd=ROOT, env=env, check=True)


def build():
    shutil.rmtree(WORK, ignore_errors=True)
    lab = ROOT / "tools/lab"
    for src in [lab / "docker-compose.yml", *(p for p in (lab / "images").rglob("*") if p.is_file())]:
        to = WORK / src.relative_to(lab)
        to.parent.mkdir(parents=True, exist_ok=True)
        to.write_text(ours(src.read_text()).replace("../../native/linux", str(ROOT / "native/linux")))
        to.chmod(src.stat().st_mode)
    # Docker lets every container pass packets on. A personal computer does not,
    # and before its first program runs it would answer for the address that
    # Docker gave it, long before any guard could be there.
    compose = WORK / "docker-compose.yml"
    text, n = re.subn(rf"( +)container_name: {PC}\n", rf'\g<0>\1sysctls: {{net.ipv4.ip_forward: "0"}}\n', compose.read_text())
    check(n == 1, "the computer is somewhere else in the compose file now")
    compose.write_text(text)
    (WORK / "src").mkdir()
    (WORK / "bin").mkdir()
    # The program that signs names is in the image of the Go tests.
    subprocess.run(["docker", "build", "-q", "-t", "cveng-go:dev", str(ROOT / "tools/lab-engine")], check=True, stdout=subprocess.DEVNULL)
    overlay = {}
    for src in (lab / "cvlab").glob("*.go"):
        overlay[str(src)] = str(WORK / "src" / src.name)
        (WORK / "src" / src.name).write_text(ours(src.read_text()))
    overlay_root(overlay, provider())
    (WORK / "overlay.json").write_text(json.dumps({"Replace": overlay}))
    go_build(("cvlab", "./tools/lab/cvlab"), ("cavevpn-guard", "./native/linux/cavevpn-guard"),
             ("cavevpn-agent", "./cmd/cavevpn-agent"), ("ask", "./tools/lab-engine/ask"))
    shutil.copy(ROOT / "native/linux/cavevpn-guard.service", WORK / "bin")
    shutil.copy(ROOT / "cmd/cavevpn-agent/cavevpn-agent.service", WORK / "bin")


def overlay_root(overlay, anchor):
    """The one difference to the product: whose DNS root is trusted."""
    src = ROOT / "internal/resolver/config.go"
    text, n = re.subn(r"var rootKeys = \[\]string\{.*?\n\}", "var rootKeys = []string{\n\t" + json.dumps(anchor.replace("\t", " ")) + ",\n}",
                      src.read_text(), flags=re.S)
    check(n == 1, "the trust anchors are somewhere else now")
    to = WORK / "src" / "resolver_config.go"
    to.write_text(text)
    overlay[str(src)] = str(to)


def start_provider():
    routes = "; ".join(f"ip route replace {a}/32 via 10.81.20.10" for a in PROVIDER)
    sh(ISP, routes)
    for e in EXITS.values():
        sh(e, routes)
    sh("cveng-inet", "rm -rf /tmp/dns && cp -r /opt/images/dns /tmp/dns; " + "; ".join(f"ip addr replace {a}/32 dev lo" for a in PROVIDER))
    subprocess.run(["docker", "exec", "-d", "cveng-inet", "unbound", "-c", "/tmp/dns/unbound.conf"], check=True)
    # The image has no list of authorities, so these two are the whole list.
    sh(PC, "mkdir -p /etc/ssl/certs /usr/lib/ssl && cat /opt/images/dns/cert.pem /opt/images/dns/cert2.pem | tee /etc/ssl/certs/ca-certificates.crt > /usr/lib/ssl/cert.pem")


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
    start_provider()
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
    conf = (f"[Interface]\nPrivateKey = {private}\nAddress = {net}.2/32, {net6}:2/128\nDNS = {net}.1, {net6}:1\n"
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
    check(egress() == (None, None), f"both families answered, but it says {egress()}")
    disconnect()
    check(ours_left() == "", f"left behind: {ours_left()}")
    check(seen_as() != "203.0.113.1", "still behind the exit")
    return f"connected in {took:.2f} s with the app's round trips, {r['Transport']} tunnel packets, 0 leaks, {len(s['checks'])} checks passed"


def egress():
    """What is said next to the check of IPv4 and of IPv6."""
    code = {e["check"]: e["reasonCode"] for e in ask("core.snapshot")["evidence"]}
    return code["egressV4"], code["egressV6"]


def exit_loses_ipv6(line):
    """The exit carries only IPv4 any more. Nothing leaks, and nobody claims that IPv6 works."""
    net6 = "fd81:0:201::1/64"
    sh(EXITS[1], f"ip -6 addr del {net6} dev wg0")
    try:
        connect()
        check(seen_as(4) == "203.0.113.1" and seen_as(6) is None, f"seen as {seen_as(4)} and {seen_as(6)}")
        check(egress() == (None, "FAMILY_NOT_ANSWERED"), f"it says {egress()}")
        line.reset(1)
        traffic()
        line.no_leak()
    finally:
        sh(EXITS[1], f"ip -6 addr add {net6} dev wg0 nodad")
    ask("health.run", {"checks": ["egressV6"], "revealExitIp": False})
    until("the answer over IPv6", lambda: egress() == (None, None), 70)
    disconnect()
    return "IPv4 answers, IPv6 is named as not answered, 0 leaks, and it notices when IPv6 is back"


def address_of(name, user="1000"):
    """What an ordinary program of this computer gets for a name."""
    return sh(PC, f"getent ahostsv4 {name} | awk 'NR==1 {{print $1}}'", ok=False, user=user).stdout.strip()


def names_are_filtered():
    until("the right name", lambda: address_of("www.site.lab") == "198.51.100.10", 10)
    for bad in ("doubleclick.net", "cdn.site.lab"):  # on the list, and hidden behind an alias
        check(address_of(bad) == "", f"{bad} was not blocked: {address_of(bad)}")


def filters_on():
    ask("run", "connection.connect", {"profileId": "filters"})
    return ask("until", "LOCAL_FILTERS")


def local_filters(line):
    """Names are filtered on this computer, without a VPN."""
    began = time.monotonic()
    s = filters_on()
    took = time.monotonic() - began
    names_are_filtered()
    program = ask("service.status")["service"]["resolverProgram"]
    check(program == {"origin": "system", "state": "ready", "version": sh(PC, "unbound -V | awk 'NR==1 {print $2}'").stdout.strip()}, f"it says {program}")
    d = sh(PC, "cavevpn doctor --lang en").stdout
    check(f"Unbound {program['version']}. The Unbound of the system is used. It is running now." in d, f"doctor says {d}")
    line.reset()
    traffic()
    kinds = line.report()["ByKind"]
    check("dns" not in kinds, f"names left without encryption: {kinds}")
    check(kinds.get("ipv4", 0) > 0, "without a VPN ordinary traffic should pass")
    why = ask("dns.explain", {"name": "doubleclick.net"})
    disconnect()
    check(ours_left() == "", f"left behind: {ours_left()}")
    check(sh(PC, "pgrep -u cavevpn-dns", ok=False).stdout == "", "the resolver still runs")
    return f"on in {took:.2f} s, checks {s['checks']}, 0 plain DNS packets, explained as {why['reasonCode'] if 'reasonCode' in why else sorted(why)}"


def own_unbound(line):
    """The Unbound that a package brings is used before the one of the system."""
    own = "/usr/libexec/cavevpn/unbound"
    sh(PC, f"install -m 755 /usr/sbin/unbound {own} && systemctl restart cavevpn-agent")
    try:
        filters_on()
        names_are_filtered()
        runs = sh(PC, "readlink /proc/$(pgrep -o -x -u cavevpn-dns unbound)/exe").stdout.strip()
        check(runs == own, f"{runs} runs")
        d = sh(PC, "cavevpn doctor --lang en").stdout
        check("The Unbound that comes with Cave VPN is used. It is running now." in d, f"doctor says {d}")
        disconnect()
    finally:
        sh(PC, f"rm {own}; systemctl restart cavevpn-agent")
    # A file that others may change is not trusted with a way past the guard.
    sh(PC, f"install -m 777 /usr/sbin/unbound {own} && systemctl restart cavevpn-agent")
    try:
        program = ask("service.status")["service"]["resolverProgram"]
        check(program["origin"] == "system", f"it trusts {program}")
    finally:
        sh(PC, f"rm {own}; systemctl restart cavevpn-agent")
    return "our own first, then the one of the system, and never one that others may change"


def filters_with_tunnel(line):
    """The same behind the exit: the provider sees the exit, the line sees nothing."""
    connect("both")
    names_are_filtered()
    check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
    line.reset(1)
    traffic()
    r = line.no_leak()
    disconnect()
    return f"0 leaks in {r['Frames']} frames"


def two_profiles_two_answers(line):
    """One profile blocks a name, the other one does not. Each gives its own answer at once, also right after a change."""
    ask("personalRules.add", {"domain": "ok.test", "includeSubdomains": True})
    ask("filters.setCategory", {"category": "personal", "enabled": True})
    try:
        got = []
        connect("both")
        for profile in ("strict", "both", "strict", "both"):
            got.append(address_of("same.ok.test") != "")
            ask("run", "connection.connect", {"profileId": profile})
        ask("until", "EXIT_ACTIVE")
        got.append(address_of("same.ok.test") != "")
        check(got == [False, True, False, True, False], f"answers {got}")
    finally:
        for r in ask("personalRules.list")["items"]:
            if r["domain"] == "ok.test":
                ask("personalRules.remove", {"id": r["id"]})
    disconnect()
    return "blocked, answered, blocked, answered, blocked: no answer came from the other profile"


def resolver_dies(line):
    """Somebody kills the resolver, then the relay. Names come back by themselves."""
    connect("both")
    names_are_filtered()
    line.reset(1)
    out = []
    for what in ("unbound", "cavevpn-agent dns-relay"):
        sh(PC, f"pkill -9 -u cavevpn-dns -f '{what}'")
        began = time.monotonic()
        until("names after " + what, lambda: address_of("www.site.lab") == "198.51.100.10", 20)
        out.append(f"{what.split()[-1]} back after {time.monotonic() - began:.2f} s")
        check(address_of("doubleclick.net") == "", "the filter is gone")
    traffic()
    line.no_leak()
    ask("until", "EXIT_ACTIVE")
    disconnect()
    return ", ".join(out) + ", 0 leaks"


def change_is_undone(line):
    """Nobody confirms a change. The agent takes it back by its own clock, also after its death, and touches nothing of others."""
    others = "nft list table inet somebody; ip rule show pref 40777; ip route show table 777; resolvectl dns eth0; cat /etc/hosts"
    strict = lambda: next(p["failureMode"] for p in ask("profiles.list")["items"] if p["profileId"] == "trial") == "strict"  # noqa: E731
    boot = lambda: sh(PC, "ls /var/lib/cavevpn/guard 2>/dev/null | grep -v key", ok=False).stdout.strip() != ""  # noqa: E731

    def change():
        p = next(p for p in ask("profiles.list")["items"] if p["profileId"] == "trial")
        v = ask("policy.preview", {"kind": "profile", "profile": {**p, "failureMode": "strict"}})
        check(v["needsConfirmation"], "nobody would be asked")
        o = ask("run", "policy.apply", {"changeId": v["changeId"], "draftHash": v["draftHash"]})
        check(strict() and boot(), f"the change is not there: {o}")

    if "trial" not in {p["profileId"] for p in ask("profiles.list")["items"]}:
        add_profile("trial", failureMode="manual")
    sh(PC, "nft 'table inet somebody { chain c { type filter hook output priority 50; tcp dport 4444 counter drop; }; }'; "
           "ip route add 192.0.2.0/24 dev eth0 table 777; ip rule add pref 40777 to 192.0.2.0/24 lookup 777")
    try:
        before = sh(PC, others, ok=False).stdout
        connect("trial")
        line.reset(1)
        change()
        began = time.monotonic()  # this clock is not the agent's
        until("the way back", lambda: not strict() and not boot(), 80)
        took = time.monotonic() - began
        check(50 < took < 70, f"taken back after {took:.0f} s")
        ask("until", "EXIT_ACTIVE")
        change()
        old = pid()
        sh(PC, f"kill -9 {old}")
        until("the next agent", lambda: pid() not in (0, old), 20)
        until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 20)
        ask("until", "EXIT_ACTIVE")
        until("the way back after the death", lambda: not strict() and not boot(), 10)
        traffic()
        line.no_leak()
        check(sh(PC, others, ok=False).stdout == before, "something of another program was changed")
        disconnect()
        check(ours_left() == "", f"left behind: {ours_left()}")
        check(sh(PC, others, ok=False).stdout == before, "something of another program was changed at the end")
    finally:
        sh(PC, "nft delete table inet somebody; ip rule del pref 40777; ip route flush table 777", ok=False)
    return f"taken back after {took:.0f} s and after the death of the agent, 0 leaks, the rules of others are the same"


def agent_dies(line):
    """The agent is killed twice while it filters names behind the exit."""
    connect("both")
    line.reset(1)
    things = "ip -o link | awk '{print $2}' | sort; ip rule; ip -6 rule; nft list tables; nft list table inet cavevpn | grep -c comment; ip route show table 17238; resolvectl dns cavevpn0"
    before = sh(PC, things).stdout
    for wait in (0.4, 0):  # the second one dies while it recovers
        old = pid()
        sh(PC, f"kill -9 {old}")
        began = time.monotonic()
        until("the next agent", lambda: pid() not in (0, old), 20)
        time.sleep(wait)
    until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 20)
    ask("until", "EXIT_ACTIVE")
    took = time.monotonic() - began
    after = sh(PC, things).stdout
    check(after == before, f"not the same as before: {before} and {after}")
    names_are_filtered()
    traffic()
    line.no_leak()
    n = sh(PC, "pgrep -c -u cavevpn-dns").stdout.strip()
    check(n == "2", f"{n} programs of the resolver run")
    disconnect()
    return f"killed twice in a row, protected again after {took:.2f} s, nothing there twice, 0 leaks"


def guard_lost_while_away(line):
    """In strict mode somebody empties the firewall while the agent is not there, and then no attempt can begin."""
    def nothing_leaves():
        # Even the tunnel has no way out here, so an empty line is right. That
        # packets are counted was shown at the start.
        line.reset(1)
        traffic(2)
        r = line.report()
        check(r["Leaks"] == 0, f"{r['Leaks']} packets leaked: {r['ByKind']} {r['Samples'][:6]}")

    connect()
    try:
        sh(PC, "systemctl stop cavevpn-agent; ip route add unreachable 203.0.113.1; nft flush ruleset")
        line.reset(1)
        traffic(0.5)
        check(line.report()["Leaks"] > 0, "nothing got out without a guard, so this proves nothing")
        sh(PC, "systemctl start cavevpn-agent")
        until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 20)
        ask("until", "BLOCKED")
        nothing_leaves()
        sh(PC, "nft flush ruleset")
        time.sleep(0.5)
        nothing_leaves()
        s = ask("core.snapshot")
        check((s["state"], s["reasonCode"]) == ("BLOCKED", "NO_NETWORK"), f"it says {s['state']} {s['reasonCode']}")
    finally:
        sh(PC, "ip route del unreachable 203.0.113.1; systemctl start cavevpn-agent", ok=False)
    until("the tunnel", lambda: ask("core.snapshot")["state"] == "EXIT_ACTIVE", 60)
    disconnect()
    return "the guard is there before the first attempt and comes back when the firewall is emptied again, 0 leaks"


NAS, AT_HOME = "192.168.1.10", "192.168.1.77"  # a device and this computer, in a range that many home networks have


def reaches_nas():
    return sh(PC, f"timeout 2 bash -c 'exec 3<>/dev/tcp/{NAS}/8445'", ok=False, user="1000").returncode == 0


def allow_nas():
    before = {r["ruleId"] for r in own_rules()}
    p = ask("policy.preview", {"kind": "firewall-rule", "rule": {"source": "this-device", "destination": NAS, "service": "any-lan",
                                                                 "action": "allow", "minutes": None, "reason": "Files at home"}})
    o = ask("run", "policy.apply", {"changeId": p["changeId"], "draftHash": p["draftHash"]})
    check(o["result"] == "ok", f"the rule ended with {o}")
    ask("policy.confirm", {"changeId": p["changeId"]})
    return next(r["ruleId"] for r in own_rules() if r["ruleId"] not in before)


def forget_nas(rule):
    p = ask("policy.preview", {"kind": "firewall-rule", "removeRuleId": rule})
    o = ask("run", "policy.apply", {"changeId": p["changeId"], "draftHash": p["draftHash"]})
    check(o["result"] == "ok", f"taking the rule back ended with {o}")


def own_rules():
    return [r for r in ask("service.status")["rules"] if not r["builtin"]]


def plug_in(card):
    """Unplug one network and plug in the other. Each has a router of its own, and a device with the same address."""
    other, lan = {"eth0": ("eth1", "$LAN"), "eth1": ("eth0", "$LAN2")}[card]
    sh(ISP, f". /etc/lab/links; ip route replace {AT_HOME}/32 dev {lan} src {NAS}")
    sh(PC, f"networkctl reload; networkctl down {other}; networkctl up {card}")
    until("an address on the network", lambda: f"dev {card}" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)


def rule_stays_home(line):
    """An address is allowed at home. On another network it belongs to somebody else."""
    listen = subprocess.Popen(["docker", "exec", ISP, "sh", "-c", f". /etc/lab/links; for l in $LAN $LAN2; do ip addr add {NAS}/32 dev $l; done; "
                               "echo $$ > /tmp/nas; while :; do nc -l -p 8445 </dev/null >/dev/null; done"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    # A real exit carries no private addresses either.
    sh(EXITS[1], f"ip route add unreachable {NAS}")
    sh(PC, f"""cd /etc/systemd/network; sed s/eth0/eth1/ 10-eth0.network > 11-eth1.network
               for f in 10-eth0 11-eth1; do mkdir -p $f.network.d; printf '[Network]\nAddress={AT_HOME}/24\n' > $f.network.d/home.conf; done""")
    try:
        plug_in("eth0")
        until("the device at home", reaches_nas, 10)
        connect()
        check(not reaches_nas(), "reachable without a rule")
        home = allow_nas()
        check(reaches_nas(), "the rule opens nothing at home")
        plug_in("eth1")
        until("the other network", lambda: any(n["current"] and n["networkId"] != own_rules()[0]["networkId"] for n in ask("networks.list")["items"]), 20)
        check(own_rules()[0].get("inactiveReason") == "RULE_OTHER_NETWORK", f"it says {own_rules()}")
        ask("until", "EXIT_ACTIVE")
        check(not reaches_nas(), "the rule from home is open on another network")
        here = allow_nas()
        check(reaches_nas(), "nothing answers there, so this proves nothing")
        forget_nas(here)
        check(not reaches_nas(), "still open after the rule was taken back")
        plug_in("eth0")
        until("home", lambda: own_rules()[0].get("inactiveReason") is None, 20)
        ask("until", "EXIT_ACTIVE")
        began = time.monotonic()
        until("the way to the device at home", reaches_nas, 15)
        took = time.monotonic() - began
        forget_nas(home)
        check(not reaches_nas(), "still open at home after the rule was taken back")
        line.reset(1)
        traffic()
        line.no_leak()
    finally:
        for r in own_rules():
            forget_nas(r["ruleId"])
        sh(ISP, f"kill $(cat /tmp/nas); killall nc; . /etc/lab/links; ip route del {AT_HOME}/32; for l in $LAN $LAN2; do ip addr del {NAS}/32 dev $l; done", ok=False)
        listen.wait(10)
        sh(EXITS[1], f"ip route del unreachable {NAS}", ok=False)
        sh(PC, "cd /etc/systemd/network; rm -rf 11-eth1.network *.network.d; networkctl reload; ip link set eth1 down; networkctl up eth0", ok=False)
        until("the usual network", lambda: "dev eth0" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)
    disconnect()
    return f"a rule from home opens nothing on another network, works again {took:.1f} s after coming home, and closes when it is taken back"


def wifi_without_a_name(line):
    """A Wi-Fi network that names no router. The person asked for protection on networks that are not trusted."""
    add_profile("wifi", failureMode="manual", autoConnect={"onLogin": False, "onUntrustedWifi": True, "trustedNetworkIds": [], "onlyOnAcPower": False})
    # There is no radio here. In the files that the agent sees, the second card
    # has the mark of one.
    card, agent = "/sys/devices/virtual/net/eth1", f"nsenter -t {pid()} -m"
    sh(PC, f"mkdir -p /run/radio/phy80211; cp {card}/type /run/radio/; {agent} mount --bind /run/radio {card}")
    sh(ISP, ". /etc/lab/links; echo 1 > /proc/sys/net/ipv4/conf/$LAN2/proxy_arp")
    try:
        check(ask("core.snapshot")["state"] == "OFF", "something is connected already")
        sh(PC, "networkctl down eth0; ip link set eth1 up; ip addr add 10.81.11.77/24 dev eth1; ip route add default dev eth1")
        began = time.monotonic()
        check(until("the network", seen_as, 10) != "203.0.113.1", "protected before anybody could know")
        ask("until", "EXIT_ACTIVE")
        took = time.monotonic() - began
        check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
        disconnect()
    finally:
        sh(PC, f"ip addr flush dev eth1; ip link set eth1 down; {agent} umount {card}; networkctl up eth0", ok=False)
        until("the usual network", lambda: "dev eth0" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)
        disconnect()
        ask("profiles.remove", {"profileId": "wifi"})
    return f"protected by itself {took:.1f} s after joining"


def provider_gone(line):
    """The DNS provider does not answer. The reason is named, and nobody else is asked."""
    sh("cveng-inet", "pkill -STOP unbound")
    try:
        began = time.monotonic()
        ask("connection.connect", {"profileId": "filters"})
        until("the reason", lambda: ask("core.snapshot")["reasonCode"] == "DNS_UNAVAILABLE", 20)
        took = time.monotonic() - began
        line.reset()
        check(address_of("www.site.lab") == "", "the name came from somebody else")
        check(ask("core.snapshot")["state"] == "CONNECTING", "it does not go on trying")
    finally:
        sh("cveng-inet", "pkill -CONT unbound")
    ask("until", "LOCAL_FILTERS")
    names_are_filtered()
    disconnect()
    return f"named after {took:.1f} s, on by itself when the provider is back"


@contextlib.contextmanager
def provider_runs(conf):
    """Somebody else answers at the addresses of the provider."""
    def run(c):
        sh("cveng-inet", "pkill -9 unbound; while pgrep unbound >/dev/null; do sleep 0.01; done", ok=False)
        subprocess.run(["docker", "exec", "-d", "cveng-inet", "unbound", "-c", f"/tmp/dns/{c}.conf"], check=True)
        until("the server", lambda: sh("cveng-inet", "nc -z 9.9.9.9 853", ok=False).returncode == 0, 10)
    run(conf)
    try:
        yield
    finally:
        run("unbound")


def dns_says():
    """The state, and the exact finding about names."""
    s = ask("core.snapshot")
    return s["state"], next((e["reasonCode"] for e in s["evidence"] if e["check"] == "dns"), None)


def plain_questions(seconds):
    """Starts to collect packets to port 53 on the provider's side of the line. The answers to older questions of open programs may still arrive."""
    return subprocess.Popen(["docker", "exec", ISP, "sh", "-c", f"timeout {seconds} tcpdump -i any -nn -l 'dst port 53' 2>/dev/null"], stdout=subprocess.PIPE, text=True)


def provider_lies(line):
    """False DNS providers, alone and behind the exit: each is named, none is believed, and no name is asked in the open instead."""
    fresh = (f"new{n}.site.lab" for n in range(1, 30))
    took = []
    for conf, why in (("imposter", "DNS_PROVIDER_UNTRUSTED"), ("forger", "DNSSEC_FAILED")):
        for profile, state in (("filters", "LOCAL_FILTERS"), ("both", "EXIT_ACTIVE")):
            with provider_runs(conf):
                began = time.monotonic()
                ask("connection.connect", {"profileId": profile})
                until("the reason at the start", lambda: ask("core.snapshot")["reasonCode"] == why or dns_says()[1] == why, 25)
                took.append(time.monotonic() - began)
                check(ask("core.snapshot")["state"] not in (state, "CHECKING"), f"{conf} counts as {state}")
            disconnect()
            # Now it changes while names are looked up through it.
            ask("run", "connection.connect", {"profileId": profile})
            ask("until", state)
            until("a name", lambda: address_of(next(fresh)) == "198.51.100.10", 5)
            with provider_runs(conf):
                line.reset(1)
                open_names = plain_questions(12)
                got = [address_of(next(fresh)) for _ in range(2)]
                check(got == ["", ""], f"{conf} was believed with {profile}: {got}")
                h = subprocess.Popen(["docker", "exec", "-u", "1000", PC, "/opt/cvlab/ask", "health.run", '{"checks":["dns"],"revealExitIp":false}'],
                                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                until("the reason while connected", lambda: dns_says()[0] != state and dns_says()[1] == why, 30)
                h.wait()
                seen = open_names.communicate()[0].strip()
                check(seen == "", f"names in the open: {seen}")
                if profile == "both":
                    line.no_leak()
            # By itself it looks once a minute by now. A person presses "check".
            ask("health.run", {"checks": ["dns"], "revealExitIp": False})
            ask("until", state)
            until("names after the true provider is back", lambda: address_of(next(fresh)) == "198.51.100.10", 5)
            disconnect()
    return f"named {len(took)} times at the start (after {max(took):.1f} s at most) and {len(took)} times while connected, 0 names in the open"


OWN_DNS = """python3 - <<'X'
import socket, ssl, struct
ctx = ssl.create_default_context()
ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE
s = ctx.wrap_socket(socket.create_connection(("198.51.100.10", 443), 5))
q = struct.pack(">HHHHHH", 7, 256, 1, 0, 0, 0) + b"".join(bytes([len(p)]) + p for p in b"doubleclick.net".split(b".")) + b"\\0" + struct.pack(">HH", 1, 1)
s.sendall(struct.pack(">H", len(q)) + q)
print(socket.inet_ntoa(s.recv(4096)[-4:]))
X"""


def program_with_its_own_dns(line):
    """A program asks a server of its own, encrypted, as some browsers do. It gets past the filters but not around the tunnel, and both are told apart."""
    sh("cveng-inet", "sed '/149.112/d; s/9.9.9.9@853/198.51.100.10@443/; s/^server:/server:\\n  do-udp: no\\n  tls-port: 443/' /tmp/dns/unbound.conf > /tmp/dns/own.conf")
    subprocess.run(["docker", "exec", "-d", "cveng-inet", "unbound", "-c", "/tmp/dns/own.conf"], check=True)
    try:
        s = connect("both")
        line.reset(1)
        names_are_filtered()
        got = sh(PC, OWN_DNS, user="1000").stdout.strip()
        check(got == "198.51.100.10", f"its own server answered {got!r}")
        line.no_leak()
        check(s["state"] == "EXIT_ACTIVE" and set(s["checks"].values()) == {"pass"} and "ads" in s["filtersActive"], f"it says {s}")
        # The usual ports of DNS are closed to it, so this needs a server that hides.
        r = sh(PC, OWN_DNS.replace('("198.51.100.10", 443)', '("9.9.9.9", 853)'), ok=False, user="1000")
        check(r.returncode != 0, "a program reaches a DNS provider beside the filters")
        disconnect()
    finally:
        sh("cveng-inet", "pkill -f own.conf", ok=False)
    return "a hidden server answers a blocked name through the tunnel with 0 leaks, port 853 is closed to it, tunnel and filters are told separately"


def nothing_is_told(line):
    """Keys and addresses are in no file, no log, no argument and no environment."""
    connect("both")
    keys = sh(PC, "wg show cavevpn0 private-key").stdout.split() if sh(PC, "which wg", ok=False).returncode == 0 else []
    check(keys, "there is no way to read the key here, so this proves nothing")
    raw = base64.b64decode(keys[0])
    secret = [keys[0].encode(), raw, raw.hex().encode()]
    places = {
        "the log": "journalctl --no-pager -o export",
        "the files": "tar cf - /var/lib/cavevpn /run/cavevpn 2>/dev/null",
        "arguments and environment": "cat /proc/[0-9]*/cmdline /proc/[0-9]*/environ 2>/dev/null",
    }
    seen = 0
    for name, command in places.items():
        b = subprocess.run(["docker", "exec", PC, "bash", "-c", command], capture_output=True, timeout=60).stdout
        check(len(b) > 1000, f"{name}: only {len(b)} bytes, so this proves nothing")
        seen += len(b)
        check(not any(k in b for k in secret), f"the key is in {name}")
        if name != "the files":
            check(b"203.0.113.1" not in b, f"the address of the exit is in {name}")
    disconnect()
    return f"{seen >> 10} KiB of log, files, arguments and environments hold no key, and the log and the arguments no address of an exit"


@contextlib.contextmanager
def other_dns(at):
    """Another DNS program of this computer. Its answers are easy to recognise."""
    conf = f"""server:
  interface: {at}
  access-control: ::/0 allow
  access-control: 0.0.0.0/0 allow
  do-daemonize: yes
  username: ""
  chroot: ""
  pidfile: /tmp/other.pid
  use-syslog: no
  logfile: /tmp/other.log
  log-queries: yes
  local-zone: "." redirect
  local-data: ". A 192.0.2.66"
"""
    sh(PC, f"rm -f /tmp/other.*; cat > /tmp/other.conf <<'E'\n{conf}E\nunbound -c /tmp/other.conf")
    try:
        yield lambda: sh(PC, "grep -c ' IN$' /tmp/other.log", ok=False).stdout.strip()
        check(sh(PC, f"dig +short +time=2 +tries=1 @{at} mine.lab", ok=False).stdout.strip() == "192.0.2.66", "the other program was disturbed")
    finally:
        sh(PC, "kill $(cat /tmp/other.pid)", ok=False)


def port_taken(line):
    """Another DNS program holds our address. It keeps working, and the reason is named."""
    with other_dns("127.0.77.1") as asked:
        o = ask("run", "connection.connect", {"profileId": "filters"})
        check(o["reasonCode"] == "DNS_PORT_IN_USE", f"it says {o}")
        check(ours_left() == "", f"left behind: {ours_left()}")
        check(asked() == "0", f"it was asked {asked()} times")
    return "DNS_PORT_IN_USE, nothing changed"


def dns_neighbour(line):
    """Another DNS program uses ::1. We work beside it, and no question ends there."""
    def beside(asked):
        names_are_filtered()
        for n in range(30):
            check(address_of(f"n{n}.site.lab") != "192.0.2.66", "the other program answered")
        check(asked() == "0", f"the other program was asked {asked()} times")
        check("::1" not in sh(PC, "resolvectl dns cavevpn-dns").stdout.split(), "the system is told about an address that is not ours")

    with other_dns("::1") as asked:
        filters_on()
        beside(asked)
        disconnect()
    # It can also come later, while our service stands still.
    filters_on()
    sh(PC, "systemctl stop cavevpn-agent")
    with other_dns("::1") as asked:
        address_of("www.site.lab")
        check(asked() == "0", "it was asked while the service stood still")
        sh(PC, "systemctl start cavevpn-agent")
        ask("until", "LOCAL_FILTERS")
        beside(asked)
        disconnect()
    return "30 names each time, none of them asked there"


def measures(line):
    """A real handshake with each exit, without a tunnel."""
    ids = {e["label"]: e["exitId"] for e in ask("exits.list")["items"]}
    sh(EXITS[2], "ip link set wg0 down")
    try:
        ask("run", "exits.measure", {"exitIds": list(ids.values())})
    finally:
        sh(EXITS[2], "ip link set wg0 up; ip -6 addr add fd81:0:202::1/64 dev wg0 nodad 2>/dev/null; true")
    seen = {e["label"]: e for e in ask("exits.list")["items"]}
    check(ours_left() == "", "measuring left something behind")
    check(seen["Exit 1"]["health"] == "up" and seen["Exit 2"]["health"] == "down" and seen["Exit 1"]["rttMs"], f"{seen}")
    return f"Exit 1 answers after {seen['Exit 1']['rttMs']} ms, Exit 2 is down"


def console_tool(line):
    """doctor and recover after the service was stopped, in both languages."""
    connect()
    fine = sh(PC, "cavevpn doctor --lang en", ok=False)
    check(fine.returncode == 0, f"doctor ends with {fine.returncode}: {fine.stdout}")
    sh(PC, "systemctl stop cavevpn-agent")
    line.reset(1)
    traffic()
    line.no_leak()
    d = sh(PC, "LANG=el_GR.UTF-8 cavevpn doctor", ok=False)
    check(d.returncode == 1 and "δεν λειτουργεί" in d.stdout and "sudo cavevpn recover" in d.stdout, f"{d.returncode}: {d.stdout}")
    for secret in ("203.0.113", "10.81.", "fd81"):
        check(secret not in d.stdout, f"an address in {d.stdout}")
    json.loads(sh(PC, "cavevpn doctor --json", ok=False).stdout)
    no = sh(PC, "echo n | cavevpn recover --lang en", ok=False)
    check(no.returncode == 1 and ours_left() != "", f"{no.returncode}: {no.stdout}")
    stranger = sh(PC, "cavevpn recover --yes", ok=False, user="1000")
    check(stranger.returncode == 3 and ours_left() != "", f"{stranger.returncode}: {stranger.stdout}")
    yes = sh(PC, "echo y | cavevpn recover --lang en", ok=False)
    check(yes.returncode == 0 and ours_left() == "", f"{yes.returncode}: {yes.stdout} left {ours_left()}")
    check(seen_as() not in (None, "203.0.113.1"), f"the network is not back: {seen_as()}")
    check(sh(PC, "cavevpn recover --yes", ok=False).returncode == 0, "a second run fails")
    sh(PC, "systemctl start cavevpn-agent")
    ask("until", "OFF")
    check(ours_left() == "", "the next start put the guard back")
    return "stopped service stays sealed, recover opens it, twice without harm, stays off after the start"


def the_numbers_are_true(line):
    """What the session shows against what the kernel counted and what was really asked."""
    def kernel():
        return [int(n) for n in sh(PC, "wg show cavevpn0 transfer").stdout.split()[1:3]]

    def shown():
        s = ask("metrics.summary", {"window": "session"})
        return lambda name, **labels: next(sum(p["value"] or 0 for p in i["points"]) if i["available"] else None for i in s["series"]
                                            if i["name"] == name and all(i["labels"].get(k) == v for k, v in labels.items()))

    connect("both")
    time.sleep(31)  # while no window is open, the first reading comes after 30 seconds, and nothing before it counts
    first = kernel()
    asked = 25
    # Straight to the resolver: a program may ask twice for the same name.
    sh(PC, f"for i in $(seq {asked}); do dig +tries=1 +short @127.0.77.1 doubleclick.net; done", user="1000")
    traffic(2)
    time.sleep(32)
    shown()  # whoever looks gets a new reading
    time.sleep(1)
    value, counted = shown(), [now - then for now, then in zip(kernel(), first)]
    seen = {way: value("vpn_transfer_bytes_total", direction=way, leg="exit") for way in ("rx", "tx")}
    for (way, got), real in zip(seen.items(), counted):
        check(got and abs(got - real) < real / 10, f"{way}: {got} shown, the kernel counted {real}")
        check(value("vpn_transfer_bytes_total", direction=way, leg="local") is None, "traffic to a gateway, and there is none")
    blocked = value("vpn_dns_blocked_total")
    check(round(blocked, 1) == asked, f"{blocked} blocked names shown, {asked} asked")
    disconnect()
    return f"received {seen['rx']} shown and {counted[0]} counted, sent {seen['tx']} and {counted[1]}, {asked} of {asked} blocked names, nothing for a gateway that is not there"


def the_service_calls_nobody(line):
    """The programs of the service send nothing past the tunnel by themselves, off and connected."""
    count = lambda: [int(n) for n in re.findall(r"counter packets (\d+)", sh(PC, "nft list table inet cvcount").stdout)]
    connect("strict")
    disconnect()
    # Behind the guard, because the service sends it a packet now and then to see
    # whether it is dropped. The tunnel itself is the one thing that may leave.
    sh(PC, """nft -f - <<'X'
table inet cvcount {
  chain out {
    type filter hook postrouting priority 1100; policy accept;
    oifname "eth0" ip daddr 203.0.113.1 udp dport 51820 accept
    oifname "eth0" meta skuid { 0, "cavevpn-dns" } counter
    oifname "eth0" meta skuid 1000 counter
  }
}
X""")
    try:
        time.sleep(40)
        ours, others = count()
        check(others > 0, "nothing was counted, so this proves nothing")
        check(ours == 0, f"{ours} packets while it is off")
        connect("strict")
        at = count()[0]
        time.sleep(65)  # two regular checks
        more = count()[0] - at
        check(more == 0, f"{more} packets past the tunnel while it is connected")
    finally:
        sh(PC, "nft delete table inet cvcount", ok=False)
    disconnect()
    return f"0 packets in 40 s off and in 65 s connected, while ordinary programs sent {others}"


SCENARIOS = [connects, exit_loses_ipv6, local_filters, own_unbound, filters_with_tunnel, two_profiles_two_answers, resolver_dies, agent_dies, guard_lost_while_away, rule_stays_home, wifi_without_a_name, provider_gone, provider_lies, program_with_its_own_dns, nothing_is_told, change_is_undone, port_taken, dns_neighbour, measures, console_tool, the_numbers_are_true, the_service_calls_nobody]


def prepare():
    for box in EXITS.values():
        # A scenario takes the tunnel of an exit down and up again. Without this
        # the exit would come back without its IPv6 address.
        sh(box, "sysctl -qw net.ipv6.conf.wg0.keep_addr_on_down=1")
    ids = {e["label"] for e in ask("exits.list")["items"]}
    for n in EXITS:
        if f"Exit {n}" not in ids:
            add_exit(n)
    ask("resolver.setUpstream", {"resolverId": "quad9-secured"})
    have = {p["profileId"] for p in ask("profiles.list")["items"]}
    for name, change in {"strict": {}, "both": {"dnsPolicy": "local-filter"},
                         "filters": {"routingMode": "LOCAL_FILTER", "dnsPolicy": "local-filter", "failureMode": "manual"}}.items():
        if name not in have:
            add_profile(name, **change)


def test(only):
    prepare()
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
            ask("run", "connection.disconnect", {})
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
    # The copy with the other root key has to follow the source.
    overlay_root({}, (WORK / "images" / "dns" / "anchor").read_text().strip())
    go_build(("cavevpn-agent", "./cmd/cavevpn-agent"), ("ask", "./tools/lab-engine/ask"))
    shutil.copy(ROOT / "cmd/cavevpn-agent/cavevpn-agent.service", WORK / "bin")
    install()


if __name__ == "__main__":
    main()
