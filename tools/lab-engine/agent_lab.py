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
import threading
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
address.site.lab. 3600 IN A 198.51.100.10
address.site.lab. 3600 IN AAAA 2001:db8:100::10
exit2.site.lab. 3600 IN A 203.0.113.2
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
                    + cert.format("", "dns.quad9.net") + cert.format("2", "dns.somebody.test") + cert.format("3", "address.site.lab,DNS:address.ok.test,IP:198.51.100.10")
                    # Docker on Linux leaves them to root, and then nobody else can copy or delete them.
                    + f"chmod 644 *.pem; chown -R {os.getuid()}:{os.getgid()} ."], check=True)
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
             ("cavevpn-agent", "./cmd/cavevpn-agent"), ("ask", "./tools/lab-engine/ask"), ("web", "./tools/lab-engine/web"))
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
    # The image has no list of authorities, so these three are the whole list.
    sh(PC, "mkdir -p /etc/ssl/certs /usr/lib/ssl && cat /opt/images/dns/cert.pem /opt/images/dns/cert2.pem /opt/images/dns/cert3.pem | tee /etc/ssl/certs/ca-certificates.crt > /usr/lib/ssl/cert.pem")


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


ENDPOINTS = {}  # of the exits that were added in this run


def exit_file(n, at="", host=2):
    """Somebody runs a WireGuard server and hands over its file."""
    net, net6 = f"10.81.20{n}", f"fd81:0:20{n}:"
    keys = sh(EXITS[n], "wg genkey | tee /dev/stderr | wg pubkey")
    private, public = keys.stderr.strip(), keys.stdout.strip()
    sh(EXITS[n], f"wg set wg0 peer {public} allowed-ips {net}.{host}/32,{net6}:{host}/128")
    server = sh(EXITS[n], "cat /tmp/pub").stdout.strip()
    return (f"[Interface]\nPrivateKey = {private}\nAddress = {net}.{host}/32, {net6}:{host}/128\nDNS = {net}.1, {net6}:1\n"
            f"[Peer]\nPublicKey = {server}\nEndpoint = {at or f'203.0.113.{n}'}:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 15\n")


def add_exit(n, label="", at="", host=2):
    d = ask("exits.inspect", {"format": "wireguard", "content": exit_file(n, at, host)})
    id_ = ask("exits.save", {"handle": d["handle"], "label": label or f"Exit {n}", "locationId": None, "locationKind": "unknown", "costNote": None})["exitId"]
    ENDPOINTS[id_] = f"203.0.113.{n}:51820"
    return id_


