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
"""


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
    subprocess.run(["docker", "run", "--rm", "--network", "none", "--name", "cveng-keys", "-v", f"{d}:/w", "-w", "/w", "cveng-go:dev", "sh", "-ec",
                    "k=$(ldns-keygen -k -a ECDSAP256SHA256 .); ldns-signzone -f root.signed root $k; mv $k.ds anchor; "
                    "openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout key.pem -out cert.pem -days 30 "
                    "-subj '/CN=lab authority' -addext 'subjectAltName=DNS:dns.quad9.net' 2>/dev/null; chmod 644 *.pem"], check=True)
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
    (WORK / "src").mkdir()
    (WORK / "bin").mkdir()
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
    # The image has no list of authorities, so this one is the whole list.
    sh(PC, "mkdir -p /etc/ssl/certs /usr/lib/ssl && cp /opt/images/dns/cert.pem /etc/ssl/certs/ca-certificates.crt && cp /opt/images/dns/cert.pem /usr/lib/ssl/cert.pem")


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


def agent_dies(line):
    """The agent is killed while it filters names behind the exit."""
    connect("both")
    line.reset(1)
    old = pid()
    sh(PC, f"kill -9 {old}")
    began = time.monotonic()
    until("the next agent", lambda: pid() not in (0, old), 20)
    until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 20)
    ask("until", "EXIT_ACTIVE")
    took = time.monotonic() - began
    names_are_filtered()
    traffic()
    line.no_leak()
    n = sh(PC, "pgrep -c -u cavevpn-dns").stdout.strip()
    check(n == "2", f"{n} programs of the resolver run")
    disconnect()
    return f"protected again after {took:.2f} s, 0 leaks"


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


SCENARIOS = [connects, exit_loses_ipv6, local_filters, own_unbound, filters_with_tunnel, resolver_dies, agent_dies, guard_lost_while_away, rule_stays_home, wifi_without_a_name, provider_gone, port_taken, dns_neighbour, measures, console_tool]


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