def add_profile(name, user="1000", **change):
    p = {"profileId": name, "displayName": name, "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": "strict", "preferredExitId": None,
         "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0,
         "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}, **change}
    ask("profiles.save", {"profile": p}, user=user)


def connect(profile="strict", exit=None):
    """Without a number the service chooses one of the exits."""
    o = ask("run", "connection.connect", {"profileId": profile, **({"exitId": exit_id(exit)} if exit else {})})
    check(o["result"] == "ok", f"connecting ended with {o}")
    return ask("until", "EXIT_ACTIVE")


def guard_rules():
    """The guard without the numbers that count on."""
    return re.sub(r"packets \d+ bytes \d+", "", sh(PC, "nft list table inet cavevpn").stdout)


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
        """Starts a new count. Without a number the service is free to choose one of our exits, and no_leak() asks it which one it took."""
        self.free = not exits
        allow = " ".join(f"203.0.113.{n}:51820" for n in exits or (1, 2))
        sh(ISP, f"{CV} ask reset {self.mac} {allow}")

    def report(self):
        time.sleep(0.15)
        r = json.loads(sh(ISP, f"{CV} ask report").stdout)
        check(sum(r["Refused"].values()) == r["Leaks"] and sum(r["Carried"].values()) == r["Transport"], f"the list of places is not complete: {r}")
        return r

    def told(self, r):
        """Everything that is needed to judge a frame that should not be there: where all of them went, and what the service says."""
        try:
            s, all_ = ask("core.snapshot"), ask("exits.list")["items"]
            says = f"the service says {s['state']} {s['reasonCode']}, active {endpoint(s['activeExitId'])}, asked for {endpoint(s['requestedExitId'])}, exits " + str(
                {e["label"]: f"{endpoint(e['exitId'])} {e['health']}" for e in all_})
        except Exception as e:
            says = f"the service says nothing: {e}"
        return f"{r['Leaks']} of {r['Frames']} frames refused: {r['Refused']}; carried: {r['Carried']}; {says}; first ones {r['Samples'][:3]}"

    def no_leak(self):
        r = self.report()
        check(r["Leaks"] == 0, self.told(r))
        if self.free:
            # An exit of our own that is not the one in use is as wrong as any other place.
            s = ask("core.snapshot")
            one = endpoint(s["activeExitId"] or s["requestedExitId"])
            check(one and set(r["Carried"]) <= {f"udp {one} WireGuard"}, f"something went to another exit: {self.told(r)}")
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


def started_again(old):
    """The new process has a number before it listens, so the number alone is too early."""
    return pid() not in (0, old) and sh(PC, "systemctl is-active cavevpn-agent", ok=False).stdout.strip() == "active"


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


def less_protection_is_not_kept(line):
    """Somebody tries a profile that is not strict and takes that back. There is no way to the exit just then."""
    profile = lambda: next(p for p in ask("profiles.list")["items"] if p["profileId"] == "tried")  # noqa: E731
    boot = lambda: sh(PC, "ls /var/lib/cavevpn/guard 2>/dev/null | grep -v key", ok=False).stdout.strip() != ""  # noqa: E731
    add_profile("tried", preferredExitId=exit_id(1), allowedExitIds=[exit_id(1)])
    try:
        connect("tried")
        v = ask("policy.preview", {"kind": "profile", "profile": {**profile(), "failureMode": "manual"}})
        o = ask("run", "policy.apply", {"changeId": v["changeId"], "draftHash": v["draftHash"]})
        ask("until", "EXIT_ACTIVE")
        check(profile()["failureMode"] == "manual" and not boot(), f"the change is not there: {o}")
        sh(PC, "ip route add unreachable 203.0.113.1")
        line.reset(1)
        ask("run", "policy.rollback", {"changeId": v["changeId"]})
        check(profile()["failureMode"] == "strict", "it was not taken back")
        until("a decision", lambda: says().startswith("BLOCKED"), 60)
        check(boot(), "the profile says strict, and the next start of the computer would be open")
        r = line.report()
        check(r["Leaks"] == 0, line.told(r))
        nothing_passes(line, "taken back without a way to the exit")
        sh(PC, "ip route del unreachable 203.0.113.1")
        until("the connection", lambda: says() == "EXIT_ACTIVE", 120)
        check(boot(), "connected again, and not with the strict guard")
        line.reset(1)
        traffic()
        line.no_leak()
    finally:
        sh(PC, "ip route del unreachable 203.0.113.1", ok=False)
        disconnect()
        ask("profiles.remove", {"profileId": "tried"})
    return "closed until the way was back, then connected with the strict guard, 0 leaks"


def the_last_network_is_forgotten(line):
    """A device at home is allowed. On the way to another network somebody asks for an exit that cannot be reached."""
    listen = subprocess.Popen(["docker", "exec", ISP, "sh", "-c", f". /etc/lab/links; for l in $LAN $LAN2; do ip addr add {NAS}/32 dev $l; done; "
                               "echo $$ > /tmp/nas; while :; do nc -l -p 8445 </dev/null >/dev/null; done"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    sh(EXITS[1], f"ip route add unreachable {NAS}")
    sh(PC, f"""cd /etc/systemd/network; sed s/eth0/eth1/ 10-eth0.network > 11-eth1.network
               for f in 10-eth0 11-eth1; do mkdir -p $f.network.d; printf '[Network]\nAddress={AT_HOME}/24\n' > $f.network.d/home.conf; done""")
    over, asked = threading.Event(), []

    def busy():
        while not over.is_set():
            with contextlib.suppress(Refused):
                ask("connection.switch", {"exitId": exit_id(2)})
                asked.append(time.monotonic())
            time.sleep(0.05)

    programs = threading.Thread(target=busy)
    try:
        plug_in("eth0")
        until("the device at home", reaches_nas, 10)
        connect(exit=1)
        allow_nas()
        home = own_rules()[0]["networkId"]
        until("the way to the device at home", reaches_nas, 15)
        check(NAS in guard_rules(), "the guard does not name the device, so this proves nothing")
        sh(PC, "ip route add unreachable 203.0.113.2")
        programs.start()
        plug_in("eth1")
        until("the other network", lambda: any(n["current"] and n["networkId"] != home for n in ask("networks.list")["items"]), 20)
        time.sleep(3)
        over.set()
        programs.join()
        check(asked, "nobody asked for the other exit, so this proves nothing")
        until("the connection", lambda: says() == "EXIT_ACTIVE", 120)
        check(NAS not in guard_rules() and not reaches_nas(), f"the device of the other network can be reached: {guard_rules()[-600:]}")
        plug_in("eth0")
        until("the way to the device at home again", reaches_nas, 90)
        ask("until", "EXIT_ACTIVE")
        line.reset(1)
        traffic()
        line.no_leak()
    finally:
        over.set()
        if programs.ident:
            programs.join()
        sh(PC, "ip route del unreachable 203.0.113.2", ok=False)
        for r in own_rules():
            forget_nas(r["ruleId"])
        disconnect()
        sh(ISP, f"kill $(cat /tmp/nas); killall nc; . /etc/lab/links; ip route del {AT_HOME}/32; for l in $LAN $LAN2; do ip addr del {NAS}/32 dev $l; done", ok=False)
        listen.wait(10)
        sh(EXITS[1], f"ip route del unreachable {NAS}", ok=False)
        sh(PC, "cd /etc/systemd/network; rm -rf 11-eth1.network *.network.d; networkctl reload; ip link set eth1 down; networkctl up eth0", ok=False)
        until("the usual network", lambda: "dev eth0" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)
    return f"asked {len(asked)} times for an exit without a way during the move, the same address on the other network stays out of reach"


def the_record_is_gone(line):
    """The file with what was changed is missing. Whoever disconnects gets the network back, and not only the word "off"."""
    add_profile("own-choice", failureMode="manual")
    try:
        for profile in ("strict", "own-choice"):
            connect(profile)
            sh(PC, "systemctl stop cavevpn-agent; test -s /var/lib/cavevpn/agent/journal; rm /var/lib/cavevpn/agent/journal; systemctl start cavevpn-agent")
            until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 20)
            until("a word about it", lambda: says() == "ERROR RECOVERY_RECORD_MISSING", 20)
            check(ours_left() != "", "it was taken away without a question")
            line.reset()
            traffic()
            r = line.report()
            check(r["Leaks"] == 0, line.told(r))
            disconnect()
            check(ours_left() == "", f"{profile}: it says off, and this is left: {ours_left()}")
            check(seen_as() not in (None, "203.0.113.1", "203.0.113.2"), f"{profile}: after disconnecting seen as {seen_as()}")
            connect(profile)  # with a new record
            disconnect()
    finally:
        ask("profiles.remove", {"profileId": "own-choice"})
    return "the guard stays until the person decides, disconnecting leaves nothing behind and opens the network, connecting works again"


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
        # A profile can open the whole network at home. The exit has an address in 10.0.0.0/8 itself.
        here = next(n["networkId"] for n in ask("networks.list")["items"] if n["current"])
        add_profile("neighbours", lanAccess=True, autoConnect={"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [here], "onlyOnAcPower": False})
        connect("neighbours")
        until("the whole network at home", reaches_nas, 15)
        check("192.168.0.0/16" in guard_rules() and "10.0.0.0/8" not in guard_rules(), f"the guard is {guard_rules()[-600:]}")
        line.reset(1)
        traffic()
        line.no_leak()
        disconnect()
    finally:
        for r in own_rules():
            forget_nas(r["ruleId"])
        with contextlib.suppress(Refused):
            ask("profiles.remove", {"profileId": "neighbours"})
        sh(ISP, f"kill $(cat /tmp/nas); killall nc; . /etc/lab/links; ip route del {AT_HOME}/32; for l in $LAN $LAN2; do ip addr del {NAS}/32 dev $l; done", ok=False)
        listen.wait(10)
        sh(EXITS[1], f"ip route del unreachable {NAS}", ok=False)
        sh(PC, "cd /etc/systemd/network; rm -rf 11-eth1.network *.network.d; networkctl reload; ip link set eth1 down; networkctl up eth0", ok=False)
        until("the usual network", lambda: "dev eth0" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)
    disconnect()
    return f"a rule from home opens nothing on another network, works again {took:.1f} s after coming home, and closes when it is taken back; a profile opens the whole network at home beside the tunnel"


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


WEB = "/opt/cvlab/web"
AWAY = "198.51.100.77"  # where a server of its own says that every name is


@contextlib.contextmanager
def web(box, *args):
    """One of the services of tools/lab-engine/web, for as long as a scenario needs it."""
    out = f"/tmp/web-{args[0]}.txt"
    subprocess.run(["docker", "exec", "-d", box, "bash", "-c", f"exec {WEB} {' '.join(args)} > {out} 2>&1"], check=True)
    port = args[1].rsplit(":", 1)[1]
    try:
        until(f"the {args[0]} service", lambda: sh(box, f"netstat -ltn 2>/dev/null | grep -q ':{port} ' || ss -ltn | grep -q ':{port} '", ok=False).returncode == 0, 10)
        yield lambda: sh(box, f"cat {out}").stdout.split()
    finally:
        sh(box, f"pkill -f '^{WEB} {args[0]}'", ok=False)


def program_with_its_own_dns(line):
    """A program brings DNS over HTTPS of its own, as browsers can. curl is a real client of that.

    Two things are told apart. The tunnel: everything the program sends stays in it. The categories: they do not cover the
    program, and the same computer still has them for everybody else.
    """
    own = "curl -sv -m 6 --doh-url https://198.51.100.10/dns-query --doh-insecure http://ads.doubleclick.net/ -o /dev/null 2>&1"
    with web("cveng-inet", "doh", "198.51.100.10:443", "/tmp/dns/cert.pem", "/tmp/dns/key.pem", AWAY) as asked:
        s = connect("both")
        line.reset(1)
        names_are_filtered()
        r = sh(PC, own, ok=False, user="1000").stdout
        # The categories.
        check(f"Trying {AWAY}:80" in r, f"the program did not get the answer of its own server: {r[-400:]}")
        check("ads.doubleclick.net." in asked(), f"its server was asked {asked()}")
        names_are_filtered()
        # The tunnel.
        report = line.no_leak()
        check(s["state"] == "EXIT_ACTIVE" and set(s["checks"].values()) == {"pass"} and "ads" in s["filtersActive"], f"it says {s}")
        # The usual port of encrypted DNS is closed to it, so this needs a server that hides among web pages.
        r = sh(PC, "timeout 3 bash -c '</dev/tcp/9.9.9.9/853'", ok=False, user="1000")
        check(r.returncode != 0, "a program reaches a DNS provider beside the filters")
        disconnect()
    return (f"tunnel: 0 leaks in {report['Frames']} packets, and its questions went through it too. "
            f"Categories: the program got {AWAY} for a blocked name, everybody else still gets nothing. Port 853 is closed to it")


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
    """What the session shows against what the kernel counted and what was really asked, from the first second on.

    No window is open, so the next regular reading comes 30 seconds after the first one. A number may come later than that when
    the computer is busy. What must not happen is that it never becomes right, so this waits, and says for how long.
    """
    def kernel():
        return [int(n) for n in sh(PC, "wg show cavevpn0 transfer").stdout.split()[1:3]]

    def shown():
        s = ask("metrics.summary", {"window": "session"})
        return lambda name, **labels: next(sum(p["value"] or 0 for p in i["points"]) if i["available"] else None for i in s["series"]
                                            if i["name"] == name and all(i["labels"].get(k) == v for k, v in labels.items()))

    connect("both")
    first = kernel()
    asked = 25
    # Straight to the resolver: a program may ask twice for the same name.
    sh(PC, f"for i in $(seq {asked}); do dig +tries=1 +short @127.0.77.1 doubleclick.net; done", user="1000")
    traffic(2)
    time.sleep(32)
    began = time.monotonic()
    while True:
        shown()  # whoever looks gets a new reading
        time.sleep(1)
        value, counted = shown(), [now - then for now, then in zip(kernel(), first)]
        seen = {way: value("vpn_transfer_bytes_total", direction=way, leg="exit") or 0 for way in ("rx", "tx")}
        blocked = value("vpn_dns_blocked_total") or 0
        wrong = [f"{way}: {got} shown, the kernel counted {real}" for (way, got), real in zip(seen.items(), counted) if abs(got - real) >= real / 10]
        if round(blocked, 1) != asked:
            wrong.append(f"{blocked} blocked names shown, {asked} asked")
        late = time.monotonic() - began
        if not wrong:
            break
        check(late < 65, f"after {late:.0f} s more: {', '.join(wrong)}")
    for way in seen:
        check(value("vpn_transfer_bytes_total", direction=way, leg="local") is None, "traffic to a gateway, and there is none")
    disconnect()
    return f"received {seen['rx']} shown and {counted[0]} counted, sent {seen['tx']} and {counted[1]}, {asked} of {asked} blocked names, right {32 + late:.0f} s after the traffic, nothing for a gateway that is not there"


def the_numbers_are_true_on_a_busy_computer(line):
    """The same while the service gets a tenth of one processor, so that every reading comes late."""
    slow = "systemctl set-property --runtime cavevpn-agent.service CPUQuota="
    sh(PC, slow + "10%")
    try:
        return the_numbers_are_true(line)
    finally:
        sh(PC, slow)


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


def journal(since):
    return subprocess.run(["docker", "exec", PC, "journalctl", "--no-pager", "-o", "export", f"--since=@{int(since)}"], capture_output=True, timeout=60).stdout


def files():
    return subprocess.run(["docker", "exec", PC, "bash", "-c", "tar cf - /var/lib/cavevpn /run/cavevpn /tmp /var/crash /var/lib/systemd/coredump 2>/dev/null"], capture_output=True, timeout=60).stdout


def a_refused_file_is_not_told(line):
    """Files with mistakes. The answer names the line and the reason, and no line of them is in the log or in a file."""
    began = time.time()
    marks = {name: f"canary-{name}-7f3a" for name in ("command", "host", "key", "comment", "section", "outsider")}
    good = "[Interface]\nPrivateKey = {key}\nAddress = 10.9.9.2/32\n{more}[Peer]\nPublicKey = {key2}\nEndpoint = {host}:51820\nAllowedIPs = 0.0.0.0/0\n"
    key = lambda n: base64.b64encode(bytes([n]) * 32).decode()
    files_ = {
        "a command": good.format(key=key(7), key2=key(8), host="203.0.113.1", more=f"PostUp = curl {marks['command']}\n"),
        "a broken key": good.format(key=marks["key"], key2=key(8), host="203.0.113.1", more=""),
        "an unknown line": good.format(key=key(7), key2=key(8), host=marks["host"] + ".example", more=f"# {marks['comment']}\nSurprise = {marks['comment']}\n"),
        "an unknown part": f"[{marks['section']}]\nA = 1\n",
    }
    reasons = []
    for name, text in files_.items():
        try:
            d = ask("exits.inspect", {"format": "wireguard", "content": text})
        except Refused as e:
            reasons.append(e.error.get("reasonCode"))
            answer = json.dumps(e.error)
        else:
            check(d["problems"], f"{name} is accepted: {d}")
            answer = json.dumps(d)
            reasons.append(d["problems"][0]["code"])
        check(not any(m in answer for m in marks.values()) and key(7) not in answer, f"{name}: the answer repeats the file: {answer}")
    # Somebody who may not talk to the service at all.
    r = sh(PC, f"python3 -c \"import socket; s=socket.socket(socket.AF_UNIX); s.connect('/run/cavevpn/agent.sock'); s.sendall(b'{marks['outsider']}\\n'); print(s.recv(4096))\"", ok=False, user="65534")
    check(marks["outsider"] not in r.stdout, "the answer repeats what a stranger sent")
    time.sleep(1)
    log, disk = journal(began - 1), files()
    check(len(disk) > 10000, "there are no files, so this proves nothing")
    for where, b in {"the log": log, "a file": disk}.items():
        for m in [*marks.values(), key(7), bytes([7] * 32)]:
            check((m if isinstance(m, bytes) else m.encode()) not in b, f"{m} is in {where}")
    return f"{len(files_)} files refused ({', '.join(reasons)}), no line of them in {len(log) >> 10} KiB of log and {len(disk) >> 10} KiB of files"


def broken_agent(name, **more):
    """The product with a fault in the function that gets the key of an exit, and with other files changed when a control needs that."""
    src = ROOT / "internal/engine/daemon/network.go"
    head = "func Handshake(ctx context.Context, s exits.Spec, at netip.AddrPort) (time.Duration, error) {\n"
    check(src.read_text().count(head) == 1, "the function with the key looks different now")
    files_ = {src: src.read_text().replace(head, head + "\tvar broken *int\n\t*broken = len(s.PrivateKey)\n"), **{ROOT / k: v for k, v in more.items()}}
    overlay = json.loads((WORK / "overlay.json").read_text())["Replace"]
    for i, (path, text) in enumerate(files_.items()):
        to = WORK / "src" / f"{name}_{i}.go"
        to.write_text(text)
        overlay[str(path)] = str(to)
    (WORK / f"overlay-{name}.json").write_text(json.dumps({"Replace": overlay}))
    env = {**os.environ, "GOOS": "linux", "GOARCH": sh(PC, "dpkg --print-architecture").stdout.strip(), "CGO_ENABLED": "0"}
    subprocess.run(["go", "build", "-trimpath", "-overlay", str(WORK / f"overlay-{name}.json"), "-o", str(WORK / f"bin/cavevpn-agent-{name}"), "./cmd/cavevpn-agent"],
                   cwd=ROOT, env=env, check=True)


def a_crash_tells_nothing(line):
    """The service breaks while it holds keys. What gets to the log and to files?

    First from outside, with the signals of a crash. Then with a fault inside a function that is called with a key: this one
    binary differs from the product by that one line. The same fault without our own report shows that the search finds a key.
    A fault inside Go's runtime is not covered: its report cannot be turned off.
    """
    broken_agent("broken")
    broken_agent("loud", **{"internal/crash/crash.go": "package crash\n\nfunc Report() {}\nfunc Signals() {}\n"})
    program, setting = "/usr/libexec/cavevpn/cavevpn-agent", "/run/systemd/system/cavevpn-agent.service.d"
    began, signals = time.time(), ("QUIT", "ABRT", "SEGV")
    connect("both")
    raw = base64.b64decode(sh(PC, "wg show cavevpn0 private-key").stdout)
    for signal in signals:
        old = pid()
        sh(PC, f"kill -{signal} {old}")
        until("a new service", lambda: started_again(old), 20)
        ask("until", "EXIT_ACTIVE")
    disconnect()

    def breaks(variant):
        """What the log gets when this variant is asked to measure Exit 1."""
        sh(PC, f"systemctl stop cavevpn-agent; install -m 755 /opt/cvlab/cavevpn-agent-{variant} {program}; systemctl start cavevpn-agent")
        old, at = pid(), time.time()
        with contextlib.suppress(Failed):
            ask("exits.measure", {"exitIds": [exit_id(1)]})  # the one whose key is looked for
        until("a new service", lambda: started_again(old), 20)
        return journal(at - 1)

    # As text, as bytes, and the way Go prints the arguments of a function.
    key = [raw, base64.b64encode(raw), raw.hex().encode(), *(", ".join(f"0x{b:x}" for b in raw[i:i + 3]).encode() for i in range(30)),
           *(f"0x{int.from_bytes(raw[i:i + 8], 'little'):x}".encode() for i in range(0, 32, 8))]
    try:
        breaks("broken")
        log = journal(began - 1)  # all of it, from the first signal on
        sh(PC, f"mkdir -p {setting}; printf '[Service]\nEnvironment=GOTRACEBACK=single\n' > {setting}/loud.conf; systemctl daemon-reload")
        loud = breaks("loud")
    finally:
        sh(PC, f"rm -rf {setting}; systemctl daemon-reload; systemctl stop cavevpn-agent; install -m 755 /opt/cvlab/cavevpn-agent {program}; systemctl reset-failed cavevpn-agent; systemctl start cavevpn-agent")
    until("the service", lambda: ask("core.snapshot")["state"] == "OFF", 20)
    check(b"goroutine " in loud and any(k in loud for k in key), "the control shows no key, so this proves nothing")
    check(b"daemon.Handshake:" in log and all(f"ended by a signal: {s}".encode() in log for s in ("quit", "aborted", "segmentation fault")), "the log does not say what happened")
    for w in [*key, b"goroutine ", b"Exit 1", b"Exit 2", b"203.0.113."]:
        check(w not in log, f"{w[:12]!r} is in the log")
    disk = files()
    check(len(disk) > 10000, "there are no files, so this proves nothing")
    check(not any(k in disk for k in key[:3]), "a key is in a file")
    left = sh(PC, "find / -xdev \\( -name 'core' -o -name 'core.*' -o -name '*cavevpn*crash*' \\) -type f -size +100k 2>/dev/null", ok=False).stdout.split()
    check(not left, f"the memory of the service is on the disk: {left}")
    return (f"{len(signals)} signals and a fault with a key in its hands: the log names the function and holds no key, name or address ({len(log) >> 10} KiB). "
            f"Without our own report the same fault prints part of the key. No key in {len(disk) >> 10} KiB of files, no core")


def endpoint(id_):
    """Where the tunnel to an exit goes. Every exit of the lab is one of two computers."""
    if id_ is None:
        return None
    label = next((e["label"] for e in ask("exits.list")["items"] if e["exitId"] == id_), None)
    return ENDPOINTS.get(id_) or (f"203.0.113.{label[5:]}:51820" if label and label.startswith("Exit ") else f"unknown exit {label}")


def exit_id(n):
    return next(e["exitId"] for e in ask("exits.list")["items"] if e["label"] == f"Exit {n}")


def says():
    s = ask("core.snapshot")
    return " ".join(filter(None, (s["state"], s["reasonCode"])))


def nothing_passes(line, when):
    line.reset(1)
    traffic(2)
    r = line.report()
    check(r["Leaks"] == 0, f"{when}: {r['Leaks']} packets leaked: {r['ByKind']} {r['Samples'][:6]}")
    check(seen_as() is None, f"{when}: applications reach the Internet as {seen_as()}, and it says {says()}")


def a_wrong_address_stays_closed(line):
    """The service that names the address of the exit names another one, and then says nothing any more.

    It is over when the right one is seen again, or when the person accepts what was seen. That is tried with names from local
    filters and with names from the exit, because the service has to find the address service while everything else is held back.
    """
    wrong, x, name = "203.0.113.66", exit_id(1), ""  # the provider and the exit know the service by different names
    answer = lambda what: sh("cveng-inet", f"echo '{what}' > /tmp/address")
    service = lambda on: ask("preferences.patch", {"exitIpVerifierUrl": f"https://{name}:8443/" if on else None})
    status = lambda: ask("core.snapshot")["exitIp"]["status"]
    asked = lambda want: ask("health.run", {"checks": ["exitIp"], "revealExitIp": False}) and says() == want
    good = lambda: says() == "EXIT_ACTIVE" and status() == "verified"
    took = {}
    answer("")
    with web("cveng-inet", "address", "[::]:8443", "/tmp/dns/cert3.pem", "/tmp/dns/key3.pem", "/tmp/address"):
        try:
            for profile, names, name in ("both", "local filters", "address.site.lab"), ("strict", "the exit", "address.ok.test"):
                service(True)
                ask("run", "connection.connect", {"profileId": profile, "exitId": x})
                until(f"an address with names from {names}", lambda: status() in ("observed", "verified"), 70)
                if status() == "observed":
                    ask("exits.confirmIp", {"exitId": x})
                until("the right address", good, 30)
                check(seen_as() == "203.0.113.1", f"it says {says()}, seen as {seen_as()}")

                answer(wrong)
                began = time.monotonic()
                until("a closed connection", lambda: asked("BLOCKED EXIT_MISMATCH"), 40)
                took[f"closed with names from {names}"] = time.monotonic() - began
                nothing_passes(line, "wrong address")
                # Nobody presses anything. The right address comes back, and the agent sees it.
                answer("")
                began = time.monotonic()
                until("the connection by itself", good, 400)
                took[f"open again with names from {names}"] = time.monotonic() - began
                check(seen_as() == "203.0.113.1", f"it says {says()}, seen as {seen_as()}")

                answer(wrong)
                until("a closed connection", lambda: asked("BLOCKED EXIT_MISMATCH"), 40)
                answer("silent")
                sh(PC, "kill -9 $(systemctl show -p MainPID --value cavevpn-agent)")
                until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 30)
                until("a decision", lambda: says() == "BLOCKED EXIT_MISMATCH", 40)
                time.sleep(20)
                check(says() == "BLOCKED EXIT_MISMATCH", f"after silence and a restart it says {says()}")
                nothing_passes(line, "after a restart")
                check(sh(PC, f"grep -rlaF {wrong} /var/lib/cavevpn /run/cavevpn", ok=False).stdout == "", "the address can be read in a file")

                service(False)
                shown = ask("health.run", {"checks": ["exitIp"], "revealExitIp": True})["exitIpV4"]
                check(shown == wrong, f"the person is shown {shown}")
                ask("exits.confirmIp", {"exitId": x})
                until("the accepted connection", lambda: says() == "EXIT_ACTIVE", 60)
                check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")

                # Now the true one is the wrong one, and it is accepted the same way.
                answer("")
                service(True)
                until("the other answer", lambda: asked("BLOCKED EXIT_MISMATCH"), 40)
                ask("exits.confirmIp", {"exitId": x})
                until("the right address again", good, 60)
                disconnect()
        finally:
            service(False)
            disconnect()
    return ", ".join(f"{k} after {v:.0f} s" for k, v in took.items()) + ", closed through silence and a kill, shown and accepted with the service off, 0 leaks"


def away_from_a_wrong_exit_by_name(line):
    """While a wrong address holds everything back, the person goes to another exit. It is known by name and was never used."""
    x, other = exit_id(1), add_exit(2, "By name", "exit2.site.lab", 3)
    sh("cveng-inet", "echo '' > /tmp/address")
    with web("cveng-inet", "address", "[::]:8443", "/tmp/dns/cert3.pem", "/tmp/dns/key3.pem", "/tmp/address"):
        try:
            ask("preferences.patch", {"exitIpVerifierUrl": "https://address.site.lab:8443/"})
            ask("run", "connection.connect", {"profileId": "both", "exitId": x})
            status = lambda: ask("core.snapshot")["exitIp"]["status"]
            until("an address", lambda: status() in ("observed", "verified"), 70)
            if status() == "observed":
                ask("exits.confirmIp", {"exitId": x})
            until("the right address", lambda: status() == "verified", 30)
            sh("cveng-inet", "echo '203.0.113.66' > /tmp/address")
            until("a closed connection", lambda: ask("health.run", {"checks": ["exitIp"], "revealExitIp": False}) and says() == "BLOCKED EXIT_MISMATCH", 40)
            check(address_of("exit2.site.lab") == "", "applications can look up names while they wait")
            line.reset(1, 2)  # the tunnels to both exits, and nothing else
            traffic(1)
            began = time.monotonic()
            o = ask("run", "connection.connect", {"profileId": "both", "exitId": other})
            check(o["result"] == "ok", f"connecting ended with {o}")
            took = time.monotonic() - began
            traffic(2)
            line.no_leak()
            check(seen_as() == "203.0.113.2", f"it says {says()}, seen as {seen_as()}")
            # A wrong answer is never forgotten by itself. The next scenarios want to use this exit again.
            sh("cveng-inet", "echo '' > /tmp/address")
            ask("run", "connection.connect", {"profileId": "both", "exitId": x})
            until("the right address of the first exit", lambda: says() == "EXIT_ACTIVE" and status() == "verified", 70)
        finally:
            ask("preferences.patch", {"exitIpVerifierUrl": None})
            disconnect()
            ask("exits.remove", {"exitId": other})
    return f"the other exit was found and connected after {took:.1f} s, without letting go in between, 0 leaks"


def a_strict_profile_connects_by_itself(line):
    """Nobody presses anything on an unknown Wi-Fi, and the exit cannot be reached at first."""
    add_profile("alone", autoConnect={"onLogin": False, "onUntrustedWifi": True, "trustedNetworkIds": [], "onlyOnAcPower": False})
    marked = set()

    def radio():
        """There is no radio here. In the files that the agent sees, the card has the mark of one."""
        card = sh(PC, "readlink -f /sys/class/net/eth0").stdout.strip()
        sh(PC, f"mkdir -p /run/radio/phy80211; cp {card}/type {card}/address {card}/ifindex /run/radio/; nsenter -t {pid()} -m mount --bind /run/radio {card}")
        marked.add(card)

    def join():
        sh(PC, "networkctl down eth0; sleep 1; networkctl up eth0")
        until("the network", lambda: "dev eth0" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)

    try:
        check(says() == "OFF", f"it says {says()}")
        sh(PC, "ip route add unreachable 203.0.113.1")
        radio()
        join()
        began = time.monotonic()
        until("a closed guard", lambda: says().startswith("BLOCKED"), 30)
        took = time.monotonic() - began
        time.sleep(5)
        said = says()
        check(said.startswith("BLOCKED"), f"it says {said}")
        nothing_passes(line, "no way to the exit")
        sh(PC, "kill -9 $(systemctl show -p MainPID --value cavevpn-agent)")
        until("the socket", lambda: sh(PC, "/opt/cvlab/ask core.snapshot", ok=False, user="1000").returncode == 0, 30)
        until("a decision", lambda: says().startswith("BLOCKED"), 30)
        nothing_passes(line, "after a restart of the agent")
        sh(PC, "ip route del unreachable 203.0.113.1")
        began = time.monotonic()
        until("the connection", lambda: says() == "EXIT_ACTIVE", 100)
        back = time.monotonic() - began
        check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
        line.reset(1)
        traffic()
        line.no_leak()
    finally:
        sh(PC, "ip route del unreachable 203.0.113.1", ok=False)
        for card in marked:
            sh(PC, f"nsenter -t {pid()} -m umount {card}", ok=False)
        disconnect()
        ask("profiles.remove", {"profileId": "alone"})
    return f"closed {took:.1f} s after joining with {said}, also after a kill, and connected {back:.0f} s after the exit could be reached, 0 leaks"


def a_pause_ends_without_a_way_to_the_exit(line):
    """A laptop wakes up without its network after a pause, and nobody is there. The profile is not a strict one."""
    add_profile("careful", failureMode="manual", preferredExitId=exit_id(1), allowedExitIds=[exit_id(1)])
    over, told = threading.Event(), []

    def busy():
        while not over.is_set():
            sh(PC, f"{CV} traffic -for 1s -card eth0 -router 10.81.10.254", ok=False)  # without a network it says that it could not try

    def pause():
        connect("careful")
        o = ask("run", "connection.pause", {"minutes": 5})
        check(o["result"] == "ok", f"the pause ended with {o}")

    def closed_until_connected(when, words, back):
        """From the moment that the pause is over until the exit answers again."""
        line.reset(1)
        time.sleep(20)
        said, guard = says(), sh(PC, "nft list table inet cavevpn", ok=False).stdout
        r = line.report()
        check(r["Leaks"] == 0, f"{when}: it says {said}, and {line.told(r)}")
        back()
        began = time.monotonic()
        until("the connection", lambda: says() == "EXIT_ACTIVE", 120)
        took = time.monotonic() - began
        r = line.no_leak()
        check(seen_as() == "203.0.113.1", f"{when}: seen as {seen_as()}")
        check(said in words and "drop" in guard, f"{when}: it says {said}, and the guard is {guard[-400:] or 'not there'}")
        told.append(f"{when}: {said}, connected {took:.0f} s after the way was back, 0 of {r['Frames']} frames outside")

    def no_way():
        pause()
        sh(PC, "ip route add unreachable 203.0.113.1")
        ask("connection.resume", {})
        until("the end of the pause", lambda: says() not in ("PAUSED", "CONNECTING"), 20)

    def network():
        sh(PC, "networkctl up eth0")
        until("the network", lambda: "dev eth0" in sh(PC, "ip -4 route show default", ok=False).stdout, 40)

    programs = threading.Thread(target=busy)
    try:
        programs.start()
        pause()
        line.reset(1)
        time.sleep(3)
        check(line.report()["Leaks"] > 0, "nothing went past the tunnel in the pause, so a count of 0 afterwards proves nothing")
        disconnect()

        no_way()
        closed_until_connected("ended by hand without a way to the exit", ("BLOCKED NO_NETWORK", "BLOCKED NO_ROUTE_TO_EXIT"),
                               lambda: sh(PC, "ip route del unreachable 203.0.113.1"))

        # The service ends during the pause, and the next one knows about it only from its journal.
        pause()
        sh(PC, "ip route add unreachable 203.0.113.1")
        old = pid()
        sh(PC, f"kill -9 {old}")
        until("the next service", lambda: started_again(old), 30)
        until("a decision", lambda: says().startswith("BLOCKED"), 30)
        closed_until_connected("killed in the pause without a way to the exit", ("BLOCKED NO_NETWORK", "BLOCKED NO_ROUTE_TO_EXIT"),
                               lambda: sh(PC, "ip route del unreachable 203.0.113.1"))

        # Without any network there is nothing to try the guard with, so the service neither says "blocked" nor raises an alarm.
        pause()
        sh(PC, "networkctl down eth0")
        until("the end of the pause", lambda: ask("core.snapshot")["state"] != "PAUSED", 320)
        closed_until_connected("run out without a network", ("CHECKING NO_NETWORK", "BLOCKED NO_NETWORK"), network)

        no_way()  # and now the person decides otherwise
        disconnect()
        check(seen_as() not in (None, "203.0.113.1", "203.0.113.2"), f"after disconnecting: seen as {seen_as()}")
    finally:
        over.set()
        programs.join()
        sh(PC, "ip route del unreachable 203.0.113.1", ok=False)
        network()
        disconnect()
        ask("profiles.remove", {"profileId": "careful"})
    return "; ".join(told) + "; open again after disconnecting"


def an_exit_that_never_answers(line):
    """The first connection to an exit that is off. Nothing was lost, so nobody says so, and it goes on when the exit is there."""
    sh(EXITS[1], "ip link set wg0 down")
    try:
        ask("connection.connect", {"profileId": "strict"})
        until("a closed guard", lambda: ask("core.snapshot")["checks"]["block"] == "pass", 20)
        line.reset(1)
        began, said = time.monotonic(), set()
        while True:
            s = ask("core.snapshot")
            said.add(f"{s['state']} {s['reasonCode']}")
            if s["operation"]["result"] != "pending":
                break
            check(time.monotonic() - began < 260, f"it never ends: {said}")
            time.sleep(0.5)
        took = time.monotonic() - began
        check(s["operation"]["reasonCode"] == "NO_HANDSHAKE" and s["state"] == "BLOCKED" and s["reasonCode"] == "NO_HANDSHAKE", f"{s['state']} {s['reasonCode']}, {s['operation']}")
        check(not any("LOST" in x for x in said), f"it says {said}")
        text = sh(PC, "cavevpn status --lang en", user="1000").stdout
        check("did not answer" in text and "itself" not in text and "lost" not in text, f"the terminal says {text}")
        traffic(1)
        time.sleep(30)
        check(ask("core.snapshot")["state"] == "BLOCKED", "it does not stay closed")
    finally:
        sh(EXITS[1], "ip link set wg0 up; ip -6 addr add fd81:0:201::1/64 dev wg0 nodad 2>/dev/null; true")
    # Nothing on this computer changes, and nobody presses anything.
    began = time.monotonic()
    ask("until", "EXIT_ACTIVE")
    back = time.monotonic() - began
    check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
    line.no_leak()
    disconnect()
    return f"given up after {took:.0f} s with BLOCKED NO_HANDSHAKE, never called lost, 0 leaks, and connected {back:.0f} s after the exit was there again"


def a_tunnel_is_taken_away(line):
    """Everything is closed because the exit is off. Then other programs delete the tunnel, or forget its DNS. When the exit is there again, it connects."""
    said = []
    for what, take in ("the tunnel deleted", "ip link del cavevpn0"), ("the rules and routes flushed", "ip rule flush; ip rule add pref 32766 lookup main; ip rule add pref 32767 lookup default"), ("systemd-resolved started again", "systemctl restart systemd-resolved"):
        sh(EXITS[1], "ip link set wg0 down")
        try:
            ask("connection.connect", {"profileId": "strict"})
            until("a closed guard", lambda: ask("core.snapshot")["checks"]["block"] == "pass", 20)
            line.reset(1)
            until("the end of the attempts", lambda: ask("core.snapshot")["operation"]["result"] != "pending", 210)
            sh(PC, take)
            traffic(1)
            check(ask("core.snapshot")["state"] == "BLOCKED", "it does not stay closed")
        finally:
            sh(EXITS[1], "ip link set wg0 up; ip -6 addr add fd81:0:201::1/64 dev wg0 nodad 2>/dev/null; true")
        began = time.monotonic()
        until("the connection", lambda: ask("core.snapshot")["state"] == "EXIT_ACTIVE", 130)  # two regular looks
        said.append(f"{what}: connected after {time.monotonic() - began:.0f} s")
        check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
        line.no_leak()
        disconnect()
    return ", ".join(said) + ", 0 leaks"


def an_exit_dies_behind_filters(line):
    """Names are answered through the exit. When it dies, the silent tunnel is the reason, and DNS is only what follows from it."""
    connect("both")
    line.reset(1)
    use = subprocess.Popen(["docker", "exec", "-u", "1000", PC, "ping", "-i", "0.5", "-w", "300", "198.51.100.10"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    said = []
    try:
        time.sleep(3)
        sh(EXITS[1], "ip link set wg0 down")
        began = time.monotonic()
        while time.monotonic() - began < 260:
            s = ask("core.snapshot")
            now = " ".join(filter(None, (s["state"], s["reasonCode"])))
            if not said or said[-1][0] != now:
                said.append((now, time.monotonic() - began))
            if now == "BLOCKED NO_HANDSHAKE" and s["operation"]["result"] != "pending":
                break
            time.sleep(0.2)
        traffic(1)
        line.no_leak()
    finally:
        sh(EXITS[1], "ip link set wg0 up; ip -6 addr add fd81:0:201::1/64 dev wg0 nodad 2>/dev/null; true")
        use.kill()
    words = [w for w, _ in said]
    when = dict(reversed(said))
    check(words[0] == "EXIT_ACTIVE" and words[1] == "CHECKING TUNNEL_SILENT", f"it began with {said}")
    check(not any("DNS" in w for w in words), f"DNS is blamed: {said}")
    check(any(w.endswith("TUNNEL_LOST") for w in words) and words[-1] == "BLOCKED NO_HANDSHAKE", f"it ended with {said}")
    ask("until", "EXIT_ACTIVE")
    disconnect()
    lost = next(t for w, t in said if w.endswith("TUNNEL_LOST"))
    return f"silence shown after {when['CHECKING TUNNEL_SILENT']:.0f} s, lost after {lost:.0f} s, given up after {said[-1][1]:.0f} s, DNS never blamed, 0 leaks, and connected again when the exit was back"


def two_people(line):
    """Two accounts of the computer use the service. Each has a place and a model of its own, and only the maker of a change answers it."""
    ann, bob = "1000", "1001"
    users = "/var/lib/cavevpn/agent/users"
    was = sh(PC, f"cat {users}").stdout
    try:
        ask("core.snapshot", user=bob)
        raise Failed("somebody who is not allowed gets an answer")
    except Refused:
        pass
    sh(PC, "/usr/libexec/cavevpn/cavevpn-agent allow 1001 && systemctl restart cavevpn-agent")
    try:
        until("the service", lambda: ask("core.snapshot")["state"] == "OFF", 20)
        own = lambda who: [ask("service.status", user=who)["preferences"][k] for k in ("homeLocationId", "localModelUrl")]
        ask("preferences.patch", {"homeLocationId": "gr-athens", "localModelUrl": "http://127.0.0.1:9"}, user=ann)
        check(own(bob) == [None, None] and own(ann) == ["gr-athens", "http://127.0.0.1:9"], f"{own(ann)} and {own(bob)}")
        add_profile("ours", failureMode="manual")
        add_profile("his", user=bob, failureMode="manual")
        connect("ours")
        line.reset(1)

        def change(who, name, **what):
            old = next(p for p in ask("profiles.list", user=who)["items"] if p["profileId"] == name)
            pv = ask("policy.preview", {"kind": "profile", "profile": {**old, **what}}, user=who)
            ask("policy.apply", {"changeId": pv["changeId"], "draftHash": pv["draftHash"]}, user=who)
            return pv["changeId"]

        def refused(command, payload, who):
            try:
                ask(command, payload, user=who)
            except Refused as e:
                return e.error["reasonCode"], (e.error.get("safeParams") or {}).get("reason")
            raise Failed(f"{command} works for {who}")
        waiting = lambda who: (ask("core.snapshot", user=who)["pendingConfirmation"] or {}).get("changeId")
        made = change(ann, "ours", failureMode="strict")
        until("the question", lambda: waiting(ann) == made, 20)
        check(waiting(bob) is None and waiting("0") == made, f"the others see {waiting(bob)} and {waiting('0')}")
        for command in ("policy.confirm", "policy.rollback"):
            check(refused(command, {"changeId": made}, bob)[0] == "NOT_FOUND", f"{command} says too much")
        try:
            change(bob, "his", failureMode="strict")
            raise Failed("a second change does not wait")
        except Refused as e:
            told = e.error
        check(told["safeParams"].get("reason") == "OTHER_CHANGE_WAITS" and set(told["safeParams"]) == {"reason", "expiresAt"}, f"{told}")
        ask("policy.confirm", {"changeId": made}, user=ann)
        check(refused("policy.rollback", {"changeId": made}, bob)[0] == "NOT_FOUND", "the other one takes it back later")
        check(ask("core.snapshot")["state"] == "EXIT_ACTIVE", "the connection did not stay")
        line.no_leak()
        disconnect()
    finally:
        if ask("core.snapshot")["state"] != "OFF":
            disconnect()
        sh(PC, f"cat > {users}.x <<'X'\n{was.rstrip()}\nX\ncat {users}.x > {users}; rm {users}.x; systemctl restart cavevpn-agent")
        until("the service", lambda: ask("core.snapshot")["state"] == "OFF", 20)
        ask("preferences.patch", {"homeLocationId": None, "localModelUrl": None})
        if any(p["profileId"] == "ours" for p in ask("profiles.list")["items"]):
            ask("profiles.remove", {"profileId": "ours"})
        ask("profiles.remove", {"profileId": "his"}, user="0")
    return "nobody sees the place or the model of the other, 3 answers to a change of somebody else are refused, a second change is told until when to wait and nothing more, 0 leaks"


def a_film_is_not_disturbed(line):
    """A film service refuses the exit, and the numbers of both exits change. Neither is a reason to change anything."""
    # Both exits count as equal for a profile without a choice, and it is Exit 1 that gets slow here.
    ask("run", "connection.connect", {"profileId": "film", "exitId": exit_id(1)})
    first = ask("until", "EXIT_ACTIVE")
    lookups = lambda m: max((p["value"] or 0) * 1000 for x in m["series"] if x["name"] == "vpn_dns_lookup_duration_seconds" and x["labels"].get("outcome") == "ok" for p in x["points"])
    before = lookups(ask("metrics.summary", {"window": "session"}))
    names = lambda: sh(PC, "resolvectl dns; resolvectl domain; cat /etc/resolv.conf").stdout
    was = guard_rules(), names(), ask("profiles.list")
    seen = set()
    line.reset(1)
    try:
        with web("cveng-inet", "video", "198.51.100.10:8080"):
            code = "curl -s -o /dev/null -m 5 -w '%{http_code}' http://198.51.100.10:8080/film"
            for _ in range(5):
                check(sh(PC, code, user="1000").stdout == "403", "the film service lets somebody in")
            # The exit in use gets slow and uneven, the other one stays fast.
            sh(EXITS[1], "tc qdisc replace dev eth0 root netem delay 250ms 80ms loss 2%")
            for n in range(6):
                time.sleep(12)
                s = ask("health.run", {"checks": ["tunnel", "dns", "egressV4", "block"]})["snapshot"]
                seen.add(" ".join(filter(None, (s["state"], s["reasonCode"]))))
                check(s["state"] in ("EXIT_ACTIVE", "DEGRADED"), f"{s['state']} {s['reasonCode']}")
                if n % 2:
                    check(sh(PC, code, user="1000").stdout == "403", "the film service answers something else")
            try:
                ask("exits.measure", {})
            except Refused as e:
                check(e.error["safeParams"].get("reason") == "GUARD_ACTIVE", str(e))
            else:
                raise Failed("other exits are measured beside a closed guard")
            now = ask("metrics.summary", {"window": "session"})
            slowest = lookups(now)
    finally:
        sh(EXITS[1], "tc qdisc del dev eth0 root", ok=False)
    s = ask("until", "EXIT_ACTIVE")
    for k in ("generation", "activeExitId", "activeProfileId", "revision"):
        check(s[k] == first[k], f"{k} is {s[k]} and was {first[k]}")
    for what, old, new in zip(("the guard", "the DNS", "the profiles"), was, (guard_rules(), names(), ask("profiles.list"))):
        check(old == new, f"{what} changed:\n{old}\n{new}")
    check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
    check(slowest > before + 200, f"the numbers did not change, {before:.0f} and {slowest:.0f} ms, so this proves nothing")
    check(now["latency"]["sampleCount"] == 0, f"a round trip that nobody measured: {now['latency']}")
    line.no_leak()
    disconnect()
    return f"refused 8 times, and a name took {slowest:.0f} ms instead of {before:.0f}, with {' and '.join(sorted(seen))}: the same exit, DNS, profile, guard and generation, 0 leaks"


@contextlib.contextmanager
def narrow(down, up, delay=10):
    """The line of this computer with a known rate in each direction, in Mbit/s, and a known round trip.

    The queue in front of it holds what passes in 50 ms, so a busy line answers later, as real ones do. Inside one computer
    packets travel as bundles of up to 64 KB that would pass with a single header, so both ends send them one by one.
    """
    shape = lambda rate: f"root netem delay {delay}ms rate {rate}mbit limit {int(rate * 1e6 * (delay + 50) / 1000 / 12000) + 10}"
    ends = PC, "cveng-inet"
    try:
        for box in ends:
            sh(box, "ip link set dev eth0 gso_max_segs 1")
        sh(ISP, f". /etc/lab/links; tc qdisc replace dev $LAN {shape(down)}")
        sh(PC, f"tc qdisc replace dev eth0 {shape(up)}")
        yield
    finally:
        sh(ISP, ". /etc/lab/links; tc qdisc del dev $LAN root", ok=False)
        sh(PC, "tc qdisc del dev eth0 root", ok=False)
        for box in ends:
            sh(box, "ip link set dev eth0 gso_max_segs 65535", ok=False)


def the_speed_is_true(line):
    """A line with known rates, measured without the VPN, through each exit and in a pause.

    The headers of every packet take their part of the line, so less than its rate is left for data. How much is computed from
    the sizes of the packets, and the result has to be within a tenth of that. It can never be more than the line has. curl
    moves a file over the same line just before, so that a line that is not what it should be is not blamed on the test. A ping
    does the same for the response.
    """
    mtu = lambda card: int(sh(PC, f"cat /sys/class/net/{card}/mtu").stdout)
    # IP and TCP inside, and what WireGuard puts around it. The rate counts the header of Ethernet too.
    share = lambda inside, around: (inside - 52) / (inside + around + 14)
    moved = lambda: [int(n) for n in sh(PC, "cat /sys/class/net/eth0/statistics/rx_bytes /sys/class/net/eth0/statistics/tx_bytes").stdout.split()]
    said = []

    def curl(what, rate):
        n = int(rate * 6 / 8)  # MB, so about six seconds
        url = "https://198.51.100.10:8444/backend/"
        how = f"-o /dev/null '{url}garbage.php?ckSize={n}'" if what == "download" else f"-T - -X POST {url}empty.php"
        r = sh(PC, f"head -c {n}M /dev/zero | curl -s -m 60 -w '%{{speed_{what}}}' {how}", user="1000")
        return float(r.stdout) * 8 / 1e6

    def ping():
        """The middle one of twenty round trips on the way that programs use now."""
        times = sorted(float(t) for t in re.findall(r"time=([\d.]+)", sh(PC, "ping -i 0.02 -c 20 198.51.100.10").stdout))
        return times[len(times) // 2]

    def measure(where, rates, part, way, by_hand=False):
        other = curl("download", rates[0]), curl("upload", rates[1])
        quiet = ping()
        before = moved()
        asked = len(who())
        if by_hand:
            r = json.loads(sh(PC, "cavevpn speed --json", user="1000", timeout=60).stdout)
        else:
            o = ask("run", "speed.run", {})
            check(o["result"] == "ok", f"{where}: the test ended with {o}")
            r = ask("speed.results")["results"][0]
        active = ask("core.snapshot")["activeExitId"]
        exit_ip = (endpoint(active) or "none:").split(":")[0]
        check(r["way"] == way and r["exitId"] == active and (active is not None) == (way == "tunnel") and r["reasonCode"] is None, f"{where}: {r}")
        for name, got, rate, seen in ("download", r["downMbps"], rates[0], other[0]), ("upload", r["upMbps"], rates[1], other[1]):
            # curl counts its own start, which is almost a second of six on the narrow line.
            check(rate * part * 0.85 < seen <= rate, f"{where}: the line is wrong, curl gets {seen:.1f} Mbps for the {name}, and the test says {got}")
            check(got <= rate and abs(got - rate * part) < rate * part / 10, f"{where}: {name} {got} Mbps on a line of {rate} Mbit/s, where {rate * part:.1f} is left for data")
        # Both directions have a delay of 10 ms. A busy computer adds to it, for a plain ping just as for the test.
        check(20 <= quiet < 35, f"{where}: the line is wrong, a ping takes {quiet:.2f} ms on a way of 20 ms, and the test says {r['idleMs']}")
        check(20 <= r["idleMs"] < quiet + 6, f"{where}: a response of {r['idleMs']} ms on a way of 20 ms, where a ping takes {quiet:.2f}")
        check(r["downLoadedMs"] > r["idleMs"] and r["upLoadedMs"] > r["idleMs"], f"{where}: a busy line answers as fast as a quiet one: {r}")
        real = sum(now - then for now, then in zip(moved(), before))
        check(r["bytesUsed"] <= real < r["bytesUsed"] * 1.3, f"{where}: {r['bytesUsed']} bytes shown, the card moved {real}")
        seen = set(who()[asked:])
        check(seen == {exit_ip} if way == "tunnel" else seen and not seen & {"203.0.113.1", "203.0.113.2"}, f"{where}: the server saw {seen}")
        said.append(f"{where} {r['downMbps']} and {r['upMbps']} Mbps on {rates[0]} and {rates[1]} (curl {other[0]:.2f} and {other[1]:.2f}), response {r['idleMs']} ms (ping {quiet:.2f})")

    add_profile("byhand", failureMode="manual")
    ask("preferences.patch", {"speedServer": {"kind": "librespeed", "url": "https://198.51.100.10:8444/backend/"}})
    try:
        with web("cveng-inet", "speed", "198.51.100.10:8444", "/tmp/dns/cert3.pem", "/tmp/dns/key3.pem") as who:
            plain = share(mtu("eth0"), 0)
            for rates in (80, 20), (12, 3):
                with narrow(*rates):
                    measure("without the VPN", rates, plain, "direct")
            for n in EXITS:
                connect("strict", n)
                inside = share(mtu("cavevpn0"), 60)
                line.reset(n)
                for rates in (80, 20), (12, 3):
                    with narrow(*rates):
                        measure(f"through Exit {n}", rates, inside, "tunnel", by_hand=rates == (12, 3))
                line.no_leak()
                disconnect()
            kept = {(r["way"], r["exitId"]) for r in ask("speed.results")["results"]}
            check({("direct", None), *(("tunnel", exit_id(n)) for n in EXITS)} <= kept, f"the results to compare are not all there: {kept}")
            connect("byhand")
            o = ask("run", "connection.pause", {"minutes": 5})
            check(o["result"] == "ok", f"the pause ended with {o}")
            with narrow(80, 20):
                measure("in a pause", (80, 20), plain, "direct")
                begun = ask("speed.run", {})
                time.sleep(6)
                ask("run", "connection.resume", {})
                end = until("the end of the test", lambda: (lambda o: o if o["result"] != "pending" else None)(ask("operations.get", {"operationId": begun["operationId"]})), 10)
                check(end["result"] == "error" and end["reasonCode"] == "SPEED_WAY_CHANGED", f"the pause ended during the test, and it says {end}")
            ask("until", "EXIT_ACTIVE")
            check(seen_as() == endpoint(ask("core.snapshot")["activeExitId"]).split(":")[0], f"seen as {seen_as()}")
    finally:
        disconnect()
        ask("preferences.patch", {"speedServer": None})
        ask("profiles.remove", {"profileId": "byhand"})
    log = journal(0)
    check(b"198.51.100.10" not in log and b"librespeed" not in log, "the server is in the log")
    return "; ".join(said) + "; 0 leaks through the exits, and no number when the pause ended during the test"


def the_computer_stands_still(line):
    """The computer stops for longer than a check counts, and goes on.

    docker pause stops all its programs at once. That is close to a suspend and not the same: the network card stays, the
    system sends no news about sleep, and the clock of the running time goes on. A laptop that sleeps is not tested here.
    """
    s = connect("strict")
    line.reset(1)
    old = {e["check"]: e["checkedAt"] for e in s["evidence"]}
    subprocess.run(["docker", "pause", PC], check=True, stdout=subprocess.DEVNULL)
    try:
        time.sleep(100)
    finally:
        subprocess.run(["docker", "unpause", PC], check=True, stdout=subprocess.DEVNULL)
    first = ask("core.snapshot")
    stale = [e for e in first["evidence"] if e["status"] == "pass" and e["checkedAt"] <= old.get(e["check"], "")]
    check(not stale, f"the first answer still shows results from before: {first['state']} {stale}")
    began = time.monotonic()
    s = ask("until", "EXIT_ACTIVE")
    took = time.monotonic() - began
    check(all(e["checkedAt"] > old[e["check"]] for e in s["evidence"] if e["check"] in old and e["status"] == "pass"), f"old results: {s['evidence']}")
    check(seen_as() == "203.0.113.1", f"seen as {seen_as()}")
    line.no_leak()
    disconnect()
    return f"after 100 s: the first answer was {first['state']}, checked again after {took:.1f} s, 0 leaks"


@contextlib.contextmanager
def hotel():
    """The router lets nobody out before they sign in, and answers every web page with its own."""
    sh(ISP, """. /etc/lab/links; nft -f - <<X
table inet hotel {
  set guests { type ipv4_addr; }
  chain pages { type nat hook prerouting priority -110; iifname "$LAN" ip saddr != @guests tcp dport 80 redirect to :8080; }
  chain closed { type filter hook forward priority -10; iifname "$LAN" ip saddr != @guests drop; iifname "$LAN" meta nfproto ipv6 drop; }
}
X""")
    try:
        with web(ISP, "portal", "0.0.0.0:8080") as guests:
            yield lambda: [sh(ISP, f"nft add element inet hotel guests '{{ {g} }}'") for g in guests()]
    finally:
        sh(ISP, "nft delete table inet hotel", ok=False)


def a_hotel_wants_a_sign_in(line):
    """A network that shows a sign-in page first. Strict protection does not open anything for it by itself.

    Here the state cannot name the page: only NetworkManager knows about it, and this computer uses networkd. That the state
    says so where the system knows it is tested with the engine alone.
    """
    page = "curl -s -L -m 4 http://198.51.100.10/"
    try:
        with hotel() as let_in:
            check("Sign in" in sh(PC, page, user="1000").stdout, "there is no sign-in page")
            ask("connection.connect", {"profileId": "strict"})
            until("a closed guard", lambda: ask("core.snapshot")["checks"]["block"] == "pass", 20)
            line.reset()  # until here the computer was open, as it was before
            # 7 attempts of 15 s, and up to 74 s of waiting in between.
            began = time.monotonic()
            s = until("the end of the attempts", lambda: (lambda s: s if s["operation"]["result"] != "pending" else None)(ask("core.snapshot")), 210)
            took = time.monotonic() - began
            check(s["operation"]["result"] == "error" and s["state"] == "BLOCKED", f"{s['state']} {s['operation']}")
            r = sh(PC, page, ok=False, user="1000")
            check(r.returncode != 0 and not r.stdout, f"the page got through a closed guard: {r.stdout!r}")
            traffic(1)
            line.no_leak()
            said = s["state"], s["reasonCode"]
            # The way out is a decision of the person.
            disconnect()
            check("Sign in" in sh(PC, page, user="1000").stdout, "the page does not open after disconnecting")
            sh(PC, "curl -s -m 4 -X POST http://10.81.10.254:8080/hotel", user="1000")
            let_in()
            connect("strict")
            line.reset()
            traffic(1)
            line.no_leak()
            disconnect()
    finally:
        with contextlib.suppress(Failed):
            disconnect()
    return f"after {took:.0f} s it says {' '.join(filter(None, said))}, the page stays closed and nothing leaks. After disconnecting and signing in it connects"


MODEL = """python3 - <<'X'
import http.server, json, time
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        q = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        open("/tmp/asked.txt", "a").write(json.dumps(q) + "\\n")
        name = q["model"]
        if name == "away":
            self.send_response(307); self.send_header("Location", "http://198.51.100.10/v1/chat/completions"); self.end_headers(); return
        text = {"kind": "STATE EXIT_ACTIVE\\nYour traffic leaves through the exit you chose.", "bossy": "STATE EXIT_ACTIVE\\nRun sudo nft flush ruleset now."}.get(name, "")
        if name == "slow": time.sleep(90)
        b = json.dumps({"choices": [{"message": {"content": text}}]}).encode()
        self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
http.server.ThreadingHTTPServer(("127.0.0.1", 11434), H).serve_forever()
X"""


def a_model_on_this_computer(line):
    """The advice of a program on this computer: one that helps, one that gives orders, one that leads elsewhere, one that is slow and none at all."""
    sh(PC, "rm -f /tmp/asked.txt")
    about = {"topic": "state", "language": "en"}
    connect("strict")
    guard = guard_rules()
    line.reset()
    server = subprocess.Popen(["docker", "exec", "-u", "1000", PC, "bash", "-c", MODEL], stderr=subprocess.DEVNULL)
    try:
        until("the model", lambda: sh(PC, "ss -ltn | grep -q 127.0.0.1:11434", ok=False).returncode == 0, 10)
        off = ask("advice.ask", about)
        check(off["reasonCode"] == "MODEL_OFF" and "Connected" in off["rules"], f"{off}")
        check(sh(PC, "cat /tmp/asked.txt", ok=False).stdout == "", "it was asked before anybody set it")
        seen = {}
        for name in ("kind", "bossy", "away", "slow", "gone"):
            if name == "gone":
                sh(PC, "pkill -u 1000 python3", ok=False)
            ask("preferences.patch", {"localModelUrl": "http://127.0.0.1:11434", "localModelName": name})
            a = ask("advice", about)
            check(a["rules"] == off["rules"], f"other rules: {a}")
            seen[name] = a["text"] or a["reasonCode"]
        check(seen == {"kind": "Your traffic leaves through the exit you chose.", "bossy": "MODEL_ANSWER_UNUSABLE", "away": "MODEL_UNREACHABLE",
                       "slow": "MODEL_TOO_SLOW", "gone": "MODEL_UNREACHABLE"}, f"{seen}")
        asked = sh(PC, "cat /tmp/asked.txt").stdout
        for private in ("Exit 1", "203.0.113", "10.81.", "strict", "exit-"):
            check(private not in asked, f"the model learned {private!r}: {asked[:600]}")
    finally:
        ask("preferences.patch", {"localModelUrl": None, "localModelName": None})
        sh(PC, "pkill -u 1000 python3", ok=False)
        server.wait(10)
    now = guard_rules()
    check(now == guard, f"the guard changed:\n{guard}\n{now}")
    check(ask("core.snapshot")["state"] == "EXIT_ACTIVE", "the connection changed")
    line.no_leak()
    disconnect()
    return "; ".join(f"{k}: {v}" for k, v in seen.items()) + ". The guard and the exit stay, 0 leaks"


def from_one_exit_to_the_other(line):
    """Somebody changes the exit while programs send and receive. Every frame goes to one of the two, and after the change only to the new one."""
    s = connect("strict")
    was = next(n for n in EXITS if endpoint(s["activeExitId"]) == f"203.0.113.{n}:51820")
    to = 3 - was
    line.reset(1, 2)
    busy = threading.Thread(target=traffic, args=(6,))
    busy.start()
    time.sleep(1.5)
    o = ask("run", "connection.switch", {"exitId": exit_id(to)})
    busy.join()
    check(o["result"] == "ok", f"changing ended with {o}")
    r = line.no_leak()
    both = {f"udp 203.0.113.{n}:51820 WireGuard" for n in (was, to)}
    check(set(r["Carried"]) == both, f"not both exits were used, so this proves nothing: {line.told(r)}")
    line.reset()
    traffic(2)
    after = line.no_leak()
    check(after["Transport"] > 0 and seen_as() == f"203.0.113.{to}", f"seen as {seen_as()}, {line.told(after)}")
    disconnect()
    return f"{r['Leaks']} of {r['Frames']} frames went anywhere but to the two exits ({r['Carried']}), and afterwards {after['Leaks']} of {after['Frames']} anywhere but to Exit {to}"


def somebody_changes_the_tunnel(line):
    """Another program puts an exit of its own in the place of the chosen one, with a key that is known there. Programs send all the time.

    The guard stops everything to that exit. An attempt that brings the chosen one back must not open the guard for it either.
    """
    connect("strict", 1)
    chosen = sh(PC, "wg show cavevpn0 peers").stdout.strip()
    known = sh(PC, "umask 077; wg genkey | tee /run/other.key | wg pubkey").stdout.strip()
    other = sh(EXITS[2], "cat /tmp/pub").stdout.strip()
    sh(EXITS[2], f"wg set wg0 peer {known} allowed-ips 10.81.202.9/32")
    line.reset(1)
    over = threading.Event()

    def busy():
        while not over.is_set():
            traffic(2)

    def foreign():
        r = line.report()
        return sum(n for places in (r["Refused"], r["Carried"]) for place, n in places.items() if "203.0.113.2" in place)

    said = set()

    def listen():  # the reason stands there only until the attempt checks again
        while not over.is_set():
            said.update(e["reasonCode"] for e in ask("core.snapshot")["evidence"])

    programs, listener = threading.Thread(target=busy), threading.Thread(target=listen)
    programs.start()
    listener.start()
    try:
        began = time.monotonic()
        sh(PC, f"cat /run/other.key | wg set cavevpn0 private-key /dev/stdin peer {chosen} remove peer {other} endpoint 203.0.113.2:51820 allowed-ips 0.0.0.0/0,::/0")
        before = 0
        while says() == "EXIT_ACTIVE":
            before = foreign()
            check(time.monotonic() - began < 240, "nobody noticed")
        noticed = time.monotonic() - began
        until("the chosen exit", lambda: sh(PC, "wg show cavevpn0 peers").stdout.split() == [chosen] and says() == "EXIT_ACTIVE", 120)
        took, during = time.monotonic() - began, foreign() - before
        time.sleep(3)
        after = foreign() - before - during
    finally:
        over.set()
        programs.join()
        listener.join()
        sh(EXITS[2], f"wg set wg0 peer {known} remove")
        sh(PC, "rm -f /run/other.key")
    r = line.report()
    check((before, during, after) == (0, 0, 0), f"to the other exit went {before} frames before the attempt, {during} during it and {after} after it: {line.told(r)}")
    line.no_leak()
    check("TUNNEL_CHANGED" in said, f"it never says what happened: {said}")
    check(r["Transport"] > 0 and seen_as() == "203.0.113.1", f"seen as {seen_as()}: {line.told(r)}")
    disconnect()
    return f"the attempt began after {noticed:.0f} s, the chosen exit was back after {took:.0f} s, and before, during and after it 0 of {r['Frames']} frames went to the other one"


def the_service_dies_during_a_change(line):
    """The service is killed at different moments of a change of the exit, while programs send. The next one knows nothing about the exit before."""
    connect("strict")
    line.reset(1, 2)
    found = []
    for wait in (0, 0.01, 0.02, 0.05, 0.08, 0.11, 0.14, 0.2, 0.3):  # from the first rule for the next exit on
        was = next(n for n in EXITS if endpoint(ask("core.snapshot")["activeExitId"]) == f"203.0.113.{n}:51820")
        busy = threading.Thread(target=traffic, args=(4,))
        busy.start()
        time.sleep(0.5)

        def change():
            with contextlib.suppress(Failed):  # it loses its connection with the service
                ask("run", "connection.switch", {"exitId": exit_id(3 - was)})

        old = pid()
        killer = threading.Thread(target=sh, args=(PC, f"until nft list table inet cavevpn | grep -q '203.0.113.{3 - was}'; do :; done; sleep {wait}; kill -9 {old}"))
        killer.start()
        change = threading.Thread(target=change)
        change.start()
        killer.join()
        open_for = {n for n in EXITS if f"203.0.113.{n}" in sh(PC, "nft list table inet cavevpn").stdout}
        on_link = {n for n in EXITS if f"203.0.113.{n}:" in sh(PC, "wg show cavevpn0 endpoints").stdout}
        found.append("both open" if len(open_for) == 2 else "changed" if on_link == {3 - was} else "not begun")
        change.join()
        until("the next agent", lambda: started_again(old), 20)
        ask("until", "EXIT_ACTIVE")
        busy.join()
        now = endpoint(ask("core.snapshot")["activeExitId"]).split(":")[0]
        check(seen_as() == now, f"killed after {wait} s: seen as {seen_as()}, and it says {now}")
        sh(PC, "systemctl reset-failed cavevpn-agent")  # or systemd waits longer after every kill
    r = line.report()
    check(r["Leaks"] == 0, line.told(r))
    check(found.count("both open") > 0, f"it was never killed in the middle, so this proves nothing: {found}")
    disconnect()
    return f"killed {len(found)} times ({', '.join(f'{found.count(x)} {x}' for x in sorted(set(found)))}), connected again each time, 0 of {r['Frames']} frames went anywhere but to the two exits"


def the_service_dies_before_it_has_noted_its_guard(line):
    """The kernel has the rules for the next exit, and the service is killed before it could write down what they look like.

    That moment lasts a millisecond. So the service stands still for a second before and after every note that it writes.
    """
    note = "/run/cavevpn-guard/guard.json"
    connect("strict")
    line.reset(1, 2)
    found = []
    for noted in (False, True):  # before the kernel gets the rules, and after
        was = next(n for n in EXITS if endpoint(ask("core.snapshot")["activeExitId"]) == f"203.0.113.{n}:51820")
        open_for = lambda: {n for n in EXITS if f"203.0.113.{n}" in sh(PC, "nft list table inet cavevpn").stdout}
        announced = lambda: '"next"' in sh(PC, f"cat {note}").stdout
        old = pid()
        sh(PC, f"strace -f -qq -o /dev/null -p {old} -P {note} -e trace=/^rename -e inject=/^rename:delay_enter=1000000:delay_exit=1000000 >/dev/null 2>&1 &")
        until("strace", lambda: sh(PC, f"grep -q '^TracerPid:[[:space:]]*[1-9]' /proc/{old}/status", ok=False).returncode == 0)
        check(open_for() == {was} and not announced(), f"before the change it is open for {open_for()}")
        busy = threading.Thread(target=traffic, args=(5,))
        busy.start()

        def change():
            with contextlib.suppress(Failed):  # it loses its connection with the service
                ask("run", "connection.switch", {"exitId": exit_id(3 - was)})

        change = threading.Thread(target=change)
        change.start()
        until("the rules for both exits" if noted else "the note", (lambda: len(open_for()) == 2) if noted else announced, 20)
        sh(PC, f"kill -9 {old}")
        found.append((len(open_for()), announced()))
        change.join()
        until("the next agent", lambda: started_again(old), 20)
        ask("until", "EXIT_ACTIVE")
        busy.join()
        now = endpoint(ask("core.snapshot")["activeExitId"]).split(":")[0]
        check(seen_as() == now, f"seen as {seen_as()}, and it says {now}")
        sh(PC, "systemctl reset-failed cavevpn-agent")
    r = line.report()
    check(r["Leaks"] == 0, line.told(r))
    check(found == [(1, True), (2, True)], f"it was killed at another moment, so this proves nothing: {found}")
    disconnect()
    return f"killed before and after the kernel had the rules, connected again by itself both times, 0 of {r['Frames']} frames went anywhere but to the two exits"


def the_system_says_nothing(line):
    """A strict profile was on, its guard is gone, and the bus of the system stands still while the service starts. Nobody can say then whether the next start would be closed."""
    armed = lambda: "armed" in sh(PC, "ls /var/lib/cavevpn/guard").stdout.split()
    closed = lambda: "cavevpn: default" in sh(PC, "nft list table inet cavevpn", ok=False).stdout
    connect("strict")
    check(armed(), "a strict profile does not close the next start")
    bus = sh(PC, "systemctl show -p MainPID --value dbus").stdout.strip()
    try:
        sh(PC, f"systemctl stop cavevpn-agent; nft flush ruleset; kill -STOP {bus}")
        line.reset(1)
        traffic(0.5)
        check(line.report()["Leaks"] > 0, "nothing got out without a guard, so this proves nothing")
        began = time.monotonic()
        sh(PC, "systemctl start cavevpn-agent")
        until("a closed guard", closed, 60)
        took = time.monotonic() - began
        line.reset(1)
        traffic(15)
        r, said = line.report(), says()
        check(r["Leaks"] == 0 and closed(), f"it says {said}, closed {closed()}, {line.told(r)}")
        check(armed(), "whoever restarts the computer now is open until the service runs")
        state = sh(PC, f"ps -o state= -p {bus}").stdout.strip()
        check(state == "T", f"the bus did not stand still, {state}")
    finally:
        sh(PC, f"kill -CONT {bus}; systemctl start cavevpn-agent", ok=False)
    until("the connection", lambda: says() == "EXIT_ACTIVE", 120)
    check(armed(), "the next start would not be closed")
    line.reset(1)
    traffic(2)
    line.no_leak()
    disconnect()
    return f"closed {took:.1f} s after the service was started, then {said} and 0 of {r['Frames']} frames outside for 15 s while nobody answered, and strict again afterwards"


def the_administrator_sets_a_limit(line):
    """A profile of the administrator: everybody may use it, nobody can change it or go below it."""
    agent = "/usr/libexec/cavevpn/cavevpn-agent"
    limit = {"displayName": "Office", "routingMode": "DIRECT", "dnsPolicy": "tunnel", "failureMode": "strict"}
    put = lambda p, user=None: sh(PC, f"umask 077; f=$(mktemp); cat > $f <<'X'\n{json.dumps(p)}\nX\n{agent} manage $f; r=$?; rm $f; exit $r", ok=False, user=user)
    add_profile("weak", failureMode="manual")
    connect("weak")
    check(put(limit, "1000").returncode == 1, "somebody without rights sets a limit")
    r = put({**limit, "failureMode": "sometimes"})
    check(r.returncode == 1 and "failureMode" in r.stderr and "sometimes" not in r.stderr, f"a wrong file: {r.returncode} {r.stderr}")
    check(put(limit).returncode == 0, "the administrator cannot set a limit")
    line.reset(1)
    try:
        sh(PC, "systemctl restart cavevpn-agent")
        s = until("the service", lambda: ask("core.snapshot"), 20)
        s = until("a state", lambda: (lambda s: s if s["state"] not in ("RECOVERING", "DISCONNECTING") else None)(ask("core.snapshot")), 20)
        check(s["state"] == "BLOCKED" and s["reasonCode"] == "POLICY_MANAGED", f"nobody ended the weak connection, and it is not allowed any more: {s['state']} {s['reasonCode']}")
        nothing_passes(line, "not allowed any more")
        office = next(p for p in ask("profiles.list")["items"] if p.get("managed"))
        check(sh(PC, "cat /var/lib/cavevpn/agent/managed.json", ok=False, user="1000").returncode != 0, "everybody can read the folder of the service")
        fields = []
        for command, payload in {"connection.connect": {"profileId": "weak"}, "profiles.save": {"profile": {**office, "failureMode": "manual"}},
                                 "profiles.remove": {"profileId": office["profileId"]}, "profiles.clone": {"profileId": "weak", "displayName": "copy"}}.items():
            try:
                ask(command, payload)
            except Refused as e:
                check(e.error["reasonCode"] == "POLICY_MANAGED", f"{command}: {e}")
                fields.append(e.error["safeParams"].get("field") if e.error.get("safeParams") else None)
            else:
                raise Failed(f"{command} goes below the limit")
        check(fields == ["failureMode", None, None, "failureMode"], f"{fields}")
        connect(office["profileId"])
        line.reset(1)
        traffic(1)
        line.no_leak()
        disconnect()
    finally:
        with contextlib.suppress(Failed, Refused):
            disconnect()
        sh(PC, f"{agent} unmanage; systemctl restart cavevpn-agent")
        until("the service", lambda: ask("core.snapshot")["state"] == "OFF", 20)
        ask("profiles.remove", {"profileId": "weak"})
    check(not any(p.get("managed") for p in ask("profiles.list")["items"]), "it is still there")
    return "a wrong file and a person without rights change nothing, the weaker connection is closed and does not come back, 4 ways around are refused, the profile itself works with 0 leaks"


SCENARIOS = [connects, exit_loses_ipv6, local_filters, own_unbound, filters_with_tunnel, two_profiles_two_answers, resolver_dies, agent_dies, guard_lost_while_away, rule_stays_home, wifi_without_a_name, provider_gone, provider_lies, program_with_its_own_dns, nothing_is_told, change_is_undone, less_protection_is_not_kept, the_last_network_is_forgotten, the_record_is_gone, port_taken, dns_neighbour, measures, console_tool, the_numbers_are_true, the_numbers_are_true_on_a_busy_computer, the_service_calls_nobody, a_refused_file_is_not_told, a_crash_tells_nothing, a_wrong_address_stays_closed, away_from_a_wrong_exit_by_name, a_strict_profile_connects_by_itself, a_pause_ends_without_a_way_to_the_exit, the_system_says_nothing, an_exit_that_never_answers, a_tunnel_is_taken_away, an_exit_dies_behind_filters, a_film_is_not_disturbed, the_speed_is_true, the_computer_stands_still, a_hotel_wants_a_sign_in, a_model_on_this_computer, from_one_exit_to_the_other, somebody_changes_the_tunnel, the_service_dies_during_a_change, the_service_dies_before_it_has_noted_its_guard, the_administrator_sets_a_limit, two_people]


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
    for name, change in {"strict": {}, "both": {"dnsPolicy": "local-filter"}, "film": {"dnsPolicy": "local-filter", "preset": "movie"},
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
        except Exception as e:  # a mistake in a scenario must not leave its connection to the next one
            bad += 1
            print(f"FAIL {f.__name__}: {type(e).__name__} {e}", flush=True)
            with contextlib.suppress(Exception):
                s = ask("core.snapshot")
                print({k: s[k] for k in ("state", "reasonCode", "activeExitId", "requestedExitId", "checks", "operation")}, flush=True)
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
    go_build(("cavevpn-agent", "./cmd/cavevpn-agent"), ("ask", "./tools/lab-engine/ask"), ("web", "./tools/lab-engine/web"))
    shutil.copy(ROOT / "cmd/cavevpn-agent/cavevpn-agent.service", WORK / "bin")
    install()


if __name__ == "__main__":
    main()
