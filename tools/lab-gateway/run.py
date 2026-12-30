#!/usr/bin/env python3
"""Tests of the gateway and the exit server on simulated networks.

    tools/lab-gateway/run.py --deb dist/cavevpn-gateway_0.1.0_arm64.deb [names]

Every machine is set up with the product's package and commands. Packets are
captured at the provider's router, outside the machine under test. One test
removes the protection on purpose and has to see a leak: otherwise the capture
would prove nothing.
"""
from __future__ import annotations

import argparse
import difflib
import json
import os
import pathlib
import re
import shlex
import statistics
import subprocess
import sys
import threading
import time
import traceback
from collections.abc import Iterator

import player
from lab import BOOT, DNS4, EXIT4, EXIT6, HOME4, HOME6, HERE, PREFIX, WEB4, WEB6, Capture, Computer, Desktop, Failed, Lab, Machine, Panel, borrowed, copy, docker, refusals, ssh_server, start

PASSWORD = "lab only password"
results: dict[str, dict] = {}
notes: list[str] = []
tests: list[tuple[str, str, object]] = []


def test(ids: str):
    def add(f):
        tests.append((f.__name__, ids, f))
        return f
    return add


def note(text: str) -> None:
    notes.append(text)
    print("     ", text, flush=True)


def check(ok: object, text: str) -> None:
    if not ok:
        raise Failed(text)
    note(text)


def as_before(m: Machine, before: str, text: str, but=lambda s: s) -> None:
    """What belongs to others is as it was. If not, the difference is shown."""
    now = rules_of_others(m)
    if but(now) != but(before):
        raise Failed(f"{text}\n" + "\n".join(x for x in difflib.unified_diff(but(before).splitlines(), but(now).splitlines(), "before", "now", n=0, lineterm="")))
    note(text)


def nothing(cap: Capture, text: str) -> None:
    seen = cap.stop()
    if seen:
        raise Failed("NOT TRUE: " + text + "\n" + "\n".join(seen))
    note(text)


def until(f, what: str, patience: float = 20) -> float:
    begin = time.monotonic()
    while time.monotonic() - begin < patience:
        if f():
            return time.monotonic() - begin
        time.sleep(0.1)
    raise Failed(f"did not happen in {patience:.0f} s: {what}")


class Client:
    """A device that uses plain WireGuard, like a phone with the usual app."""

    def __init__(self, m: Machine, key: str | None = None) -> None:
        self.m = m
        self.private = key or m.run("wg genkey").strip()
        self.public = m.run(f"echo {self.private} | wg pubkey").strip()
        self.invite: dict = {}

    def code(self) -> str:
        import base64
        import hashlib
        h = hashlib.sha256(base64.b64decode(self.public)).hexdigest()[:24].upper()
        return "-".join(h[i:i + 4] for i in range(0, 24, 4))

    def connect(self, endpoint: str, server: str, addresses: list[str], dns: list[str], mtu: int = 1420) -> None:
        self.dns = dns
        v4 = any("." in a for a in addresses)
        # Nobody would hear a failure of the first line otherwise. The test would
        # wait for a handshake and blame the gateway.
        self.m.run(f"""ip link del wg0 2>/dev/null; ip link add wg0 mtu {mtu} type wireguard && echo {self.private} | wg set wg0 private-key /dev/stdin peer {server} endpoint {endpoint} allowed-ips 0.0.0.0/0,::/0 persistent-keepalive 5 || exit 1
{'; '.join(f'ip addr add {a} dev wg0' + (' nodad' if ':' in a else '') for a in addresses)}; ip link set wg0 up
{'ip route replace default dev wg0;' if v4 else ''} ip -6 route replace default dev wg0; printf 'nameserver %s\\noptions timeout:2 attempts:1\\n' {dns[0]} > /etc/resolv.conf""")

    def join(self, panel: Panel, name: str, group: str = "home", confirm: bool = True) -> str:
        e = panel.ask("POST", "/v1/enrollments", {"name": name, "groupId": group})
        self.id, self.invite = e["device"]["id"], read_invite(e["invite"])
        i = self.invite
        self.connect(i["endpoints"][0], i["gatewayKey"], i["addresses"], i["dns"], i["mtu"])
        panel.ask("POST", f"/v1/enrollments/{self.id}/confirm", {"publicKey": self.public, "fingerprint": self.code()})
        if confirm:
            self.confirm(e["gatewayCode"])
        return self.id

    def confirm(self, code: str) -> None:
        until(lambda: '"active"' in self.m.run(f"curl -s -m 3 -H 'Content-Type: application/json' -d '{{\"code\":\"{code}\"}}' http://{self.invite['confirm']}/v1/self/confirm", check=False), "the device confirms from inside the tunnel")

    def sees(self, family: int = 4, host: str | None = None) -> str:
        to = host or (WEB4 if family == 4 else f"[{WEB6}]")
        return self.m.run(f"curl -s -m 4 -{family} http://{to}/ || echo -", check=False).strip().splitlines()[-1]

    def ask(self, name: str, kind: str = "A", server: str | None = None, more: str = "") -> str:
        return self.m.run(f"dig +time=3 +tries=1 {more} @{server or self.dns[0]} {name} {kind} +noall +comments +answer", check=False)

    def address(self, name: str) -> str:
        said = self.ask(name)
        found = re.findall(r"\sA\s+([\d.]+)\s*$", said, re.M)
        return found[0] if found else re.search(r"status: (\w+)", said + "status: SILENT").group(1)


class Download:
    """One connection that brings something every 20 ms. It is never opened
    again, so it stands still for good once something has cut it."""

    WATCH = """
import os, time
size = lambda: os.stat("/tmp/one").st_size
last, since, longest = size(), time.monotonic(), 0
while not os.path.exists("/tmp/one-end"):
    time.sleep(0.02)
    n, now = size(), time.monotonic()
    if n != last:
        longest, last, since = max(longest, now - since), n, now
print(longest)
"""

    def __init__(self, m: Machine) -> None:
        self.m = m
        m.run(f"rm -f /tmp/one /tmp/one-end; systemd-run -q --unit=lab-flow-one sh -c 'exec curl -s -N http://{WEB4}/stream > /tmp/one'")
        until(lambda: self.size() > 20_000, "a download runs")
        self.watch = m.spawn("python3 -c '" + self.WATCH + "'")

    def size(self) -> int:
        return int(self.m.run("stat -c %s /tmp/one 2>/dev/null || echo 0"))

    def goes_on(self, text: str) -> None:
        """Waits for new data of the same connection, for as long as TCP itself
        would try. How long the pause was is a number and no condition."""
        try:
            before = self.size()
            until(lambda: self.size() > before + 20_000 or not self.m.ok("systemctl is-active -q lab-flow-one"), f"{text}: it stands still", 120)
            if not self.m.ok("systemctl is-active -q lab-flow-one"):
                raise Failed(f"{text}: somebody ended the connection")
            self.m.run("touch /tmp/one-end")
            note(f"{text}, longest pause {float(self.watch.communicate(timeout=30)[0]) * 1000:.0f} ms")
        finally:
            self.watch.kill()
            self.m.run("systemctl stop lab-flow-one; systemctl reset-failed lab-flow-one; touch /tmp/one-end", check=False)


class Restless:
    """An address comes and goes all the time, as on a machine with containers.
    The helper looks at everything after each change."""

    def __init__(self, m: Machine) -> None:
        self.m = m
        m.run("systemd-run -q --unit=lab-restless sh -c 'while :; do ip addr add 10.83.99.9/32 dev lo; sleep 0.05; ip addr del 10.83.99.9/32 dev lo; sleep 0.05; done'; sleep 1")

    def __enter__(self) -> None: ...

    def __exit__(self, *_: object) -> None:
        self.m.run("systemctl stop lab-restless; ip addr del 10.83.99.9/32 dev lo 2>/dev/null; true", check=False)


def read_invite(text: str) -> dict:
    import base64
    raw = text.split(":", 1)[1]
    return json.loads(base64.urlsafe_b64decode(raw + "=" * (-len(raw) % 4))[4:])


class World:
    minutes = 30.0  # of the long video
    reports = HERE.parents[1] / "reports"

    def __init__(self, lab: Lab, deb: bytes, old: bytes) -> None:
        self.lab, self.deb, self.old = lab, deb, old
        self.panel: Panel = None  # type: ignore[assignment]

    def install(self, m: Machine) -> None:
        m.write("/tmp/cavevpn.deb", self.deb)
        m.run("dpkg -i /tmp/cavevpn.deb", timeout=120)
        self.lab_files(m)

    def lab_files(self, m: Machine) -> None:
        """What makes the lab's Internet trustworthy for a machine."""
        ca = self.lab.internet.run("cat /lab/ca.pem")
        m.write("/usr/local/share/ca-certificates/lab.crt", ca)
        m.run("update-ca-certificates >/dev/null 2>&1")
        m.write("/etc/lab/root.key", self.lab.internet.run("cat /lab/root.key"))
        m.write("/etc/lab/dns.json", json.dumps({"providerId": "lab", "servers": [f"{DNS4}:853"], "tlsName": "dns.lab.example", "trustAnchorFile": "/etc/lab/root.key"}))

    def setup_gateway(self, m: Machine, args: str = "--lan-interface lan0") -> str:
        out = m.run(f"cavectl setup --yes --resolver-file /etc/lab/dns.json {args}", timeout=120)
        code = re.search(r"\b([A-Z2-9]{4}(?:-[A-Z2-9]{4}){3})\b", out)
        if not code:
            raise Failed(out)
        return code.group(1)

    def sign_in(self, m: Machine, code: str | None = None) -> Panel:
        p = Panel(m)
        if code:
            p.ask("POST", "/v1/setup", {"code": code, "password": PASSWORD})
        else:
            p.ask("POST", "/v1/session", {"password": PASSWORD})
        return p

    def lists(self) -> None:
        """Real names, because the product takes a list of reserved ones for a
        sample. Nothing here can leave the lab."""
        for f in self.panel.ask("GET", "/v1/filters")["filters"]:
            if f["state"] != "ready":
                c = f["category"]
                self.lab.gw.run(f"printf 'cavelab-{c}.net\\ncavelab-{c}.org\\n' > /tmp/{c}; cavectl filters import {c} /tmp/{c} --source lab --license none")

    def fresh(self) -> None:
        """Critical requests need a password that was given a moment ago."""
        self.panel.ask("POST", "/v1/session/password", {"password": PASSWORD})

    def ssh(self, host: str, cmd: str, answers: str = "", check: bool = True, port: int = 22, more: str = "") -> str:
        tty = "-tt" if answers else "-T"
        return self.lab.admin.run(f"printf {shlex.quote(answers)} | ssh {tty} -p {port} -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=4 {more} owner@{host} {shlex.quote(cmd)}", check=check, timeout=200)


def ports(m: Machine, host: str, which: str) -> list[str]:
    """TCP ports of a host that answer, seen from another machine."""
    return m.run(f"for p in {which}; do nc -z -w1 {host} $p 2>/dev/null && echo $p; done; true").split()


def rules_of_others(m: Machine) -> str:
    """Everything on a machine that is not ours, for before and after."""
    return m.run("""nft list table inet mine 2>/dev/null; ip -br link show type wireguard | grep -v cavevpn; ip rule | grep -v 177; ip -6 rule | grep -v 177
ip route show table 77; ip route show table main | grep -v cavevpn; ip -6 route show table main | grep -v 'cavevpn\\|^fe80\\|^fd83'; cat /etc/resolv.conf; sysctl net.ipv4.ip_forward net.ipv6.conf.all.forwarding net.ipv4.conf.all.src_valid_mark net.ipv4.conf.all.rp_filter""", check=False)


def things_of_others(m: Machine) -> None:
    """A firewall table, a tunnel, a rule and routes that belong to somebody else. As on a real machine, a restart brings them back."""
    m.write("/usr/local/sbin/mine", "#!/bin/sh\n" + "nft 'add table inet mine; add chain inet mine c { type filter hook input priority 10; }; add rule inet mine c tcp dport 4444 counter'; ip link add wgmine type wireguard; ip addr add 10.55.0.1/24 dev wgmine; ip link set wgmine up; ip route add 10.56.0.0/24 dev wgmine; ip route add 10.57.0.0/24 dev wgmine table 77; ip rule add from 10.55.0.0/24 lookup 77 priority 500" + "\n", "755")
    m.write("/etc/systemd/system/mine.service", "[Service]\nType=oneshot\nRemainAfterExit=yes\nExecStart=/usr/local/sbin/mine\n[Install]\nWantedBy=multi-user.target\n")
    m.run("systemctl enable -q --now mine")


def fingerprint(m: Machine) -> str:
    return m.run("nft -s list table inet cavevpn; ip -br addr show cavevpn0; ip rule; ip -6 rule; ip route show table all | grep cavevpn | sort; wg show cavevpn0 peers | sort; cat /etc/cavevpn/host.json; wg show cavevpn0 public-key")


@test("T01")
def install_twice(w: World) -> None:
    gw = w.lab.gw
    things_of_others(gw)
    before = rules_of_others(gw)
    files = gw.run("ls /etc/nftables.conf /etc/sysctl.d /etc/systemd/network 2>/dev/null | sort", check=False)
    w.install(gw)
    check(not gw.ok("ip link show cavevpn0") and not gw.ok("nft list table inet cavevpn"), "installing the package changes nothing on the network")
    plan = gw.run("cavectl setup --dry-run --lan-interface lan0 --resolver-file /etc/lab/dns.json")
    check("nothing was changed" in plan and not gw.ok("test -e /etc/cavevpn/host.json"), "the dry run shows a plan and changes nothing")
    begin = time.monotonic()
    code = w.setup_gateway(gw)
    note(f"setup took {time.monotonic() - begin:.1f} s")
    w.panel = w.sign_in(gw, code)
    until(lambda: w.panel.ask("GET", "/v1/status")["state"] == "ready", "the gateway is ready")
    first = fingerprint(gw)
    again = gw.run("cavectl setup --yes --lan-interface lan0")
    check("already" in again, "the second run says that nothing has to change")
    gw.run("dpkg -i /tmp/cavevpn.deb")
    until(lambda: gw.ok("cavectl doctor"), "healthy after installing the package again", 40)
    check(fingerprint(gw) == first, "after a second setup and a second installation the active policy is byte for byte the same")
    # What the machine needs to forward is allowed to differ until uninstall.
    same = lambda s: re.sub(r"net\..*\n", "", s)
    as_before(gw, before, "a firewall table, a tunnel, rules and routes of somebody else are untouched", same)
    check(gw.run("ls /etc/nftables.conf /etc/sysctl.d /etc/systemd/network 2>/dev/null | sort", check=False) == files, "no system configuration file was added")
    w.before = before
    w.panel.p.kill()
    w.panel = w.sign_in(gw)


@test("T02 E08-01 E08-02")
def enrollment(w: World) -> None:
    lab, p = w.lab, w.panel
    w.c1, w.c2 = Client(lab.c1), Client(lab.c2)
    e = p.ask("POST", "/v1/enrollments", {"name": "Laptop", "groupId": "home"})
    c = w.c1
    c.id, c.invite = e["device"]["id"], read_invite(e["invite"])
    c.connect(c.invite["endpoints"][0], c.invite["gatewayKey"], c.invite["addresses"], c.invite["dns"])
    check(c.m.run("ping -c1 -W1 " + c.invite["dns"][0], check=False).count(" 0% packet loss") == 0, "with the invitation alone there is no tunnel")
    r = p.raw("POST", f"/v1/enrollments/{c.id}/confirm", {"publicKey": c.public, "fingerprint": w.c2.code()})
    check(r["status"] == 422 and r["body"]["safeParams"]["detail"] == "code-differs", "a fingerprint that does not belong to the key is refused")
    p.ask("POST", f"/v1/enrollments/{c.id}/confirm", {"publicKey": c.public, "fingerprint": c.code()})
    until(lambda: "latest handshake" in c.m.run("wg show wg0"), "handshake")
    check(c.sees() == "-" and c.sees(6) == "-" and "SILENT" in c.address("web.example"), "before the confirmation there is a handshake but no Internet and no name service")
    wrong = c.m.run(f"curl -s -m 3 -H 'Content-Type: application/json' -d '{{\"code\":\"AAAA-BBBB-CCCC-DDDD-EEEE-FFFF\"}}' http://{c.invite['confirm']}/v1/self/confirm", check=False)
    check("code-differs" in wrong and c.sees() == "-", "a device that expects another gateway is not let in")
    c.confirm(e["gatewayCode"])
    check(c.sees() == HOME4, f"after both confirmed, websites see the house: {HOME4}")
    w.c2.join(p, "Desktop")
    check(w.c2.sees() == HOME4, "the second device works too")
    twin = p.ask("POST", "/v1/enrollments", {"name": "Twin", "groupId": "home"})
    r = p.raw("POST", f"/v1/enrollments/{twin['device']['id']}/confirm", {"publicKey": c.public, "fingerprint": c.code()})
    check(r["status"] == 409 and r["body"]["safeParams"]["detail"] == "key-used", "a key that belongs to another device is refused")
    p.ask("DELETE", f"/v1/enrollments/{twin['device']['id']}")
    # Five minutes are over. The clock of the lab machine does not have to wait
    # for it: the deadline is checked with a device that never confirms.
    late = Client(lab.tv)
    late.join(p, "Late", confirm=False)
    until(lambda: "latest handshake" in late.m.run("wg show wg0"), "handshake of the late device")
    w.late, w.late_since = late, time.monotonic()


@test("E08-01")
def invitation_ends(w: World) -> None:
    left = 303 - (time.monotonic() - w.late_since)
    if left > 0:
        time.sleep(left)
    gw = w.lab.gw
    check(w.late.public not in gw.run("wg show cavevpn0 peers"), "after five minutes the key of the device that never confirmed is gone from the kernel")
    d = next(x for x in w.panel.ask("GET", "/v1/devices")["devices"] if x["name"] == "Late")
    check(d["status"] == "expired" and d["addresses"] == [], "the list says expired and its address is free again")
    r = w.late.m.run(f"curl -s -m 3 http://{w.late.invite['confirm']}/v1/self/health || echo closed", check=False)
    check("closed" in r, "it can no longer reach the confirmation address")
    w.fresh()


@test("E08-06 T08")
def boundaries(w: World) -> None:
    lab, c = w.lab, w.c1
    gate = c.invite["dns"][0]
    c2 = w.c2.invite["addresses"][0]
    lab.c2.run("systemd-run -q --unit=share sh -c 'while :; do echo secret | nc -l -N -p 8000; done'; sleep 0.3")
    check(not c.m.ok(f"nc -z -w2 {c2} 8000") and not c.m.ok(f"ping -c1 -W1 {c2}"), "devices cannot reach each other")
    there = c.m.ok("nc -z -w2 10.83.10.50 9100")
    c.m.run("ip route add 10.83.10.50/32 dev wg0")
    through = c.m.ok("nc -z -w2 10.83.10.50 9100")
    c.m.run("ip route del 10.83.10.50/32 dev wg0")
    check(there and not through, "the printer at home answers on the home network and is out of reach through the tunnel")
    open_ports = ports(c.m, gate, "22 53 80 443 853 5335 7443 7879 7880 8953 51820")
    check(open_ports == ["53", "7880"], f"on the gateway a device reaches only names and its own status: {open_ports}")
    from_home = ports(c.m, "10.83.10.2", "22 53 80 443 853 5335 7443 7879 7880 8953")
    check(from_home == ["22"], f"from the home network only SSH answers: {from_home}")
    wan = ports(lab.isp, "192.0.2.2", "22 53 80 443 853 7443 7879 7880") + ports(lab.isp, "2001:db8:77::2", "22 53 7879 7880")
    check(wan == [], "from the provider's side nothing answers, not even SSH")
    body = c.m.run(f"curl -s -m 3 http://{gate}:7880/v1/self/health")
    me = json.loads(body)
    check(me["device"] == "Laptop" and "Desktop" not in body, "a device sees itself and nobody else")
    check('"reasonCode":"NOT_FOUND"' in c.m.run(f"curl -s -m 3 http://{gate}:7880/v1/devices"), "management is not served inside the tunnel")
    spoof = c.m.run(f"ip addr add {c2}/32 dev wg0; curl -s -m 2 --interface {c2} http://{gate}:7880/v1/self/health || echo silent; ip addr del {c2}/32 dev wg0", check=False)
    check("silent" in spoof, "a device that uses the address of another one gets no answer")
    direct = lab.neighbour.run(f"ip route add {gate}/32 via 10.83.10.2; nc -z -w2 {gate} 7880 && echo open; nc -z -w2 {gate} 53 && echo open; ip route del {gate}/32; true", check=False)
    check("open" not in direct, "a machine at home that sends straight to the inner address is ignored")
    for name, head in (("another website", {"Origin": "https://evil.example"}), ("a name that points here", {"Host": "evil.example:7879"}), ("no request token", {"X-CSRF-Token": ""})):
        r = w.panel.raw("POST", "/v1/backups", None, head=head)
        check(r["status"] == 403, f"a request from {name} is refused")
    check(w.panel.raw("GET", "/v1/devices", tab="stranger")["status"] == 401, "without a session the panel says nothing")
    alone = {w.panel.raw("GET", p, head={"X-CSRF-Token": ""})["status"] for p in ("/v1/session", "/v1/devices", "/v1/policy", "/v1/audit", "/v1/events", "/v1/events/next")}
    check(alone == {403}, "the cookie of the session alone, which a browser sends to every port of localhost, reads nothing")


@test("T08 P11-03")
def local_access(w: World) -> None:
    p, c = w.panel, w.c1
    bad = p.raw("POST", "/v1/changes/preview", {"kind": "rule.add", "groupId": "home", "destination": "8.8.8.8", "service": {"protocol": "tcp", "port": 9100}, "reason": "x", "minutes": 60}, head={"If-Match": str(p.ask("GET", "/v1/policy")["revision"])})
    check(bad["status"] == 422, "a public address is refused as a local one")
    w.fresh()
    p.change({"kind": "rule.add", "groupId": "home", "destination": "10.83.10.50", "service": {"protocol": "tcp", "port": 9100}, "reason": "Printer", "minutes": 60})
    check("printer" in c.m.run("ip route add 10.83.10.50/32 dev wg0; echo | nc -w2 10.83.10.50 9100", check=False), "with a rule the printer answers through the tunnel")
    check(not c.m.ok("nc -z -w2 10.83.10.50 8080"), "another service of the same machine stays closed")
    rule = p.ask("GET", "/v1/policy")["rules"][0]
    p.change({"kind": "rule.remove", "ruleId": rule["id"]})
    check(not c.m.ok("nc -z -w2 10.83.10.50 9100"), "without the rule it is closed again")
    c.m.run("ip route del 10.83.10.50/32 dev wg0")


@test("T07 E06-02")
def names(w: World) -> None:
    c, p = w.c1, w.panel
    check(c.address("web.example") == WEB4, "a name is answered")
    check("ad;" in c.ask("web.example", more="+dnssec"), "the answer was validated with DNSSEC")
    check(c.address("doubleclick.net") == "NXDOMAIN" and c.address("sub.doubleclick.net") == "NXDOMAIN", "an advertising name and everything below it is blocked")
    check(c.address("rebind.example") != "192.168.1.1", "a public name cannot point into the house")
    cap = Capture(w.lab.isp, "wan0", "port 53")
    c.ask("news.example")
    nothing(cap, "no name leaves the house unencrypted")
    w.fresh()
    s = p.change({"kind": "exception.add", "domain": "doubleclick.net", "category": "ads", "minutes": 1})
    check(not s["preview"]["needsConfirmation"], "an exception does not interrupt anybody and needs no second step")
    until(lambda: c.address("sub.doubleclick.net") == WEB4, "the exception works")
    note("the exception works for the name and what is below it")
    p.change({"kind": "block.add", "domain": "news.example"})
    until(lambda: c.address("news.example") == "NXDOMAIN", "own block")
    note("an own block works")
    took = until(lambda: c.address("doubleclick.net") == "NXDOMAIN", "the exception ends by itself", 80)
    note(f"the exception ended by itself ({took:.0f} s later)")
    for kind, words in (("wrong-name", "a resolver with another certificate"), ("forged", "an answer with a wrong signature")):
        w.lab.internet.run(f"python3 /lab/internet.py resolver {kind}")
        cap = Capture(w.lab.isp, "wan0", "port 53")
        w.lab.gw.run("unbound-control -s /run/cavevpn-dns/1/control.sock flush_zone . >/dev/null; unbound-control -s /run/cavevpn-dns/1/control.sock flush_requestlist >/dev/null", check=False)
        got = c.address("web.example")
        check(got in ("SERVFAIL", "SILENT") and cap.stop() == [], f"{words} is refused ({got}), without an unencrypted second try")
    w.lab.internet.run("python3 /lab/internet.py resolver signed")
    until(lambda: c.address("web.example") == WEB4, "names work again", 60)


@test("P08-07 T19 E08-07")
def exit_server(w: World) -> None:
    lab, ex = w.lab, w.lab.exit
    things_of_others(ex)
    ex.run("systemd-run -q --unit=site sh -c 'while :; do echo site | nc -l -N -p 8443; done'; systemd-run -q --unit=old sh -c 'while :; do echo old | nc -l -N -p 2222; done'")
    w.exit_before = rules_of_others(ex)
    w.install(ex)
    k = Client(lab.admin)
    dry = w.ssh(EXIT4, "sudo cavectl exit init --dry-run --resolver-file /etc/lab/dns.json")
    check(re.search(r"Opens\s+udp/51820", dry) and re.search(r"Stays reachable\s+tcp/22\s+SSH", dry) and re.search(r"Closes for others\s+tcp/8443", dry) and "nothing was changed" in dry, "the dry run names the port that opens, SSH that stays, and services that close")
    check(not ex.ok("ip link show cavevpn0"), "after the dry run nothing has changed")
    r = w.ssh(EXIT4, f"sudo cavectl exit init --device-key {k.public} --ssh-port 2200", check=False)
    check("would be lost" in r, "an SSH port nobody listens on is refused before anything happens")
    r = w.ssh(EXIT4, f"sudo cavectl exit init --device-key {k.public} --yes", check=False)
    check("--expect-fingerprint" in r and not ex.ok("ip link show cavevpn0"), "--yes alone is refused")
    r = w.ssh(EXIT4, f"sudo cavectl exit init --device-key {k.public} --yes --expect-fingerprint AAAA-BBBB-CCCC-DDDD-EEEE-FFFF", check=False)
    check("not the fingerprint" in r and not ex.ok("ip link show cavevpn0"), "another fingerprint is refused")

    # The owner names a wrong port. New connections are refused, the open one
    # stays, and the server comes back by itself. Meanwhile somebody without
    # rights holds a lock on everything of ours that they can open, all the time.
    ex.write("/run/lab-grab.sh", """while :; do
  for f in /usr/bin/cavectl $(find /run /var/lib /etc /usr/lib/cavevpn /var/log -iname '*cavevpn*' 2>/dev/null); do
    flock -n "$f" sh -c 'echo "$0" >> /tmp/grabbed; exec sleep 1000' "$f" 2>/dev/null &
  done
  sleep 0.1
done
""")
    ex.run("systemd-run -q --unit=lab-grab --uid=nobody sh /run/lab-grab.sh")
    until(lambda: ex.ok("grep -q cavectl /tmp/grabbed"), "somebody holds our program", 20)
    stay = lab.admin.spawn(f"ssh -tt -o StrictHostKeyChecking=accept-new owner@{EXIT4} 'sudo cavectl exit init --device-key {k.public} --yes --expect-fingerprint {k.code()} --ssh-port 2222 --confirm-within 30s --resolver-file /etc/lab/dns.json; while :; do echo alive; sleep 1; done'")
    until(lambda: ex.ok("ip link show cavevpn0") and ex.ok("test -e /srv/owner/cavevpn-exit.json"), "the exit starts", 60)
    begin = time.monotonic()
    check(w.ssh(EXIT4, "echo in", check=False).strip() != "in", "with the wrong port a new SSH connection is refused")
    lines: list[bytes] = []
    threading.Thread(target=lambda: [lines.append(x) for x in stay.stdout], daemon=True).start()
    time.sleep(2)
    n = len(lines)
    time.sleep(3)
    check(len(lines) > n and b"alive" in lines[-1], "the SSH session that was open keeps working meanwhile")
    until(lambda: w.ssh(EXIT4, "echo in", check=False).strip().endswith("in"), "SSH works again by itself", 60)
    note(f"without confirmation SSH was back {time.monotonic() - begin:.0f} s after the setup")
    stay.kill()
    ex.run("systemctl stop lab-grab; rm -f /tmp/grabbed /run/lab-grab.sh")
    note("nobody without rights could hold that up")
    until(lambda: not ex.ok("ip link show cavevpn0") and not ex.ok("systemctl is-active -q cavevpn-net-helper"), "everything is gone", 20)
    check(not ex.ok("nft list table inet cavevpn"), "its rules are gone too")
    as_before(ex, w.exit_before, "the server is back in its earlier state, sysctl included")

    # The owner repeats the command, and at that moment the machine goes back.
    again = f"sudo cavectl exit init --device-key {k.public} --yes --expect-fingerprint {k.code()} --resolver-file /etc/lab/dns.json --out /tmp/again.json --confirm-within 60s"
    said = w.ssh(EXIT4, f"{again} --ssh-port 2222 && sudo rm /tmp/again.json && sudo systemctl start --no-block cavevpn-setup-undo.service && sleep 0.1 && {again}", check=False)
    waiting = json.loads(ex.run("cat /var/lib/cavevpn-setup/pending.json 2>/dev/null || echo '{}'"))
    check(waiting.get("previous", "") is None and w.ssh(EXIT4, "echo in", check=False).strip().endswith("in"), f"a setup that meets the way back waits for it, and takes nothing over from the wrong one {'' if 'previous' in waiting else said[-300:]}".strip())
    w.ssh(EXIT4, "sudo cavectl undo && sudo rm /tmp/again.json")
    as_before(ex, w.exit_before, "and it can be undone as well")
    ex.run("rm -f /srv/owner/cavevpn-exit.json")

    # The real one, typed by a person.
    out = w.ssh(EXIT4, f"sudo cavectl exit init --device-key {k.public} --resolver-file /etc/lab/dns.json --keep tcp/8443", answers="yes\\nyes\\n")
    check(k.code() in out and "cavevpn-exit.json" in out, "setup shows the fingerprint, asks, and names the file")
    check(ex.run("stat -c '%U %a' /srv/owner/cavevpn-exit.json").strip() == "owner 600", "the file belongs to the person who ran sudo, mode 600")
    f = json.loads(ex.run("cat /srv/owner/cavevpn-exit.json"))
    check(f["expectedEgressV4"] == EXIT4 and f["expectedEgressV6"] == EXIT6 and "private" not in json.dumps(f).lower(), "the file declares the expected addresses and holds no private key")
    master = "-o ControlMaster=auto -o ControlPath=/tmp/mux -o ControlPersist=60"
    r = w.ssh(EXIT4, "sudo cavectl exit confirm", check=False)
    check("Confirmed" in r, "a new SSH connection confirms")
    del master
    v4, v6 = ports(lab.internet, EXIT4, "22 53 80 443 853 2222 7443 7879 7880 8443"), ports(lab.internet, EXIT6, "22 53 2222 7879 7880")
    check(v4 == ["22", "8443"] and v6 == ["22"], f"from the Internet only SSH and the service that was kept answer: {v4}, IPv6 {v6}")
    udp = lab.internet.run(f"dig +time=1 +tries=1 @{EXIT4} web.example | grep -c 'no servers\\|timed out\\|refused'", check=False)
    check(udp.strip() != "0", "the name service of the exit does not answer the Internet")
    w.k = k
    c = Client(lab.admin, k.private)
    w.direct = c
    lab.admin.run(f"ip route add {EXIT4}/32 dev core0 2>/dev/null; ip route del 198.51.100.0/24 2>/dev/null; true")
    c.connect(f["endpoint"], f["exitPublicKey"], f["deviceAddresses"], f["tunnelDns"], f["mtu"])
    until(lambda: c.sees() == EXIT4, "the computer leaves through the exit")
    check(c.sees(6) == EXIT6, f"websites see the server for both families: {EXIT4}, {EXIT6}")
    check(c.address("web.example") == WEB4 and c.address("doubleclick.net") == "NXDOMAIN", "names are answered and filtered inside the tunnel")
    check(not c.m.ok(f"nc -z -w2 {f['tunnelDns'][0]} 22") and not c.m.ok("nc -z -w2 10.55.0.1 22"), "the tunnel gives no way into the server or its private networks")
    w.exit_file = f


@test("E08-07")
def exit_confirmation_needs_a_new_connection(w: World) -> None:
    """A session that shares an old connection must not count."""
    lab, ex = w.lab, w.lab.exit
    lab.admin.run("ip link set wg0 down; ip -6 route del default 2>/dev/null; ip route del default 2>/dev/null; true")
    mux = "-o ControlMaster=auto -o ControlPath=/tmp/mux -o ControlPersist=120"
    w.ssh(EXIT4, "true", more=mux)
    w.ssh(EXIT4, "sudo cavectl exit init --yes --device-key {0} --expect-fingerprint {1} --keep tcp/8443 --name Kept --out /tmp/second.json --confirm-within 60s".format(w.k.public, w.k.code()), more=mux)
    r = w.ssh(EXIT4, "sudo cavectl exit confirm", more=mux, check=False)
    check("older than the change" in r, "a second session over the old connection is refused")
    r = w.ssh(EXIT4, "sudo cavectl exit confirm", check=False)
    check("Confirmed" in r, "a really new connection is accepted")
    lab.admin.run("ssh -o ControlPath=/tmp/mux -O exit x 2>/dev/null; true")
    # Connected anew: a link that was down has lost its IPv6 address.
    f = w.exit_file
    w.direct.connect(f["endpoint"], f["exitPublicKey"], f["deviceAddresses"], f["tunnelDns"], f["mtu"])
    until(lambda: w.direct.sees() == EXIT4 and w.direct.sees(6) == EXIT6, "the computer is connected again, with both families")
    second = json.loads(ex.run("cat /tmp/second.json"))
    check(second["deviceAddresses"] == w.exit_file["deviceAddresses"] and second["exitPublicKey"] == w.exit_file["exitPublicKey"], "running init again keeps the key of the server and the place of the computer")


@test("T19")
def exit_restart(w: World) -> None:
    ex = w.lab.exit
    ex.run("rm -f /tmp/second.json")
    download = Download(w.direct.m)
    ex.write("/tmp/cavevpn.deb", w.deb)
    ex.run("dpkg -i /tmp/cavevpn.deb", timeout=120)
    download.goes_on("a download through the server went on while its package was installed again")
    ex.restart()
    began = time.monotonic()
    until(lambda: w.direct.sees() == EXIT4 and w.direct.sees(6) == EXIT6, "the computer is connected again after a restart of the server, with both families", 60)
    note(f"after a restart the server serves the same computer without help, with both families, {time.monotonic() - began:.0f} s after it was up")


@test("P09-03 T03")
def two_paths(w: World) -> None:
    lab, p, gw = w.lab, w.panel, w.lab.gw
    out = gw.run("cavectl exits prepare")
    key = re.search(r"--device-key (\S+)", out).group(1)
    code = re.search(r"\b([0-9A-F]{4}(?:-[0-9A-F]{4}){5})\b", out).group(1)
    w.ssh(EXIT4, f"sudo cavectl exit add --device-key {key} --label Home --yes --expect-fingerprint {code} --out home.json")
    gw.write("/tmp/home.json", lab.exit.run("cat /srv/owner/home.json"))
    server = w.exit_file["exitPublicKey"]
    import base64
    import hashlib
    h = hashlib.sha256(base64.b64decode(server)).hexdigest()[:24].upper()
    gw.run(f"cavectl exits import /tmp/home.json --label Server --yes --expect-fingerprint {h}")
    w.exit_id = p.ask("GET", "/v1/exits")["exits"][0]["id"]
    w.fresh()
    p.change({"kind": "profile.create", "name": "Away", "mode": "GATEWAY_EXIT", "exitId": w.exit_id, "filters": ["trackers", "ads"]})
    w.away = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["name"] == "Away")["id"]
    p.change({"kind": "group.create", "name": "Away", "profileId": w.away})
    w.group = next(x for x in p.ask("GET", "/v1/groups")["groups"] if x["name"] == "Away")["id"]
    s = p.change({"kind": "device.group", "deviceId": w.c1.id, "groupId": w.group})
    check(s["preview"]["affectedDevices"] == 1, "the preview counted one affected device")
    until(lambda: w.c1.sees() == EXIT4, "the first device leaves through the exit", 30)
    seen = [w.c1.sees(), w.c1.sees(6), w.c2.sees(), w.c2.sees(6)]
    check(seen == [EXIT4, EXIT6, HOME4, HOME6], f"at the same time websites see the exit for one device and the house for the other: {', '.join(seen)}")
    # Separate resolvers: what one asks is not in the memory of the other.
    w.c2.ask("check.example")
    first = w.c1.ask("check.example", more="+noall +answer +stats +norecurse")
    check("192.0" not in first and "\tA\t" not in first, "the memory of the name services is separate for each path")
    cap = Capture(lab.isp, "wan0", f"host {DNS4} or host 2001:db8:100::53")
    w.c1.ask("mouseflow.com")
    nothing(cap, "names of the device behind the exit do not even show their encrypted lookups to the provider")
    clean = Capture(lab.isp, "wan0", f"host {WEB4} or host {WEB6}")
    w.c1.sees(), w.c1.sees(6)
    check(clean.stop() == [], "the provider sees no connection of this device to the website")


# How a QUIC connection begins (RFC 9000, 17.2.2): the long header of an Initial
# of version 1, in one datagram of 1200 bytes. Nobody here speaks QUIC, so what
# follows the header is noise. It goes on whatever the network answers.
QUIC = r"""
import os, socket, sys, time
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
while True:
    try:
        s.sendto(b"\xc3\x00\x00\x00\x01\x08" + os.urandom(8) + b"\x00\x00\x44\x9e" + os.urandom(1182), (sys.argv[1], int(sys.argv[2])))
    except OSError:
        pass
    time.sleep(0.1)
"""


def busy(m: Machine) -> None:
    """Running TCP and UDP flows, first packets of QUIC, and a program that keeps asking."""
    calm(m)
    m.write("/lab/quic.py", QUIC)
    m.run(f"""systemctl reset-failed 2>/dev/null
systemd-run -q --unit=lab-flow-tcp sh -c 'while :; do curl -s -N http://{WEB4}/stream > /dev/null; sleep 0.2; done'
systemd-run -q --unit=lab-flow-tcp6 sh -c 'while :; do curl -s -6 -N http://[{WEB6}]/stream > /dev/null; sleep 0.2; done'
systemd-run -q --unit=lab-flow-udp sh -c 'while :; do echo x; sleep 0.1; done | nc -u {WEB4} 7000 > /dev/null'
systemd-run -q --unit=lab-flow-quic python3 /lab/quic.py {WEB4} 443
systemd-run -q --unit=lab-flow-dns sh -c 'while :; do dig +time=1 +tries=1 web.example > /dev/null; dig +time=1 +tries=1 $(date +%N).example > /dev/null; sleep 0.2; done'""")
    time.sleep(1.5)


def calm(m: Machine) -> None:
    m.run("systemctl stop 'lab-flow-*' 2>/dev/null; true", check=False)


# What the house may send while only the device behind the exit is active: the
# outer tunnel, and the lookups of the machine for its other profile. Port 8081
# belongs to a download of another device, whose path is the house.
LEAK = f"(host {WEB4} or host {WEB6} or port 53 or (udp port 7000) or (udp port 443)) and not tcp port 8081"


@test("T05 E09-01 P09-03")
def exit_fails(w: World) -> None:
    lab, c, p = w.lab, w.c1, w.panel
    busy(c.m)
    check("ESTAB" in c.m.run(f"ss -tn dst {WEB4}"), "TCP, UDP, first packets of QUIC and names are running")
    cap = Capture(lab.isp, "wan0", LEAK)
    lab.exit.run("ip link set core0 down")
    time.sleep(12)
    leaked = cap.stop()
    check(leaked == [], "for 12 s after the exit disappeared not one packet of the device left through the house, old connections included")
    check(c.sees() == "-" and c.sees(6) == "-" and c.address("never-asked.example") in ("SERVFAIL", "SILENT", "REFUSED"), "the device has no Internet and gets no new names, instead of another path")
    look = lambda: next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.away)["verdict"]
    took = until(lambda: "tunnel" in look()["missing"], "the panel says that the exit does not answer", 60)
    note(f"the panel says that the exit does not answer ({took:.0f} s after the check above)")
    check(w.c2.sees() == HOME4 and w.c2.address("web.example") == WEB4, "the other device keeps working")
    lab.exit.run("ip link set core0 up; /lab/net.sh")
    back = until(lambda: c.sees() == EXIT4, "the device is back when the exit is back", 60)
    note(f"after the exit returned the device was online in {back:.1f} s")
    calm(c.m)


@test("T05 negative")
def capture_can_see_a_leak(w: World) -> None:
    """The same test without the protection. It has to find packets."""
    lab, c, gw = w.lab, w.c1, w.lab.gw
    busy(c.m)
    lab.exit.run("ip link set core0 down")
    cap = Capture(lab.isp, "wan0", LEAK)
    # Exactly what the product prevents: no rules of ours, and the policy routes
    # of the profile replaced by the ordinary way out.
    gw.run("systemctl kill -s STOP cavevpn-net-helper; nft delete table inet cavevpn; ip rule | awk -F: '$1 >= 17700 && $1 < 17800 {print $1}' | while read n; do ip rule del priority $n; done; nft 'add table ip leak; add chain ip leak p { type nat hook postrouting priority 100; }; add rule ip leak p oifname wan0 masquerade'")
    c.sees()
    time.sleep(3)
    leaked = cap.stop()
    gw.run("nft delete table ip leak; systemctl kill -s CONT cavevpn-net-helper; cavectl repair", check=False)
    lab.exit.run("ip link set core0 up; /lab/net.sh")
    calm(c.m)
    check(len(leaked) > 0, f"with the protection removed the same capture sees the leak, for example: {leaked[0][:110] if leaked else ''}")
    until(lambda: c.sees() == EXIT4 and gw.ok("cavectl doctor"), "the gateway is protected again", 60)
    cap = Capture(lab.isp, "wan0", LEAK)
    c.sees()
    nothing(cap, "after the repair the capture is empty again")


@test("T04 E09-02")
def one_family(w: World) -> None:
    lab, c = w.lab, w.c1
    ex = lab.exit
    ex.run("ip -6 route del default; ip -6 addr del 2001:db8:9::9/64 dev core0")
    cap = Capture(lab.isp, "wan0", f"host {WEB6} or host {WEB4}")
    check(c.sees() == EXIT4 and c.sees(6) == "-", "with an exit that lost IPv6, IPv4 works and IPv6 has no way out")
    nothing(cap, "IPv6 did not take the way through the house, which has it")
    ex.run("/lab/net.sh")
    until(lambda: c.sees(6) == EXIT6, "IPv6 through the exit again", 40)
    # An exit that never had IPv6.
    p = w.panel
    f = dict(w.exit_file)
    out = lab.gw.run("cavectl exits prepare")
    key = re.search(r"--device-key (\S+)", out).group(1)
    code = re.search(r"\b([0-9A-F]{4}(?:-[0-9A-F]{4}){5})\b", out).group(1)
    w.ssh(EXIT4, f"sudo cavectl exit add --device-key {key} --label V4 --yes --expect-fingerprint {code} --out v4.json")
    g = json.loads(lab.exit.run("cat /srv/owner/v4.json"))
    for k in ("deviceAddresses", "allowedIps", "tunnelDns"):
        g[k] = [x for x in g[k] if ":" not in x]
    del g["expectedEgressV6"], f
    lab.gw.write("/tmp/v4.json", json.dumps(g))
    lab.gw.run("printf 'yes\\n' | script -qec 'cavectl exits import /tmp/v4.json --label OnlyV4' /dev/null")
    eid = next(e for e in p.ask("GET", "/v1/exits")["exits"] if e["label"] == "OnlyV4")
    check(eid["families"] == ["v4"], "the panel says that this exit carries only IPv4")
    w.fresh()
    p.change({"kind": "profile.create", "name": "V4", "mode": "GATEWAY_EXIT", "exitId": eid["id"], "filters": []})
    v4 = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["name"] == "V4")["id"]
    p.change({"kind": "group.profile", "groupId": w.group, "profileId": v4})
    until(lambda: c.sees() == EXIT4, "IPv4 through it", 30)
    cap = Capture(lab.isp, "wan0", f"host {WEB6}")
    begin = time.monotonic()
    check(c.sees(6) == "-" and time.monotonic() - begin < 2, "IPv6 is refused at once, so programs do not wait for a timeout")
    nothing(cap, "and nothing of it reached the provider")
    w.fresh()
    p.change({"kind": "group.profile", "groupId": w.group, "profileId": w.away})
    p.change({"kind": "profile.delete", "profileId": v4})
    lab.gw.run(f"cavectl exits remove {eid['id']} --yes")
    until(lambda: c.sees() == EXIT4, "back on the first exit", 30)


@test("E09-05")
def small_packets(w: World) -> None:
    """A provider whose lines carry less than Ethernet, as PPPoE does."""
    lab, gw, ex, isp = w.lab, w.lab.gw, w.lab.exit, w.lab.isp
    size = 3_000_000
    down = lambda c, v: c.m.run(f"curl -s -m 20 -{v} -o /dev/null -w '%{{size_download}}' http://{WEB4 if v == 4 else f'[{WEB6}]'}/bytes/{size}", check=False).strip()
    up = lambda c, v: c.m.run(f"head -c {size} /dev/zero | curl -s -m 20 -{v} -H 'Expect:' --data-binary @- http://{WEB4 if v == 4 else f'[{WEB6}]'}/", check=False).strip()

    def both(c: Client, where: str) -> None:
        for v in (4, 6):
            got = down(c, v), up(c, v)
            check(got == (str(size), str(size)), f"{where}: {size // 1_000_000} MB go both ways over IPv{v} {got}")

    count = lambda m, name: int(m.run(f"nstat -az {name} | awk '/{name}/ {{print $2}}'"))
    narrow = lambda *to: "; ".join(f"ip {'-6 ' if ':' in a else ''}route add {a} dev {dev} mtu lock 1300" for a, dev in to)
    wide = lambda *to: "; ".join(f"ip {'-6 ' if ':' in a else ''}route del {a} dev {dev}" for a, dev in to)

    # The network card itself. Only for the way through the house: the bridge
    # between these containers puts fragments together again and then loses
    # them in front of a card that carries less than the bridge does.
    for m in (gw, isp):
        m.run("ip link set wan0 mtu 1300")
    try:
        check("1300" in isp.run("ping -M do -c 1 -W 1 -s 1400 192.0.2.2 2>&1", check=False), "the line of the house carries only 1300 bytes")
        both(w.c2, "through the house")
    finally:
        for m in (gw, isp):
            m.run("ip link set wan0 mtu 1500")
    # A router further away answers that a packet is too big, as real ones do.
    far = ((f"{WEB4}/32", "core0"), (f"{WEB6}/128", "core0"))
    isp.run(narrow(*far))
    try:
        check("1300" in isp.run(f"ping -M do -c 1 -W 1 -s 1400 {WEB4} 2>&1", check=False), "a line close to the website carries only 1300 bytes")
        both(w.c2, "through the house")
        both(w.c1, "through the exit")
    finally:
        isp.run(wide(*far))
    # Between the house and the exit server. Encrypted packets are split there.
    between = ((f"{EXIT4}/32", "core0"), ("192.0.2.2/32", "wan0"))
    isp.run(narrow(*between))
    try:
        was = count(isp, "IpFragOKs")
        both(w.c1, "through the exit, over a narrow line to it")
        check(count(isp, "IpFragOKs") - was > 1000, f"the provider split {count(isp, 'IpFragOKs') - was} encrypted packets on the way")
    finally:
        isp.run(wide(*between))
    # Packets larger than Ethernet arrive in pieces at both machines.
    ns = gw.run("ip netns | awk '/^cavevpn-x/ {print $1; exit}'").strip()
    inside = f"ip netns exec {ns} "
    link = gw.run(inside + "ip -o link show type wireguard | awk -F': ' '{print $2; exit}'").strip()
    server = ex.run("ip -o -4 addr show cavevpn0 | awk '{print $4}'").split("/")[0]
    try:
        ex.run("ip link set cavevpn0 mtu 2800"), gw.run(f"{inside}ip link set {link} mtu 2800")
        was = [count(m, "IpReasmOKs") for m in (gw, ex)]
        check("3 received" in gw.run(f"{inside}ping -c 3 -i 0.3 -W 1 -s 2500 -M dont {server}", check=False), "large packets go to the exit server and back")
        now = [count(m, "IpReasmOKs") - n for m, n in zip((gw, ex), was)]
        check(min(now) >= 3, f"the gateway and the exit server put the pieces together: {now}")
    finally:
        ex.run("ip link set cavevpn0 mtu 1420"), gw.run(f"{inside}ip link set {link} mtu 1420")


@test("E09-04")
def same_addresses(w: World) -> None:
    """A network of the machine has the addresses of the tunnel."""
    gw = w.lab.gw
    ours = gw.run("ip -br -4 addr show cavevpn0 | awk '{print $3}'").strip()
    refused = gw.run("cavectl setup --dry-run --yes --tunnel 10.55.0.0/24", check=False)
    check("already in use" in refused, "the setup refuses a range that another tunnel of the machine has")
    wide = ".".join(ours.split(".")[:2]) + ".0.0/16"
    check("addresses of the tunnel" not in gw.run("cavectl doctor", check=False), "nothing meets the tunnel at first")
    gw.run(f"ip link add lab-late type dummy; ip link set lab-late up; ip route add {wide} dev lab-late")
    try:
        said = gw.run("cavectl doctor", check=False)
        check(wide in said and "addresses of the tunnel" in said, f"cavectl doctor names a network that came later: {wide}")
        check(w.c2.sees() == HOME4, "the devices go on, because the tunnel is the more exact route")
    finally:
        gw.run("ip link del lab-late")


@test("E09-07")
def foreign_routes(w: World) -> None:
    """More specific routes on the gateway, as a hostile DHCP server hands them out."""
    lab, gw, c = w.lab, w.lab.gw, w.c1
    routes = [f"{WEB4}/32", "0.0.0.0/1", "128.0.0.0/1"]
    cap = Capture(lab.isp, "wan0", LEAK)
    try:
        for r in routes:
            gw.run(f"ip route add {r} via 192.0.2.1 dev wan0")
        gw.run(f"ip -6 route add {WEB6}/128 via $(ip -6 route show default | awk '{{print $3; exit}}') dev wan0")
        check(gw.run(f"ip route show {WEB4}/32").strip() != "" and "via 192.0.2.1 dev wan0" in gw.run(f"ip route get {WEB4}"), "the machine itself follows the foreign route")
        check(c.sees() == EXIT4 and c.sees(6) == EXIT6, "the device behind the exit does not")
        time.sleep(3)
        check(c.sees() == EXIT4 and c.sees(6) == EXIT6, "also after the next check of the helper")
        nothing(cap, "and nothing of it left through the house")
    finally:
        for r in routes:
            gw.run(f"ip route del {r} dev wan0", check=False)
        gw.run(f"ip -6 route del {WEB6}/128 dev wan0", check=False)


@test("E09-01 E09-08")
def quick_return(w: World) -> None:
    """A group leaves an exit and is back within a minute, while connections of
    the name service are still open because nobody answers. The tunnel of before
    must be gone, or two tunnels with one key fight for the session."""
    lab, p, c, gw = w.lab, w.panel, w.c1, w.lab.gw
    ports = lambda: set(re.findall(r"0\.0\.0\.0:(\d+)", gw.run("ss -Huanp | grep -v users:")))
    begun = "udp dst port 51820 and dst host %s and udp[8] = 1" % EXIT4  # who asks for a new session
    before = len(ports())
    w.fresh()
    c.ask(f"n{time.monotonic_ns()}.example")
    lab.internet.run("kill -STOP $(cat /lab/dns.pid)")
    try:
        p.change({"kind": "group.profile", "groupId": w.group, "profileId": "home"})
        away = len(ports())
        check(away == before - 1, f"the tunnel to the exit is gone as soon as nobody uses it: {before} kernel tunnels before, {away} after")
        cap = Capture(lab.isp, "wan0", begun)
        # The provider stays silent until the exit is in use again.
        change = threading.Timer(1.5, lambda: lab.internet.run("kill -CONT $(cat /lab/dns.pid)"))
        change.start()
        p.change({"kind": "group.profile", "groupId": w.group, "profileId": w.away})
        change.join()
        until(lambda: c.sees() == EXIT4, "through the exit again", 30)
        said = c.m.run(f"ping -D -i 0.1 -w 40 {WEB4}", check=False)
        at = [float(x) for x in re.findall(r"^\[([\d.]+)\].* ttl=", said, re.M)]
        gap = max((b - a for a, b in zip(at, at[1:])), default=99)
        check(len(at) > 300 and gap < 1, f"for 40 s after the return every ping is answered, longest pause {gap:.1f} s")
        sources = set(re.findall(r"IP \S+\.(\d+) > ", "\n".join(cap.stop())))
        check(len(sources) == 1 and len(ports()) == before, f"only one tunnel speaks with the exit, from port {', '.join(sources)}")
    finally:
        lab.internet.run("kill -CONT $(cat /lab/dns.pid)", check=False)


@test("E09-09")
def address_check(w: World) -> None:
    lab, p, c = w.lab, w.panel, w.c1
    w.fresh()
    p.change({"kind": "verifier.set", "url": "https://check.example/"})
    p.ask("POST", f"/v1/profiles/{w.away}/check")
    seen = p.ask("GET", "/v1/exits")["exits"][0]["seen"]
    check(seen and seen.get("v4") == EXIT4 and seen.get("v6") == EXIT6, "the owner's service confirms what websites see for both families")
    w.lists()
    p.change({"kind": "profile.create", "name": "All", "mode": "GATEWAY_EXIT", "exitId": w.exit_id, "filters": ["malware", "phishing", "trackers", "ads"], "combined": True})
    w.all = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["name"] == "All")["id"]
    p.change({"kind": "group.profile", "groupId": w.group, "profileId": w.all})
    until(lambda: c.sees() == EXIT4, "combined protection carries the device", 30)
    view = p.ask("POST", f"/v1/profiles/{w.all}/check")
    check(view["verdict"]["complete"] and view["gate"] == "open", "combined protection is complete: " + ", ".join(f"{x['name']} {x['result']['status']}" for x in view["verdict"]["checks"]))
    lab.internet.run("iptables -V >/dev/null 2>&1; nft 'add table inet stop; add chain inet stop c { type filter hook input priority 0; }; add rule inet stop c tcp dport 443 drop'")
    p.raw("POST", f"/v1/profiles/{w.all}/check")
    view = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.all)
    found = ", ".join(f"{x['name']} {x['result']['status']} {x['result'].get('code') or ''}".strip() for x in view["verdict"]["checks"])
    check(view["gate"] == "open", f"when only the service that checks the address is down, the path stays open: gate {view['gate']}, {found}")
    said = c.m.run(f"curl -sS -m 4 -w ' after %{{time_total}} s' http://{WEB4}/ 2>&1", check=False).strip()
    check(said.startswith(EXIT4 + " "), f"and websites keep answering: {said}")
    lab.internet.run("nft delete table inet stop; echo 203.0.113.200 > /lab/lie")
    p.raw("POST", f"/v1/profiles/{w.all}/check")
    until(lambda: next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.all)["gate"] == "closed", "another address closes combined protection", 30)
    view = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.all)
    check("address" in view["verdict"]["missing"] and c.sees() == "-", "when websites see another address, combined protection closes and says why")

    # Now the service is silent. Nothing but its right answer may open the path.
    lab.internet.run("nft 'add table inet stop; add chain inet stop c { type filter hook input priority 0; }; add rule inet stop c tcp dport 443 drop'")
    gw = lab.gw
    cap = Capture(lab.isp, "wan0", LEAK)
    # What the device asks websites through the exit is counted at the website.
    got = Capture(lab.internet, "core0", f"tcp dst port 80 and src host {EXIT4}")

    def closed(what: str, seconds: float) -> None:
        end, tries = time.monotonic() + seconds, 0
        while time.monotonic() < end:
            seen, tries = c.m.run(f"curl -s -m 1 http://{WEB4}/ || echo -", check=False).strip(), tries + 1
            if seen != "-":
                raise Failed(f"NOT TRUE: {what}: a website answered and saw {seen}")
        view = next(x for x in w.panel.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.all)
        check(view["gate"] == "closed" and "address" in view["verdict"]["missing"], f"{what}: {tries} tries in {seconds:.0f} s, none got through")

    p.raw("POST", f"/v1/profiles/{w.all}/check")
    closed("a silent service does not make a wrong address right", 5)
    gw.run("systemctl restart cavevpn-net-helper")
    closed("nor does a restart of the helper", 20)
    gw.restart()
    w.panel = p = w.sign_in(gw)
    c.m.run("ping -c 2 -W 1 10.83.0.1", check=False)  # the device notices that the gateway is back
    closed("nor does a restart of the machine", 20)
    nothing(cap, "and in all that time nothing of the device left through the house")
    check(got.stop() == [], "and nothing of it reached the website through the exit")

    # The same server once more, as another exit that nobody saw at a wrong address.
    w.fresh()
    key = re.search(r"--device-key (\S+)", gw.run("cavectl exits prepare")).group(1)
    w.ssh(EXIT4, f"sudo cavectl exit add --device-key {key} --label Second --yes --expect-fingerprint {code_of(key)} --out second.json")
    text = lab.exit.run("cat /srv/owner/second.json")
    gw.write("/tmp/second.json", text)
    gw.run(f"cavectl exits import /tmp/second.json --label Second --yes --expect-fingerprint {code_of(json.loads(text)['exitPublicKey'])}")
    second = next(x["id"] for x in p.ask("GET", "/v1/exits")["exits"] if x["label"] == "Second")
    move = lambda to: p.change({"kind": "profile.update", "profileId": w.all, "exitId": to})
    move(second)
    took = until(lambda: c.sees() == EXIT4, "an exit that was never wrong is open", 20)
    note(f"after a change to another exit the device is online ({took:.0f} s), because the wrong address belongs to the exit of before")
    move(w.exit_id)
    closed("back on the first exit it is closed as before", 5)
    lab.internet.run("nft delete table inet stop; rm /lab/lie")
    p.raw("POST", f"/v1/profiles/{w.all}/check")
    until(lambda: c.sees() == EXIT4, "open again with the right address", 40)
    note("the right address opens it at once")
    lab.internet.run("echo 203.0.113.200 > /lab/lie")
    w.fresh()
    move(second)
    took = until(lambda: next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.all)["gate"] == "closed", "the next exit is asked about at once", 20)
    check(took < 5, f"that the exit of before was right does not help the next one: closed {took:.1f} s after the change")
    lab.internet.run("rm /lab/lie")
    move(w.exit_id)
    until(lambda: c.sees() == EXIT4, "through the first exit again", 40)
    # A device that has sent nothing since the restart of the machine needs up to
    # 15 seconds for a new handshake. That must not count against what follows.
    until(lambda: w.c2.sees() == HOME4, "the other device after the restart of the machine", 40)

    # The list of wrong addresses gets damaged. Nobody knows then which exits
    # were wrong, so they are closed until they are seen right again.
    folder = "/var/lib/cavevpn-net"
    check(gw.run(f"cat {folder}/wrong-addresses.json").strip() != "", "the helper keeps the list on the disk")
    lab.internet.run("nft 'add table inet stop; add chain inet stop c { type filter hook input priority 0; }; add rule inet stop c tcp dport 443 drop'")
    gw.run(f"systemctl stop cavevpn-net-helper; printf '[{{\"exitId\"' > {folder}/wrong-addresses.json; systemctl start cavevpn-net-helper")
    closed("with a damaged list full protection is closed", 10)
    check(w.c2.sees() == HOME4, "and everything else goes on")
    kept = gw.run(f"cd {folder}; ls | grep damaged").split()
    check(len(kept) == 1 and gw.run(f"cat {folder}/{kept[0]}") == '[{"exitId"', "the damaged file is kept under another name")
    said = gw.run("cavectl doctor", check=False)
    check(f"{folder}/{kept[0]}" in said, "cavectl doctor names it")
    gw.run("systemctl restart cavevpn-net-helper")
    closed("nor does another restart open it", 5)
    check(gw.run(f"ls {folder} | grep -c damaged").strip() == "1", "the list is whole again after that")
    lab.internet.run("nft delete table inet stop")
    p.raw("POST", f"/v1/profiles/{w.all}/check")
    until(lambda: c.sees() == EXIT4, "open again when the address is seen right", 40)
    note("the right address opens it at once")
    gw.run(f"rm {folder}/{kept[0]}")
    check("damaged" not in gw.run("cavectl doctor", check=False), "without the file the doctor has nothing to say about it")
    w.fresh()
    gw.run(f"cavectl exits remove {second} --yes")
    w.ssh(EXIT4, f"sudo cavectl exit remove --yes --device {code_of(key)}")
    w.fresh()
    p.change({"kind": "verifier.set", "url": ""})


@test("E09-01 P09-06")
def silent_provider(w: World) -> None:
    """The encrypted name service answers late once, then not at all, and then
    the exit goes too. Combined protection may close only for the last one."""
    lab, p, c, gw = w.lab, w.panel, w.c1, w.lab.gw
    provider = lambda signal: lab.internet.run(f"kill -{signal} $(cat /lab/dns.pid)")
    look = lambda: next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == w.all)
    upstream = lambda: next(x["result"]["status"] for x in look()["verdict"]["checks"] if x["name"] == "upstream")
    says = lambda since: re.findall(r"combined protection is not proven.*", gw.run(f"journalctl -u cavevpn-net-helper --since @{since} -o cat --no-pager"))
    until(lambda: look()["gate"] == "open" and upstream() == "pass" and c.sees() == EXIT4, "combined protection is complete at the start", 40)

    def closed_during(seconds: float, at: float = 0, do=lambda: None) -> list:
        """When the path was closed, and why, with something done on the way."""
        out, begin = [], time.monotonic()
        while time.monotonic() - begin < seconds:
            if at and time.monotonic() - begin >= at:
                at = 0
                do()
            now = look()
            if now["gate"] != "open":
                out.append([round(time.monotonic() - begin, 1), now["verdict"]["missing"]])
            time.sleep(0.4)
        return out

    try:
        calm(c.m)
        c.m.run(f"rm -f /tmp/flow; systemd-run -q --unit=lab-flow-film sh -c 'curl -s -N http://{WEB4}/stream > /tmp/flow'; sleep 1")
        # 50 ms steps for 12 s: the longest time in which nothing arrived.
        pauses = "a=0; g=0; m=0; i=0; while [ $i -lt 240 ]; do b=$(stat -c %s /tmp/flow); if [ $b = $a ]; then g=$((g+1)); [ $g -gt $m ] && m=$g; else g=0; fi; a=$b; i=$((i+1)); sleep 0.05; done; echo longest $m; pgrep -x curl >/dev/null && echo alive"
        since = gw.run("date +%s").strip()
        inside = gw.run("ip netns | awk '/^cavevpn-x/ {print $1; exit}'").strip()
        questions = gw.spawn(f"ip netns exec {inside} timeout 11 tcpdump -l -nn -tt -i lo 'udp dst port 53' 2>/dev/null")
        watch = c.m.spawn(pauses)
        time.sleep(0.5)
        provider("STOP")
        # A new address anywhere on the machine makes the gateway look at once.
        gw.run("ip addr add 10.83.99.9/32 dev lo; ip addr del 10.83.99.9/32 dev lo")
        shut = closed_during(10, at=4, do=lambda: provider("CONT"))
        said = watch.communicate(timeout=60)[0].decode()
        check(not shut and not says(since), f"one late answer does not close combined protection: closed at {shut}, log {says(since)}")
        asked: dict[str, list[float]] = {}
        for at, to in re.findall(r"^([\d.]+) .* > ([\d.]+)\.53: .*SOA\? \. ", questions.communicate(timeout=60)[0].decode(), re.M):
            asked.setdefault(to, []).append(float(at))
        waited = max((b - a for v in asked.values() for a, b in zip(v, v[1:]) if b - a < 4), default=0)
        check(waited > 2.5, f"the answer of the provider was late, so the gateway asked a second time after {waited:.1f} s")
        gap = int(re.search(r"longest (\d+)", said).group(1)) * 50
        check("alive" in said and gap < 1000, f"a download went on meanwhile, its longest pause was {gap} ms")

        cap = Capture(lab.isp, "wan0", LEAK)
        watch = c.m.spawn(pauses.replace("-lt 240", "-lt 500"))
        provider("STOP")
        took = until(lambda: upstream() == "fail", "the panel says that the provider does not answer", 40)
        note(f"the panel says that the provider does not answer after {took:.0f} s")
        shut = closed_during(25)
        check(not shut and not says(since), f"without the provider for longer the path stays open: closed at {shut}, log {says(since)}")
        check(p.ask("GET", "/v1/status")["state"] == "attention", "and the overview asks for attention")
        got = c.address(f"n{int(time.time())}.example")
        check(got in ("SERVFAIL", "SILENT"), f"a new name gets no answer, and nobody else is asked ({got})")
        check(c.address("doubleclick.net") == "NXDOMAIN", "the filters go on")
        said = watch.communicate(timeout=90)[0].decode()
        gap = int(re.search(r"longest (\d+)", said).group(1)) * 50
        check("alive" in said and gap < 1000, f"the download went on, its longest pause was {gap} ms")
        seen = c.sees()
        check(seen == EXIT4, f"a new connection to an address leaves through the exit: {seen}")

        # An exit of somebody else may run no name service, and nobody may be
        # downloading. Then only WireGuard itself says that it is there.
        calm(c.m)
        lab.exit.run("nft 'add table inet quiet; add chain inet quiet c { type filter hook input priority -300; }; add rule inet quiet c iifname cavevpn0 udp dport 53 drop'")
        shut = closed_during(45)
        check(not shut, f"an exit that answers no question itself stays proven by WireGuard alone: closed at {shut}")
        provider("CONT")
        until(lambda: upstream() == "pass", "the provider answers again", 40)
        provider("STOP")
        shut = closed_during(60)
        lasted = shut[-1][0] - shut[0][0] if shut else 0
        check(lasted < 20 and look()["gate"] == "open", f"when the outage begins with such an exit, the path is closed for {lasted:.0f} s and then open again")
        lab.exit.run("nft delete table inet quiet")
        provider("CONT")
        until(lambda: upstream() == "pass", "the provider answers again", 40)

        # A provider that answers with false signatures is not silent, it is wrong.
        lab.internet.run("python3 /lab/internet.py resolver false-root")
        took = until(lambda: look()["gate"] == "closed", "false signatures close the path", 40)
        check("resolver" in look()["verdict"]["missing"] and c.sees() == "-", f"a provider whose answers have false signatures closes the path after {took:.0f} s")
        lab.internet.run("python3 /lab/internet.py resolver signed")
        took = until(lambda: look()["gate"] == "open" and c.sees() == EXIT4, "true signatures open it", 120)
        note(f"with true signatures the path is open again after {took:.0f} s")
        # A resolver that has just started knows no key yet. That is silence too.
        provider("STOP")
        gw.run("systemctl restart 'cavevpn-resolver@*'")
        until(lambda: upstream() == "fail", "the new resolver is without a provider", 40)
        shut = closed_during(30)
        lasted = shut[-1][0] - shut[0][0] if shut else 0
        check(lasted < 20 and look()["gate"] == "open", f"a resolver that starts without its provider does not count as wrong: closed for {lasted:.0f} s, then open")

        lab.exit.run("ip link set core0 down")
        took = until(lambda: look()["gate"] == "closed", "without the provider and without the exit the path closes", 60)
        check("tunnel" in look()["verdict"]["missing"], f"when the exit goes as well, the path closes after {took:.0f} s and the panel names the tunnel")
        check(c.sees() == "-", "the device has no Internet then")
        nothing(cap, "and in all that time nothing of the device left through the house")
        lab.exit.run("ip link set core0 up; /lab/net.sh")
        took = until(lambda: look()["gate"] == "open" and c.sees() == EXIT4, "with the exit back the path opens, although the provider is still silent", 90)
        note(f"with the exit back the path is open after {took:.0f} s, although the provider is still silent")
        provider("CONT")
        until(lambda: upstream() == "pass" and c.address("web.example") == WEB4, "names work again", 60)
    finally:
        lab.internet.run("kill -CONT $(cat /lab/dns.pid)", check=False)
        lab.exit.run("nft delete table inet quiet; ip link set core0 up; /lab/net.sh", check=False)
        calm(c.m)


# ------------------------------------------------------------------ a long video

LINE4 = "203.0.113.78"  # what websites see of a machine at home without a VPN
OTHER4, OTHER6 = "203.0.113.10", "2001:db8:9::10"  # a second exit server, which nobody chooses
DELAY, RATE = 18, 300  # milliseconds and Mbit/s of the provider's lines
VIDEOS = {"tcp": 25, "udp": 8}  # Mbit/s, all at the same time on every path
QUIET = "The numbers come from a lab on one computer. They say nothing about a real line."


class Way:
    """One path, and the machine that watches over it."""

    def __init__(self, name: str, m: Machine, port: int, near: str, sees: set[str], tunnel: str = "", link: str = "lan0") -> None:
        self.name, self.m, self.port, self.near, self.sees, self.tunnel = name, m, port, near, sees, tunnel
        self.families = "--family 4" + (" --family 6" if any(":" in a for a in sees) else "")
        mac = m.run(f"cat /sys/class/net/{link}/address").strip()
        # What this machine itself sends: everything but its tunnel, and the
        # small talk every card has with its own network.
        host, _, at = tunnel.rpartition(":")
        self.past = f"ether src {mac} and (ip or ip6)" + (f" and not (udp and dst host {host} and dst port {at})" if tunnel else "") + " and not ip6[6] == 0 and not (icmp6 and ip6[40] >= 130 and ip6[40] <= 143)"

    def start(self, tag: str, what: str, begin: float, seconds: float, more: str) -> None:
        who = "--uid=1000 --gid=1000 " if isinstance(self.m, Desktop) else ""
        self.m.run(f"rm -f /tmp/{tag}.json; systemctl reset-failed 2>/dev/null; systemd-run -q {who}--unit=lab-flow-{tag} python3 /lab/player.py {what} --begin {begin} --seconds {seconds} --out /tmp/{tag}.json {more}")

    def probe(self, tag: str, begin: float, seconds: float) -> None:
        self.start(tag, "probe", begin, seconds, f"--far {WEB4} --port {self.port} --near {self.near}")

    def result(self, tag: str) -> dict:
        until(lambda: self.m.ok(f"test -s /tmp/{tag}.json"), f"{tag} of {self.name} ends", 60)
        return json.loads(self.m.run(f"cat /tmp/{tag}.json"))

    def pull(self, size: int) -> float:
        """Mbit/s of one large download."""
        cmd = f"curl -s -m 120 -o /dev/null -w '%{{size_download}} %{{time_starttransfer}} %{{time_total}}' http://{WEB4}:{self.port}/0/{size}"
        got, first, total = map(float, (self.m.person(cmd) if isinstance(self.m, Desktop) else self.m.run(cmd)).split())
        if got != size:
            raise Failed(f"{self.name}: a download ended after {got:.0f} bytes")
        return size * 8 / 1e6 / (total - first)


def code_of(public: str) -> str:
    import base64
    import hashlib
    return hashlib.sha256(base64.b64decode(public)).hexdigest()[:24].upper()


def house_router(lab: Lab) -> None:
    """Machines at home that do not use the gateway go out as they always did:
    through a router, over a line of the same kind."""
    isp = lab.isp
    docker("network", "connect", "--ip", "10.83.10.1", "--ip6", "fd83:10::1", PREFIX + "lan", isp.id)
    isp.run(f"""set -e; i=$(ip -o -4 addr show | awk '$4 ~ /^10\\.83\\.10\\./ {{print $2; exit}}'); ip link set $i down; ip link set $i name lan0; ip link set lan0 up
# A card that goes down loses its IPv6 address.
ip -6 addr replace fd83:10::1/64 dev lan0 nodad
ip addr replace {LINE4}/32 dev core0
nft 'add table ip house; add chain ip house post {{ type nat hook postrouting priority 90; }}; add rule ip house post ip saddr 10.83.10.0/24 oifname core0 snat to {LINE4}'
ip route replace 9.9.9.9/32 via {WEB4}; ip route replace 149.112.112.112/32 via {WEB4}; ip -6 route replace 2620:fe::/48 via {WEB6}""")


def no_house_router(lab: Lab) -> None:
    # Docker does not find a card again that has another name now, and leaves it there.
    lab.isp.run(f"tc qdisc del dev wan0 root; nft delete table ip house; ip addr del {LINE4}/32 dev core0; ip link del lan0; true", check=False)
    docker("network", "disconnect", "-f", PREFIX + "lan", lab.isp.id, check=False)


def lines(more: str = "") -> str:
    """Both lines carry the whole delay on the way to the house. A round trip is
    the same as with half of it on each way."""
    return "; ".join(f"tc qdisc replace dev {dev} root netem delay {DELAY}ms rate {RATE}mbit limit 1000 {more}" for dev in ("wan0", "lan0"))


def other_exit(w: World, key: str) -> Machine:
    """A second exit server. The owner has it, and nobody chooses it."""
    m = start("exit2", {"core": 8}, BOOT["exit"].replace(EXIT4, OTHER4).replace(EXIT6, OTHER6))
    ssh_server(m, w.lab.admin.run("cat /root/.ssh/id_ed25519.pub").strip())
    w.install(m)
    w.ssh(OTHER4, f"sudo cavectl exit init --device-key {key} --yes --expect-fingerprint {code_of(key)} --resolver-file /etc/lab/dns.json --out computer.json")
    if "Confirmed" not in w.ssh(OTHER4, "sudo cavectl exit confirm", check=False):
        raise Failed("the second exit server was not confirmed")
    return m


def computer_with_exits(w: World) -> tuple[Desktop, Machine, dict[str, str], str]:
    """The desktop's service with both exits, connected straight to the first."""
    lab = w.lab
    lab.internet.write("/lab/internet.py", (HERE / "internet.py").read_text(), "755")
    lab.internet.run("python3 /lab/internet.py quad9")
    pc = Desktop(lab.internet.run("ldns-key2ds -n -2 /lab/root.key").strip().replace("\t", " "))
    w.lab_files(pc)
    pc.run("systemctl restart cavevpn-agent")
    until(lambda: pc.refuses("core.snapshot", {}) == "", "the service answers", 30)
    ids: dict[str, str] = {}

    def bring(label: str, text: str) -> None:
        draft = pc.ask("exits.inspect", {"format": "cavevpn-exit", "content": text})
        ids[label] = pc.ask("exits.save", {"handle": draft["handle"], "label": label, "locationId": None, "locationKind": "unknown"})["exitId"]

    key = pc.ask("exits.deviceKey", {})["publicKey"]
    w.ssh(EXIT4, f"sudo cavectl exit add --device-key {key} --label Computer --yes --expect-fingerprint {code_of(key)} --out computer.json")
    file = lab.exit.run("cat /srv/owner/computer.json")
    bring("chosen", file)
    m = other_exit(w, pc.ask("exits.deviceKey", {})["publicKey"])
    bring("other", m.run("cat /srv/owner/computer.json"))
    pc.ask("resolver.setUpstream", {"resolverId": "quad9-secured"})
    # Both exits are allowed. The preset for a film promises to keep the one in use.
    pc.ask("profiles.save", {"profile": {"profileId": "film", "displayName": "Film", "routingMode": "DIRECT", "dnsPolicy": "local-filter", "failureMode": "strict", "preferredExitId": None, "allowedExitIds": list(ids.values()), "lanAccess": False, "preset": "movie", "revision": 0, "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}}})
    o = pc.ask("run", "connection.connect", {"profileId": "film", "exitId": ids["chosen"]})
    check(o["result"] == "ok", f"the computer connects straight to the exit: {o.get('reasonCode') or 'ok'}")
    until(lambda: pc.ask("core.snapshot", {})["state"] == "EXIT_ACTIVE", "all checks of the app pass", 60)
    return pc, m, ids, json.loads(file)["tunnelDns"][0]


def second_exit_on_the_gateway(w: World, server: Machine) -> str:
    """In use by a group of its own, so its tunnel is up all the time."""
    p, gw = w.panel, w.lab.gw
    key = re.search(r"--device-key (\S+)", gw.run("cavectl exits prepare")).group(1)
    w.ssh(OTHER4, f"sudo cavectl exit add --device-key {key} --label Home --yes --expect-fingerprint {code_of(key)} --out home.json")
    text = server.run("cat /srv/owner/home.json")
    gw.write("/tmp/other.json", text)
    gw.run(f"cavectl exits import /tmp/other.json --label Other --yes --expect-fingerprint {code_of(json.loads(text)['exitPublicKey'])}")
    w.fresh()
    exit_id = next(x["id"] for x in p.ask("GET", "/v1/exits")["exits"] if x["label"] == "Other")
    p.change({"kind": "profile.create", "name": "Other", "mode": "GATEWAY_EXIT", "exitId": exit_id, "filters": ["ads"]})
    profile = next(x["id"] for x in p.ask("GET", "/v1/profiles")["profiles"] if x["name"] == "Other")
    p.change({"kind": "group.create", "name": "Other", "profileId": profile})
    until(lambda: next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["id"] == profile)["gate"] == "open", "the second exit of the gateway is ready", 40)
    return profile


def speeds(w: World, ways: list[Way], size: int, rounds: int = 5) -> dict:
    """Large downloads, one path at a time and in turns, with the processor time
    of the whole computer beside them. WireGuard works in the kernel, so nothing
    smaller than the whole computer shows what it costs."""
    def busy() -> tuple[float, float]:
        n = [int(x) for x in w.lab.isp.run("head -1 /proc/stat").split()[1:9]]
        return time.monotonic(), (sum(n) - n[3] - n[4]) / 100

    got: dict[str, list[float]] = {x.name: [] for x in ways}
    cost: dict[str, list[float]] = {x.name: [] for x in ways}
    for i in range(rounds):
        t, c = busy()
        time.sleep(2)
        t2, c2 = busy()
        others = (c2 - c) / (t2 - t)
        for x in ways[i % len(ways):] + ways[:i % len(ways)]:
            t, c = busy()
            got[x.name].append(x.pull(size))
            t2, c2 = busy()
            cost[x.name].append((c2 - c - others * (t2 - t)) / (size * 8 / 1e9))
    return {name: {"mbit": round(statistics.median(v), 1), "all_mbit": [round(x, 1) for x in v], "cpu_s_per_gbit": round(statistics.median(cost[name]), 3)} for name, v in got.items()}


@test("E12-01 P12-04")
def video(w: World) -> None:
    """Somebody watches for half an hour, on every path at the same time."""
    lab, p, isp, gw = w.lab, w.panel, w.lab.isp, w.lab.gw
    ways: list[Way] = []
    captures: dict[str, Capture] = {}
    seconds = w.minutes * 60
    listener = None
    try:
        house_router(lab)
        isp.run(lines())
        pc, server, exits, inner = computer_with_exits(w)
        other = second_exit_on_the_gateway(w, server)
        w.fresh()
        p.change({"kind": "group.create", "name": "Film", "profileId": w.away})
        group = next(x for x in p.ask("GET", "/v1/groups")["groups"] if x["name"] == "Film")["id"]
        tv = Client(lab.tv)
        tv.join(p, "Film screen", group)
        lab.neighbour.run(f"ip route replace default via 10.83.10.1 dev lan0; printf 'nameserver {DNS4}\\noptions timeout:2 attempts:1\\n' > /etc/resolv.conf")
        program = (HERE / "player.py").read_text()
        for m in (lab.internet, gw, lab.exit, pc, lab.c1, lab.c2, lab.tv, lab.neighbour):
            m.write("/lab/player.py", program, "755")
        near = lambda c: c.invite["confirm"].rsplit(":", 1)[0]
        ways = [
            Way("through the house", lab.c2, 8101, near(w.c2), {HOME4, HOME6}, w.c2.invite["endpoints"][0]),
            Way("through the house and the exit", lab.tv, 8102, near(tv), {EXIT4, EXIT6}, tv.invite["endpoints"][0]),
            Way("combined protection", lab.c1, 8103, near(w.c1), {EXIT4, EXIT6}, w.c1.invite["endpoints"][0]),
            Way("straight to the exit", pc, 8104, inner, {EXIT4, EXIT6}, w.exit_file["endpoint"]),
            Way("outside the VPN", lab.neighbour, 8105, "10.83.10.1", {LINE4}),
        ]
        outside = ways[-1]
        # The devices of the gateway share a line of their own, so their delay is
        # compared with what the gateway itself sees on it, outside every tunnel.
        same_line = Way("the gateway itself", gw, 8106, "10.83.20.1", {HOME4}, link="wan0")
        base = {x.name: outside if x.m is pc or x is outside else same_line for x in ways}
        probing = [*ways, same_line]
        lab.internet.run("systemd-run -q --unit=lab-video python3 /lab/player.py serve" + "".join(f" --address {a}" for a in (WEB4, WEB6)) + "".join(f" --port {x.port}" for x in probing))
        until(lambda: lab.internet.ok("ss -ltn | grep -q :8106"), "the video server is up")
        clock = lambda: float(isp.run("date +%s.%N"))

        # A list as long as real ones, so that its update is real work too.
        gw.run("{ grep -v '^[*@$]' /var/lib/cavevpn-filters/ads.rpz | grep -v filter-check | awk '{print $1}'; seq -f 'cavelab-n%.0f.net' 1 50000; } | sort -u > /tmp/first; cavectl filters import ads /tmp/first --source lab --license none --version first")

        # First without a load, then large downloads, then the video.
        begin = clock() + 3
        for x in probing:
            x.probe("quiet", begin, 20)
        quiet = {x.name: x.result("quiet") for x in probing}
        on_line = speeds(w, ways, 100_000_000)
        isp.run("tc qdisc del dev wan0 root; tc qdisc del dev lan0 root")
        free = speeds(w, ways, 400_000_000)
        isp.run(lines())
        note("large downloads on every path are done")

        captures = {x.name: Capture(x.m, "lan0", x.past) for x in ways[:-1]}
        captures["the line of the gateway"] = Capture(isp, "wan0", f"(host {WEB4} or host {WEB6} or port 53) and not port {ways[0].port} and not port {same_line.port}")
        machines = {"gateway": (gw, "cavevpn.slice"), "exit server": (lab.exit, "cavevpn.slice"), "computer": (pc, "cavevpn-agent --unit cavevpn-guard")}
        now = clock()
        ahead, begin = now - time.time(), now + 15  # this computer and the lab have clocks of their own
        since_begin = lambda: time.time() + ahead - begin
        for m, units in machines.values():
            m.run(f"rm -f /tmp/watch.json; systemd-run -q --unit=lab-flow-watch python3 /lab/player.py watch --begin {begin} --seconds {seconds} --out /tmp/watch.json --unit {units}")
        for x in probing:
            x.probe("probe", begin, seconds)
        for i, x in enumerate(ways):
            # One after the other, or the start would only show who wins the line.
            for kind, rate in VIDEOS.items():
                x.start(kind, "play", begin + 5 * i, seconds - 5 * i, f"--kind {kind} --rate {rate} --to web.example --port {x.port} {x.families}")
        states: list[list] = []
        listener = subprocess.Popen(["docker", "exec", "-u", "1000", pc.id, "/lab/ask", "states", str(int(seconds + 15))], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        threading.Thread(target=lambda: [states.append([round(since_begin(), 1), line.strip()]) for line in listener.stdout], daemon=True).start()
        check(since_begin() < 0, "everybody is ready before the video begins")

        def loss() -> str:
            isp.run(f"{lines('loss 100%')}; sleep 2; {lines()}")
            return "2 s in which both lines carry nothing to the house"

        def lists() -> str:
            gw.run("seq -f 'cavelab-late%.0f.net' 1 50 | cat /tmp/first - > /tmp/later")
            said = gw.run("cavectl filters import ads /tmp/later --source lab --license none --version later")
            check("names in force" in said, "the gateway takes a new filter list while everybody watches: " + said.strip())
            now = next(c["enabled"] for c in pc.ask("filters.list", {})["categories"] if c["category"] == "trackers")
            for value in (not now, now):
                pc.ask("filters.setCategory", {"category": "trackers", "enabled": value})
            return "new filter lists on the gateway and on the computer"

        def measure() -> str:
            w.fresh()
            view = p.ask("POST", f"/v1/profiles/{other}/check")
            check(view["gate"] == "open", "the gateway checks its other exit while everybody watches")
            said = pc.refuses("exits.measure", {"exitIds": [exits["other"]]})
            # The guard would drop the packets, and the other exit would look dead.
            check("GUARD_ACTIVE" in said, "the app does not measure other exits behind its closed guard, and says so")
            return "the other exits are measured"

        plan = [(seconds * .2, loss), (seconds * .45, lists), (seconds * .7, measure)]
        controls = {
            "the capture on a device sees the video of the one outside": lambda: outside.m.run(f"timeout 20 tcpdump -nn -c 20 -i lan0 '{outside.past} and port {outside.port}' 2>/dev/null | wc -l"),
            "the capture on the line sees the video that may be there": lambda: isp.run(f"timeout 20 tcpdump -nn -c 20 -i wan0 'host {WEB4} and port {ways[0].port}' 2>/dev/null | wc -l"),
        }
        events: list[dict] = []
        gates: list[list] = []
        exits_seen: set = set()
        loads: list[float] = []
        renewed = time.monotonic()
        while since_begin() < seconds:
            if since_begin() < 5:
                time.sleep(1)
                continue
            for text in list(controls):
                check(controls.pop(text)().strip() == "20", text)
            if plan and since_begin() >= plan[0][0]:
                since = clock()
                name = plan.pop(0)[1]()
                events.append({"name": name, "at_s": round(since - begin, 1), "from": since, "to": clock(), "seconds": round(clock() - since, 1)})
                note(f"after {since - begin:.0f} s: {name}")
            if time.monotonic() - renewed > 240:
                w.fresh()
                renewed = time.monotonic()
            for x in p.ask("GET", "/v1/profiles")["profiles"]:
                is_now = [x["name"], x["gate"], (x["verdict"] or {}).get("missing") or []]
                if x["inUse"] and is_now != next((g[1:] for g in reversed(gates) if g[1] == x["name"]), None):
                    gates.append([round(since_begin(), 1), *is_now])
            exits_seen.add(pc.ask("core.snapshot", {})["activeExitId"])
            loads.append(os.getloadavg()[0])
            time.sleep(4)

        time.sleep(1)
        past = {name: c.stop(show=100000) for name, c in captures.items()}
        captures = {}
        probes = {x.name: x.result("probe") for x in probing}
        others = [n for n in docker("ps", "--format", "{{.Names}}").stdout.decode().split() if not n.startswith(PREFIX)]
        watched = {}
        for name, (m, _) in machines.items():
            until(lambda: m.ok("test -s /tmp/watch.json"), f"the watcher of the {name} ends", 60)
            watched[name] = json.loads(m.run("cat /tmp/watch.json"))
        carried = {name: sum(max(0, s[-1]["links"][k][way] - s[0]["links"][k][way]) for k in s[0]["links"] if k in s[-1]["links"] for way in ("rx", "tx")) * 8 / 1e9 for name, s in watched.items()}
        report: dict = {
            "test": "a long video", "warning": QUIET, "minutes": w.minutes, "finished": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "source": subprocess.run(["git", "describe", "--always", "--dirty"], cwd=HERE, capture_output=True, text=True, check=False).stdout.strip(),
            "conditions": {"kernel": gw.run("uname -r").strip(), "load": {"median": round(statistics.median(loads), 1), "highest": round(max(loads), 1), "cores": os.cpu_count(), "other_containers": len(others)}, "delay_ms": DELAY, "rate_mbit": RATE, "videos_mbit": VIDEOS, "segment_s": player.SEGMENT, "buffer_s": player.FULL,
                           "text": f"Every path plays {len(VIDEOS)} videos at the same time, {VIDEOS['tcp']} Mbit/s over TCP and {VIDEOS['udp']} Mbit/s over UDP, in segments of {player.SEGMENT:g} s with up to {player.FULL:g} s in advance. Two lines of {RATE} Mbit/s with a round trip of {DELAY} ms: one for the three devices of the gateway, one for the computer and the device outside the VPN. Each path begins 5 s after the one before. All machines run on one computer. Its load was {statistics.median(loads):.1f} (median) and {max(loads):.1f} (highest) on {os.cpu_count()} cores, with {len(others)} containers of other work running. The computer with the straight path runs the desktop's service, built from this source and set up with the unit files of its package. Measuring other exits is refused there while the guard is closed, so only the gateway did it."},
            "events": events, "paths": {}, "machines": {}, "gates": gates, "app_states": states,
        }
        far = lambda x: {k: player.delay(v[x.name]["far"]) for k, v in (("quiet", quiet), ("video", probes))}
        for x in ways:
            here, plain = far(x), far(base[x.name])
            report["paths"][x.name] = {
                "videos": {f"{kind} {rate} Mbit/s": player.judge(x.result(kind), probes[x.name], events, "tunnel" if x.tunnel else "home network") for kind, rate in VIDEOS.items()},
                "outside_tunnel": len(past[x.name]) if x.tunnel else None, "outside_tunnel_first": past[x.name][:10] if x.tunnel else [],
                "speed": {k: {**t[x.name], "percent": round(100 * t[x.name]["mbit"] / t[outside.name]["mbit"], 1), "cpu_s_per_gbit_more": round(t[x.name]["cpu_s_per_gbit"] - t[outside.name]["cpu_s_per_gbit"], 3)} for k, t in (("line", on_line), ("open", free))},
                "delay": here, "delay_compared_with": base[x.name].name, "delay_added": {k: {q: round(here[k][q] - plain[k][q], 2) if None not in (here[k][q], plain[k][q]) else None for q in ("p50_ms", "p95_ms")} for k in here},
                "probe_addresses": probes[x.name]["seen"], "near": player.delay(probes[x.name]["near"]),
            }
        report["machines"] = {name: {**player.use(s, carried[name]), "gbit": round(carried[name], 1)} for name, s in watched.items()}
        report["line_of_the_gateway"] = past["the line of the gateway"][:10]
        w.reports.mkdir(exist_ok=True)
        (w.reports / "video.json").write_text(json.dumps(report, indent=1, ensure_ascii=False) + "\n")
        (w.reports / "video.md").write_text(player.table(report))
        print(player.table(report), flush=True)

        # The report is there, whatever comes now.
        plain = report["paths"][outside.name]["videos"]
        for x in ways[:-1]:
            r = report["paths"][x.name]
            for kind, v in r["videos"].items():
                check(v["segments"] + v["stalled_s"] / player.SEGMENT + 2 >= v["expected_at_least"], f"{x.name}, {kind}: played to the end, {v['segments']} segments")
                check(len(v["stalls"]) <= len(plain[kind]["stalls"]), f"{x.name}, {kind}: the VPN added no stall ({len(v['stalls'])}, outside {len(plain[kind]['stalls'])})")
                check(all(s["reason"] != "unknown" for s in v["stalls"]), f"{x.name}, {kind}: every stall has a reason")
                check(not v["broken"], f"{x.name}, {kind}: no connection broke")
                check({a for s in v["seen"].values() for a in s} == x.sees and all(len(s) == 1 for s in v["seen"].values()), f"{x.name}, {kind}: one address from the first to the last segment: {', '.join(sorted(x.sees))}")
            check(len(r["probe_addresses"]) == 1 and set(r["probe_addresses"]) <= x.sees, f"{x.name}: one connection lived all the time with the same address")
            check(r["outside_tunnel"] == 0, f"{x.name}: {r['outside_tunnel']} packets outside the tunnel" + "".join("\n      " + t for t in r["outside_tunnel_first"]))
            check(r["speed"]["line"]["mbit"] >= 1.5 * sum(VIDEOS.values()), f"{x.name}: {r['speed']['line']['mbit']} Mbit/s are at least 1.5 times what the videos need")
        check(not report["line_of_the_gateway"], f"nothing of a path with an exit shows on the line of the house: {report['line_of_the_gateway']}")
        share = report["paths"][ways[0].name]["speed"]["line"]["percent"]
        check(share >= 80, f"through the house: {share} % of the speed without a VPN, the target is 80 %")
        check(all(g[2] == "open" for g in gates) and {g[1] for g in gates} >= {"Away", "All"}, f"the gateway kept every path open: {gates}")
        gone = [s for s in states if s[1].split()[0] not in ("EXIT_ACTIVE", "DEGRADED", "CHECKING")]
        check(states and not gone, f"the app stayed connected: {states}")
        check(exits_seen == {exits["chosen"]}, "the app stayed with the chosen exit, although another one is allowed")
        for name, m in report["machines"].items():
            check(m["oldest_handshake_s"] is not None and m["oldest_handshake_s"] <= 180, f"{name}: no key got older than {m['oldest_handshake_s']} s")
            check(not m["memory_mb"]["grows"], f"{name}: memory {m['memory_mb']['early']} MB early, {m['memory_mb']['late']} MB late")
        if w.minutes < 30:
            note(f"this was a try of {w.minutes:g} minutes and no result")
    finally:
        for c in captures.values():
            c.stop()
        for m in (gw, lab.exit, *(x.m for x in ways)):
            calm(m)
        if listener:
            listener.kill()
        lab.internet.run("systemctl stop lab-video 2>/dev/null; true", check=False)
        no_house_router(lab)
        docker("rm", "-f", PREFIX + "pc", PREFIX + "exit2", check=False)


@test("P09-06 T05")
def combined_protection(w: World) -> None:
    lab, p, c = w.lab, w.panel, w.c1
    rev = {"If-Match": str(p.ask("GET", "/v1/policy")["revision"])}
    r = p.raw("POST", "/v1/changes/preview", {"kind": "profile.update", "profileId": w.all, "filters": ["ads"]}, head=rev)
    check(r["status"] == 422, "combined protection cannot be switched on with a filter missing")
    e = p.ask("POST", "/v1/filters/explain", {"domain": "doubleclick.net", "profileId": w.all})
    check(e["blocked"] and not e["canExcept"], "its filters have no exceptions")
    busy(c.m)
    cap = Capture(lab.isp, "wan0", LEAK)
    lab.gw.run("ip netns exec $(ip netns | awk '/cavevpn-x/ {print $1; exit}') ip link del $(ip netns exec $(ip netns | awk '/cavevpn-x/ {print $1; exit}') ip -br link show type wireguard | awk '{print $1; exit}')")
    time.sleep(4)
    nothing(cap, "when somebody deletes the second tunnel on the gateway itself, nothing leaves through the house")
    took = until(lambda: c.sees() == EXIT4, "the helper builds the tunnel again", 60)
    note(f"the helper noticed and built it again, {took + 4:.0f} s after it was deleted")

    # The list of one filter is emptied, but the name service itself is fine.
    lab.gw.run("cd /var/lib/cavevpn-filters; cp -p malware.rpz /tmp/kept.rpz; grep -E 'SOA|NS|TTL|ORIGIN' /tmp/kept.rpz > malware.rpz; systemctl restart 'cavevpn-resolver@*'")
    cap = Capture(lab.isp, "wan0", LEAK)
    took = until(lambda: c.sees() == "-", "the path closes", 60)
    note(f"with one of its filters empty the path closes, noticed after {took:.0f} s")
    said = lab.gw.run("cavectl doctor", check=False)
    check("PROBLEM" in said and "filter" in said.lower(), "cavectl doctor says that a filter is missing")
    nothing(cap, "and nothing leaves through the house meanwhile")
    lab.gw.run("cat /tmp/kept.rpz > /var/lib/cavevpn-filters/malware.rpz; rm /tmp/kept.rpz; systemctl restart 'cavevpn-resolver@*'")
    until(lambda: c.sees() == EXIT4, "with the list back the path opens", 60)
    calm(c.m)

    # The helper ends the connections of a device right after it closes the path.
    # Only the rule is set here, so the website goes on sending to a closed path.
    c.m.run(f"systemd-run -q --unit=lab-flow-one sh -c 'curl -s -N http://{WEB4}/stream > /dev/null'")
    time.sleep(2)
    own = next(x for x in c.invite["addresses"] if ":" not in x).split("/")[0]
    mark = lab.gw.run(f"nft get element inet cavevpn peer4 '{{ {own} }}' | grep -o '0xca7e[0-9a-f]*' | head -1").strip()
    inner = lab.gw.run("ip -br link | grep -o '^cavevpnr[0-9]*' | head -1").strip()
    lab.gw.run(f"nft add element inet cavevpn closed '{{ {mark} }}'")
    cap, late = Capture(lab.isp, "wan0", LEAK), Capture(lab.gw, inner, f"tcp and src host {WEB4}")
    time.sleep(3)
    came = len(late.stop())
    nothing(cap, "a website that is still sending when the path closes gets no answer through the house")
    check(came > 0, "and it was still sending")
    calm(c.m)
    lab.gw.run(f"nft delete element inet cavevpn closed '{{ {mark} }}'", check=False)
    until(lambda: c.sees() == EXIT4, "the path is open again", 60)
    w.c2.m.run(f"rm -f /tmp/kept; systemd-run -q --unit=lab-flow-one sh -c 'curl -s -N http://{WEB4}:8081/stream > /tmp/kept'")
    for what, how in {"the whole namespace": "ip netns del $(ip netns | awk '/cavevpn-x/ {print $1; exit}')", "its routes": "ip route flush table $(ip rule | awk '/iif cavevpn0/ && $NF != \"main\" {print $NF}' | sort -n | head -1)"}.items():
        busy(c.m)
        cap = Capture(lab.isp, "wan0", LEAK)
        lab.gw.run(how)
        time.sleep(4)
        nothing(cap, f"when somebody removes {what}, nothing leaves through the house")
        until(lambda: c.sees() == EXIT4, f"{what} returned", 60)
        calm(c.m)
        note(f"{what} returned by itself")
    size = lambda: int(w.c2.m.run("stat -c %s /tmp/kept"))
    was = size()
    time.sleep(1)
    check(size() > was and w.c2.m.ok("pgrep -x curl"), "a download on the other path went on all the time")
    calm(w.c2.m)
    calm(c.m)


@test("P11-03")
def television(w: World) -> None:
    p, tv, other = w.panel, Client(w.lab.tv), w.lab.neighbour
    network = "ip route; ip -6 route; ip rule; cat /etc/resolv.conf"
    untouched = other.run(network)
    w.lists()
    w.fresh()
    p.change({"kind": "profile.create", "name": "TV", "mode": "DNS_ONLY", "filters": ["ads", "malware"]})
    tvp = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["name"] == "TV")["id"]
    p.change({"kind": "group.create", "name": "TV", "profileId": tvp})
    group = next(x for x in p.ask("GET", "/v1/groups")["groups"] if x["name"] == "TV")["id"]
    tv.join(p, "Television", group)
    until(lambda: tv.address("web.example") == WEB4, "names for the TV", 20)
    check(tv.address("doubleclick.net") == "NXDOMAIN" and tv.sees() == "-", "the TV gets filtered names and no path through the gateway, as the profile says")
    check(other.run(network) == untouched, "routes and name servers of a machine at home that did not join stay as they are")
    reaches = lambda: other.ok("nc -z -w2 10.83.10.2 22")
    asks = lambda m, server: (m.ok(f"nc -z -w2 {server} 53"), "status:" in m.run(f"dig +time=2 +tries=1 @{server} web.example", check=False))
    check(reaches(), "a machine at home that did not join reaches the gateway")
    joined, stranger = asks(tv.m, tv.invite["dns"][0]), asks(other, "10.83.10.2")
    check(joined == (True, True) and stranger == (False, False) and reaches(), f"it gets no names from it over TCP or UDP, {stranger}, while the TV does, {joined}")
    w.tv = tv


@test("T02 E08-03")
def revocation(w: World) -> None:
    p, gw = w.panel, w.lab.gw
    w.c2.m.run(f"systemd-run -q --unit=lab-flow-one sh -c 'curl -s -N http://{WEB4}:8081/stream > /tmp/kept'")
    victim = Client(w.lab.tv)
    w.fresh()
    if hasattr(w, "tv"):
        p.ask("POST", f"/v1/devices/{w.tv.id}/revoke")
    victim.join(p, "Old phone", w.group)  # behind the exit, so its connections are in two tables
    victim.m.run(f"rm -f /tmp/lost; systemd-run -q --unit=lab-flow-lost sh -c 'curl -s -N http://{WEB4}/stream > /tmp/lost'; systemd-run -q --unit=lab-flow-lost6 curl -s -N -o /dev/null http://[{WEB6}]/stream")
    time.sleep(1)
    size = lambda m, f: int(m.run(f"stat -c %s {f}"))
    def tables(c: Client) -> Iterator[int]:
        """The device's connections in each table of the gateway: IPv4 and IPv6, its own and those of its exits."""
        for at in ["", *(f"ip netns exec {n} " for n in gw.run("ip netns | awk '/^cavevpn-x/ {print $1}'").split())]:
            for family, address in zip(("ipv4", "ipv6"), c.invite["addresses"]):
                yield int(gw.run(f"{at}conntrack -L -f {family} 2>/dev/null | grep -cF '={address.split('/')[0]} '; true"))

    n = list(tables(victim))
    check(len(n) == 4 and all(n), f"the device has connections in all four tables: {n}")
    begin = time.monotonic()
    p.ask("POST", f"/v1/devices/{victim.id}/revoke")
    note(f"the request to revoke took {(time.monotonic() - begin) * 1000:.0f} ms")
    time.sleep(0.2)
    a, k = size(victim.m, "/tmp/lost"), size(w.c2.m, "/tmp/kept")
    time.sleep(2)
    check(size(victim.m, "/tmp/lost") == a, "the running download of the revoked device stops at once")
    check(size(w.c2.m, "/tmp/kept") > k, "the download of the other device goes on")
    check(not any(tables(victim)) and any(tables(w.c2)), "its connections are gone from all of them, and those of the other device are not")
    r = p.ask("POST", "/v1/enrollments", {"name": "Again", "groupId": "home"})
    again = p.raw("POST", f"/v1/enrollments/{r['device']['id']}/confirm", {"publicKey": victim.public, "fingerprint": victim.code()})
    check(again["status"] == 409, "its old key is refused for good")
    p.ask("DELETE", f"/v1/enrollments/{r['device']['id']}")
    w.victim = victim
    gw.restart()
    w.panel = w.sign_in(gw)
    until(lambda: w.c2.sees() == HOME4, "after a restart of the gateway", 60)
    check(victim.public not in gw.run("wg show cavevpn0 peers") and victim.sees() == "-", "after a restart the revoked device stays out and the others are back")
    until(lambda: w.c1.sees() == EXIT4, "the device behind the exit is back too", 60)


def ask_and_lose(p: Panel, path: str) -> None:
    try:
        p.raw("POST", path)
    except (Failed, OSError, ValueError):
        pass  # the machine lost its power while it answered


@test("T09 E09-06")
def interrupted_changes(w: World) -> None:
    gw, p = w.lab.gw, w.panel
    # Nobody confirms.
    w.fresh()
    pv = p.preview({"kind": "group.profile", "groupId": "home", "profileId": w.away})
    s = p.ask("POST", f"/v1/changes/{pv['changeId']}/apply")
    check(s["stage"] == "waiting" and 0 < s["remainingMs"] <= 60000, f"a change waits with the helper's own remaining time ({s['remainingMs']} ms)")
    until(lambda: w.c2.sees() == EXIT4, "the new path is in force", 20)
    p.p.kill()  # the window is closed
    gw.run("systemctl stop cavevpn-gatewayd")  # and the daemon is gone
    note("the window is closed and the daemon is stopped while the change waits")
    until(lambda: "HOME_GATEWAY" in gw.run("cavectl rules >/dev/null; python3 - <<'X'\nimport json\nd=json.load(open('/var/lib/cavevpn-net/state.json'))\npol=d['policy'];g=[x for x in pol['groups'] if x['id']=='home'][0]\nprint([x['mode'] for x in pol['profiles'] if x['id']==g['profileId']][0], d.get('lastSettled',{}).get('reason'))\nX") and not gw.ok("test -e /var/lib/cavevpn-net/pending.json"), "the helper goes back by itself", 80)
    gw.run("systemctl start cavevpn-gatewayd")
    w.panel = p = w.sign_in(gw)
    st = p.ask("GET", "/v1/status")
    check(st["change"]["stage"] == "rolled-back" and st["change"]["reason"] == "timeout", "the panel learns afterwards that the time ran out")
    held = [g["name"] for g in st["groups"] if g["held"]]
    check(held and w.c2.sees() == "-", f"the group returned from a path that hid more, so it waits for its owner instead of showing the house: {held}")
    gw.run("cavectl reopen --yes")
    until(lambda: w.c2.sees() == HOME4, "the owner lets it go on", 20)

    # Power is lost at different moments of a change.
    outcomes = []
    for delay in (0.0, 0.05, 0.15, 0.4, 1.0, 2.5):
        w.fresh()
        pv = p.preview({"kind": "group.profile", "groupId": w.group, "profileId": "home"})
        path = f"/v1/changes/{pv['changeId']}/apply"
        lost = threading.Thread(target=ask_and_lose, args=(p, path), daemon=True)
        lost.start()
        time.sleep(delay)
        gw.power_loss()
        gw.power_on()
        w.panel = p = w.sign_in(gw)
        until(lambda: p.ask("GET", "/v1/status")["observedAt"], "the helper answers", 40)
        cur = p.ask("GET", "/v1/changes/current")["change"]
        outcomes.append(f"{delay}s: {cur['stage']}/{cur['reason'] or '-'} -> {w.c1.sees()}")
        if cur["stage"] == "waiting":
            raise Failed("a change survived the loss of power without a confirmation: " + outcomes[-1])
        until(lambda: w.c1.sees() == EXIT4, f"the confirmed path is back after a loss of power {delay} s into the change", 60)
        if gw.run("cavectl doctor --json | grep -c '\"status\": \"problem\"'", check=False).strip() != "0":
            until(lambda: gw.ok("cavectl doctor"), "healthy: " + gw.run("cavectl doctor", check=False), 40)
    for o in outcomes:
        note("power lost after " + o)
    check(True, "after every loss of power the last confirmed version came back")

    # The helper is killed while a change waits.
    w.fresh()
    pv = p.preview({"kind": "group.profile", "groupId": w.group, "profileId": "home"})
    p.ask("POST", f"/v1/changes/{pv['changeId']}/apply")
    gw.run("systemctl kill -s KILL cavevpn-net-helper")
    # Until the helper is back the honest answer is that it cannot be reached.
    until(lambda: (p.raw("GET", "/v1/changes/current")["body"].get("change") or {}).get("stage") == "rolled-back", "a crash ends the change", 40)
    until(lambda: w.c1.sees() == EXIT4, "the confirmed path is back after a crash", 40)
    note("a crash of the helper ends the change and brings the confirmed version back")


@test("E08-04 E08-05")
def two_admins(w: World) -> None:
    p = w.panel
    p.ask("POST", "/v1/session", {"password": PASSWORD}, tab="b")
    rev = {"If-Match": str(p.ask("GET", "/v1/policy")["revision"])}
    a = p.ask("POST", "/v1/changes/preview", {"kind": "block.add", "domain": "a.example"}, head=rev)
    b = p.ask("POST", "/v1/changes/preview", {"kind": "block.add", "domain": "b.example"}, head=rev, tab="b")
    p.ask("POST", f"/v1/changes/{a['changeId']}/apply")
    r = p.raw("POST", f"/v1/changes/{b['changeId']}/apply", tab="b")
    check(r["status"] == 409 and r["body"]["reasonCode"] == "STALE_REVISION", "of two changes to the same version one wins, the other learns it before anything happens")
    c = p.ask("POST", "/v1/changes/preview", {"kind": "block.add", "domain": "c.example"}, head={"If-Match": str(p.ask("GET", "/v1/policy")["revision"])})
    w.lab.gw.run("sqlite3 /var/lib/cavevpn-gateway/gateway.db 'UPDATE admin_sessions SET seen_at = seen_at - 1000000'")
    check(p.raw("POST", f"/v1/changes/{c['changeId']}/apply")["status"] == 401, "a session that ended between preview and apply changes nothing")
    p.ask("POST", "/v1/session", {"password": PASSWORD})
    r = p.raw("POST", f"/v1/changes/{c['changeId']}/apply")
    check(r["status"] == 409 and "c.example" not in p.ask("GET", "/v1/policy")["blocked"], "after signing in again the old preview is worthless")


@test("T16")
def two_homes(w: World) -> None:
    lab = w.lab
    gw2 = start("gw2", {"lan": 3, "wan": 3}, "ip addr add 192.0.2.5/30 dev wan0; ip route replace default via 10.83.20.1 dev wan0")
    try:
        w.install(gw2)
        code = w.setup_gateway(gw2)
        p2 = w.sign_in(gw2, code)
        one, two = w.panel.ask("GET", "/v1/identity"), p2.ask("GET", "/v1/identity")
        check(one["gatewayId"] != two["gatewayId"] and one["code"] != two["code"], "two installations of the same package have different identities")
        keys = lambda m: set(m.run("sha256sum /var/lib/cavevpn-net/wg.key /var/lib/cavevpn-gateway/channel.key | cut -c1-64; jq -r .tunnel4 /etc/cavevpn/host.json 2>/dev/null || grep tunnel4 /etc/cavevpn/host.json").split("\n")) - {""}
        check(not (keys(lab.gw) & keys(gw2)), "keys and address ranges are different")
        e = p2.ask("POST", "/v1/enrollments", {"name": "Laptop", "groupId": "home"})
        r = w.panel.raw("GET", f"/v1/enrollments/{e['device']['id']}")
        check(r["status"] == 404, "an invitation of one house means nothing in the other")
        # After a loss of power WireGuard needs a moment to notice.
        until(lambda: w.c2.sees() == HOME4, "the device of the first house is online", 60)
        r = w.c2.m.run(f"curl -s -m 3 -H 'Content-Type: application/json' -d '{{\"code\":\"{two['code']}\"}}' http://{w.c2.invite['confirm']}/v1/self/confirm", check=False)
        check("code-differs" in r, "the code of one house is refused by the other")
        backup = lab.gw.run("cd /tmp && rm -f b.json && cavectl backup --out b.json >/dev/null && cat b.json")
        gw2.write("/tmp/b.json", backup)
        out = gw2.run("cavectl restore --yes /tmp/b.json", check=False)
        d = p2.raw("POST", "/v1/session", {"password": PASSWORD})
        states = {x["name"]: x["status"] for x in p2.ask("GET", "/v1/devices")["devices"]}
        check("another key" in out and states and set(states.values()) == {"expired"}, "a backup in another house brings names back, but every device needs a new confirmation")
        prof = p2.ask("GET", "/v1/profiles")["profiles"]
        check(all(x["mode"] != "GATEWAY_EXIT" for x in prof) and any(x["mode"] == "DNS_ONLY" for x in prof), "profiles whose exit is missing there have no way out instead of the open one")
        del d
        p2.p.kill()
    finally:
        docker("rm", "-f", PREFIX + "gw2", check=False)


@test("T03 T05 one network card")
def one_card(w: World) -> None:
    """A gateway beside the router, on one cable, as most of them stand. What
    comes from a device and what goes to the Internet share one card."""
    lab, home = w.lab, w.lab.neighbour
    printer = "10.83.10.50"
    try:
        house_router(lab)
        gw = start("card", {"lan": 5}, "ip route replace default via 10.83.10.1 dev lan0; ip -6 route replace default via fd83:10::1 dev lan0")
        a, b = (Client(start(name, {"lan": n}, "")) for name, n in (("phone", 15), ("phone2", 16)))
        # At the router of the house, where everything for the Internet passes.
        router = lambda what: Capture(lab.isp, "lan0", f"(host 10.83.10.5 or host fd83:10::5) and ({what})")
        w.install(gw)
        p = w.sign_in(gw, w.setup_gateway(gw, ""))
        fresh = lambda: p.ask("POST", "/v1/session/password", {"password": PASSWORD})
        h = json.loads(gw.run("cat /etc/cavevpn/host.json"))
        check(h["wanInterface"] == h["lanInterface"] == "lan0", "the setup finds the only card by itself and uses it for both sides")
        until(lambda: p.ask("GET", "/v1/status")["state"] == "ready", "the gateway is ready", 40)
        cap = Capture(lab.isp, "lan0", f"net {h['tunnel4']} or net {h['tunnel6']} or ((host 10.83.10.5 or host fd83:10::5) and port 53)")
        a.join(p, "Phone")
        b.join(p, "Phone 2")
        check(a.sees() == LINE4 and b.sees() == LINE4, f"two devices go out through the house: {LINE4}")
        # The router of this house translates only IPv4.
        check(a.sees(6) == b.sees(6) == "fd83:10::5", "over IPv6 as well, both with the address of the gateway")
        check(a.address("web.example") == WEB4, "names come from the gateway")
        nothing(cap, "the router of the house sees no address of the tunnel and no question for a name that it could read")

        gate, other = a.invite["dns"][0], b.invite["addresses"][0].split("/")[0]
        b.m.run("systemd-run -q --unit=share sh -c 'while :; do echo secret | nc -l -N -p 8000; done'; sleep 0.3")
        check(not a.m.ok(f"nc -z -w2 {other} 8000") and not a.m.ok(f"ping -c1 -W1 {other}"), "devices cannot reach each other")
        answers = lambda port: a.m.ok(f"nc -z -w2 {printer} {port}")
        check(answers(9100) and answers(8080), "beside the tunnel two services at home answer, so a refusal means something")
        a.m.run(f"ip route add {printer}/32 dev wg0")
        check(not answers(9100) and not answers(8080), "through the tunnel they do not, although the gateway stands on the same wire")
        fresh()
        p.change({"kind": "rule.add", "groupId": "home", "destination": printer, "service": {"protocol": "tcp", "port": 9100}, "reason": "Printer", "minutes": 60})
        check(answers(9100) and not answers(8080), "with a rule for one of them only that one answers")
        p.change({"kind": "rule.remove", "ruleId": p.ask("GET", "/v1/policy")["rules"][0]["id"]})
        check(not answers(9100), "without the rule it is closed again")
        a.m.run(f"ip route del {printer}/32 dev wg0")

        check(ports(home, "10.83.10.5", "53 80 443 853 5335 7443 7879 7880 8953") == [], "at home no service of the gateway answers")
        home.run(f"ip route add {gate}/32 via 10.83.10.5; ip route add {other}/32 via 10.83.10.5")
        try:
            check(ports(home, gate, "53 7880") == [] and ports(home, other, "8000") == [], "a machine at home that sends straight to the addresses of the tunnel reaches neither the gateway nor a device")
        finally:
            home.run(f"ip route del {gate}/32; ip route del {other}/32", check=False)

        # Through an exit that then disappears. The way through the house is the
        # same card, so a mistake would show here.
        key = re.search(r"--device-key (\S+)", gw.run("cavectl exits prepare")).group(1)
        w.ssh(EXIT4, f"sudo cavectl exit add --device-key {key} --label Card --yes --expect-fingerprint {code_of(key)} --out card.json")
        gw.write("/tmp/card.json", lab.exit.run("cat /srv/owner/card.json"))
        gw.run(f"cavectl exits import /tmp/card.json --label Server --yes --expect-fingerprint {code_of(w.exit_file['exitPublicKey'])}")
        fresh()
        p.change({"kind": "profile.create", "name": "Away", "mode": "GATEWAY_EXIT", "exitId": p.ask("GET", "/v1/exits")["exits"][0]["id"], "filters": []})
        away = next(x for x in p.ask("GET", "/v1/profiles")["profiles"] if x["name"] == "Away")["id"]
        p.change({"kind": "group.create", "name": "Away", "profileId": away})
        group = next(x for x in p.ask("GET", "/v1/groups")["groups"] if x["name"] == "Away")["id"]
        p.change({"kind": "device.group", "deviceId": a.id, "groupId": group})
        until(lambda: a.sees() == EXIT4, "the first device leaves through the exit", 30)
        check(a.sees(6) == EXIT6 and b.sees() == LINE4 and b.sees(6) == "fd83:10::5", "with both families, and at the same time the second one leaves through the house")
        busy(a.m)
        cap = router(LEAK)
        lab.exit.run("ip link set core0 down")
        time.sleep(12)
        nothing(cap, "for 12 s after the exit disappeared not one packet of the device left through the house")
        caps = [router(f"({LEAK}) and {family}") for family in ("ip", "ip6")]
        check(a.sees() == a.sees(6) == "-" and b.sees() == LINE4 and b.sees(6) == "fd83:10::5", "it has no Internet, and the other device keeps working")
        check(all([cap.stop() for cap in caps]), "the same capture sees the packets of the device whose way is the house, of both families")
        lab.exit.run("ip link set core0 up; /lab/net.sh")
        until(lambda: a.sees() == EXIT4, "the device is back when the exit is back", 60)
        calm(a.m)
        gw.restart()
        took = until(lambda: a.sees() == EXIT4 and b.sees() == LINE4, "after a restart both are online, each on its own way", 90)
        note(f"after a restart of the machine both are online again, each on its own way ({took:.0f} s)")
        p.p.kill()
    finally:
        lab.exit.run("ip link set core0 up; /lab/net.sh", check=False)
        for name in ("card", "phone", "phone2"):
            docker("rm", "-f", PREFIX + name, check=False)
        no_house_router(lab)


@test("P08 crash")
def crash_tells_nothing(w: World) -> None:
    """The services of the gateway end by the signals of a crash while they hold
    keys. What gets to the journal and to files? A fault inside a function that
    has a key in its hands is tried in tools/lab-engine/agent_lab.py. Both use
    the same internal/crash."""
    import base64
    gw = w.lab.gw
    keys = [gw.run("wg show cavevpn0 private-key").strip()]
    for n in gw.run("ip netns | awk '/^cavevpn-x/ {print $1}'").split():
        keys += gw.run(f"ip netns exec {n} wg show all private-key | awk '{{print $2}}'").split()
    raw = [base64.b64decode(k) for k in keys]
    check(len(raw) > 1 and all(len(k) == 32 for k in raw), f"{len(raw)} private keys are in use, and this test looks for them")
    began = gw.run("date +%s").strip()
    pid = lambda unit: gw.run(f"systemctl show -p MainPID --value {unit}").strip()
    for unit in ("cavevpn-net-helper", "cavevpn-gatewayd"):
        check(re.search(r"Max core file size\s+0\s+0", gw.run(f"cat /proc/{pid(unit)}/limits")), f"{unit} may not write its memory to the disk")
        for signal in ("QUIT", "ABRT", "SEGV"):
            old = pid(unit)
            gw.run(f"kill -{signal} {old}")
            until(lambda: pid(unit) not in ("0", old) and gw.ok(f"systemctl is-active -q {unit}"), f"{unit} runs again", 30)
        gw.run(f"systemctl reset-failed {unit}")
    until(lambda: gw.ok("cavectl doctor"), "healthy again", 60)
    log = gw.run(f"journalctl -b --no-pager -o cat --since @{began} -u 'cavevpn*'")
    check(all(log.count(f"ended by a signal: {s}") == 2 for s in ("quit", "aborted", "segmentation fault")), "the journal says each time what ended the service")
    # As text, as hexadecimal digits, and as Go prints the bytes of an argument.
    forms = [*keys, *(k.hex() for k in raw)]
    printed = [", ".join(f"0x{b:x}" for b in k[i:i + 3]) for k in raw for i in range(30)]
    check(not any(x in log for x in [*forms, *printed]) and "goroutine " not in log, "it holds no key and no arguments of functions")
    gw.write("/run/lab-keys", "\n".join(forms), "600")
    found = gw.run("grep -rlaF -f /run/lab-keys /var /etc /tmp /srv /root 2>/dev/null; rm /run/lab-keys", check=False).split()
    check(found and all(f.startswith("/var/lib/cavevpn-net/") for f in found), f"on the disk the keys are only where the helper keeps them: {', '.join(found)}")
    left = gw.run(r"find / -xdev \( -name core -o -name 'core.*' -o -name '*cavevpn*crash*' \) -type f -size +100k 2>/dev/null", check=False).split()
    check(not left, f"nobody wrote the memory of a service to the disk {left or ''}".strip())
    w.panel.p.kill()
    w.panel = w.sign_in(gw)
    until(lambda: w.c1.sees() == EXIT4 and w.c2.sees() == HOME4, "the devices are online", 60)
    note("the services came back by themselves, and the devices are online")


@test("E08-03 new keys and guests")
def keys_and_guests(w: World) -> None:
    """A device changes its key without losing its access. A guest loses it in
    time, also when the service that knows its name does not run."""
    p, gw = w.panel, w.lab.gw
    peers = lambda: gw.run("wg show cavevpn0 peers").split()
    use = lambda c: c.connect(c.invite["endpoints"][0], c.invite["gatewayKey"], c.invite["addresses"], c.invite["dns"], c.invite["mtu"])

    def invited(c: Client, wish: dict) -> str:
        """The gateway confirms the key. The device still has to answer."""
        e = p.ask("POST", "/v1/enrollments", wish)
        c.id, c.invite = e["device"]["id"], read_invite(e["invite"])
        p.ask("POST", f"/v1/enrollments/{c.id}/confirm", {"publicKey": c.public, "fingerprint": c.code()})
        return e["gatewayCode"]

    m = start("phone", {"lan": 15}, "")
    try:
        w.fresh()
        old, new, guest = Client(m), Client(m), Client(m)
        old.join(p, "Phone")
        check(old.sees() == HOME4, "a new device is online")
        code = invited(new, {"replaces": old.id})
        until(lambda: new.public in peers(), "the helper knows the new key")
        check(old.public in peers() and old.sees() == HOME4, "while its new key waits, the device goes on with the old one")
        use(new)
        until(lambda: "latest handshake" in m.run("wg show wg0"), "a handshake with the new key")
        check(new.sees() == "-" and old.public in peers(), "before the device has answered with it the new key opens nothing, and the old one is still there")
        new.confirm(code)
        until(lambda: old.public not in peers(), "the old key leaves the kernel", 5)
        check(new.sees() == HOME4, "with the new key the device is online, and the old one is gone from the kernel")
        check([d["status"] for d in p.ask("GET", "/v1/devices")["devices"] if d["name"] == "Phone" and d["id"] != old.id] == ["active"], "the device kept its name")
        use(old)
        check(old.sees() == "-", "whoever still has the old key reaches nothing")

        w.fresh()
        begin = time.monotonic()
        code = invited(guest, {"name": "Guest", "groupId": "home", "stayMinutes": 2})
        use(guest)
        guest.confirm(code)
        m.run(f"rm -f /tmp/guest; systemd-run -q --unit=lab-flow-guest sh -c 'curl -s -N http://{WEB4}/stream > /tmp/guest'")
        size = lambda: int(m.run("stat -c %s /tmp/guest"))
        after = lambda seconds: time.sleep(max(0, seconds - (time.monotonic() - begin)))
        gw.run("systemctl stop cavevpn-gatewayd")
        after(105)
        a = size()
        after(110)
        check(guest.sees() == HOME4 and size() > a, "until ten seconds before the end of two minutes the guest is online, and its download goes on")
        after(125)
        a = size()
        after(128)
        check(guest.public not in peers() and guest.sees() == "-" and size() == a, "after two minutes its key is gone and its download stands still, although the service of the panel did not run")
        gw.run("systemctl start cavevpn-gatewayd")
        p.p.kill()
        w.panel = p = w.sign_in(gw)
        look = lambda: next(d for d in p.ask("GET", "/v1/devices")["devices"] if d["id"] == guest.id)
        until(lambda: look()["status"] == "revoked", "the panel says that the access of the guest is over", 30)
        check(look()["accessEndsAt"] is not None, "the panel says that the access of the guest is over, and when it ended")
        w.fresh()
        p.ask("POST", f"/v1/devices/{new.id}/revoke")
    finally:
        gw.run("systemctl start cavevpn-gatewayd", check=False)
        docker("rm", "-f", PREFIX + "phone", check=False)


@test("backup")
def foreign_backup(w: World) -> None:
    """Somebody who can write to the backup file adds a device of their own, or
    gives a device that has joined the place of another one."""
    gw = w.lab.gw
    peers = lambda: set(gw.run("wg show cavevpn0 peers").split())
    gw.run("cd /tmp && rm -f b.json forged.json && cavectl backup --out b.json >/dev/null")
    thief = gw.run("wg genkey | wg pubkey").strip()

    def forge(file: str, how: str) -> None:
        gw.run(f"""python3 - <<'X'
import hashlib, json
b = json.load(open("/tmp/b.json"))["backup"]
{how}
raw = json.dumps(b, separators=(",", ":"), ensure_ascii=False)
open("/tmp/{file}", "w").write('{{"sha256":"' + hashlib.sha256(raw.encode()).hexdigest() + '","backup":' + raw + '}}')
X""")

    forge("forged.json", f"""index = max(d["addressIndex"] for d in b["devices"]) + 1
b["devices"].append(dict(b["devices"][0], id="dv-ffffffffffff", publicKey="{thief}", addressIndex=index))""")
    mine = peers()
    said = gw.run("cavectl restore --yes /tmp/forged.json")
    code = re.search(r"^  ([0-9A-F]{4}(?:-[0-9A-F]{4}){5})  ", said, re.M)
    check("does not know" in said and code is not None, f"the device nobody knows is shown with its code: {code and code.group(1)}")
    check(peers() == mine, "for a script it stays outside, and every known device stays connected")
    typed = lambda answers: gw.run(f"printf '{answers}' | script -qec 'cavectl restore /tmp/forged.json' /dev/null")
    typed("yes\\n\\n")
    check(peers() == mine, "a question that nobody answers is a no")
    typed("yes\\nyes\\n")
    check(peers() == mine | {thief}, "it gets in only when the owner says yes to it")
    w.panel = w.sign_in(gw)
    w.panel.ask("POST", "/v1/devices/dv-ffffffffffff/revoke")
    said = gw.run("cavectl restore --yes --accept-unknown-devices /tmp/forged.json")
    check(peers() == mine and "does not know" not in said, "revoked, it does not come back, whatever the file and the options say")
    forge("swapped.json", f"""one = next(d for d in b["devices"] if d["publicKey"] == "{w.c1.public}")
two = next(d for d in b["devices"] if d["publicKey"] == "{w.c2.public}")
one["publicKey"], two["publicKey"] = two["publicKey"], one["publicKey"]""")
    said = gw.run("cavectl restore --yes /tmp/swapped.json")
    lines = re.findall(r"^      (?:name|group|address): .+ -> .+$", said, re.M)
    check("would change them" in said and len(lines) >= 4 and any("group:" in x for x in lines), "two known devices that changed places are shown with what is new: " + "; ".join(x.strip() for x in lines))
    check(peers() == mine - {w.c1.public, w.c2.public}, "for a script neither of them gets the place of the other, and the rest stays connected")
    gw.run("cavectl restore --yes --accept-unknown-devices /tmp/b.json")
    check(peers() == mine, "the honest backup brings both back")
    said = gw.run("cavectl restore --yes /tmp/b.json")
    check(peers() == mine and "would change them" not in said and "does not know" not in said, "a backup of how things are now raises no question")
    w.panel = w.sign_in(gw)
    until(lambda: w.c2.sees() == HOME4, "the devices of the house are online", 60)


LEFT = r"""find / -xdev \( -path /proc -o -path /sys -o -path /lab -o -path /tmp -o -path /var/lib/dpkg \) -prune -o -iname '*cavevpn*' -print -o -name cavectl -print
find /run -iname '*cavevpn*'; getent passwd | grep cavevpn; getent group | grep cavevpn; ip -br link | grep cavevpn; ip netns; nft list tables | grep cavevpn; ip rule | grep 177; systemctl list-units --all --no-legend 'cavevpn*'; true"""


@test("package life")
def package_life(w: World) -> None:
    """Install, set up, upgrade under a connected device, remove, purge, install again."""
    if not w.old:
        raise Failed("needs --old with a package of a lower version")
    lab = w.lab
    m = start("gw3", {"lan": 4, "wan": 4}, "ip addr add 192.0.2.9/30 dev wan0; ip route replace default via 10.83.20.1 dev wan0")
    phone = Client(lab.neighbour)
    try:
        things_of_others(m)
        before = rules_of_others(m)
        check(m.run(LEFT, check=False).strip() == "", "a clean machine has nothing of the project")
        same = lambda s: re.sub(r"net\..*\n", "", s)
        new, w.deb = w.deb, w.old
        w.install(m)
        w.deb = new
        old_version = m.run("cavectl version").split()[-1]
        p = w.sign_in(m, w.setup_gateway(m))
        phone.join(p, "Phone")
        check(phone.sees() == HOME4, f"version {old_version} is set up and a device is online")
        identity = p.ask("GET", "/v1/identity")["code"]
        download = Download(phone.m)
        m.write("/tmp/new.deb", new)
        m.run("dpkg -i /tmp/new.deb", timeout=120)
        now = m.run("cavectl version").split()[-1]
        check(now != old_version and m.ok(f"dpkg --compare-versions '{now}' gt '{old_version}'"), f"upgraded from {old_version} to {now}")
        download.goes_on("the download that was running went on through the upgrade")
        # A packet has to come in the short moment in which the machine is built.
        download = Download(phone.m)
        for _ in range(10):
            m.run("systemctl reset-failed cavevpn-net-helper cavevpn-netns-folder; systemctl restart cavevpn-net-helper")
        download.goes_on("a download went on through ten starts of the helper in a row")
        p.p.kill()
        p = w.sign_in(m)
        check(p.ask("GET", "/v1/identity")["code"] == identity and [d["status"] for d in p.ask("GET", "/v1/devices")["devices"]] == ["active"] and phone.sees() == HOME4, "after the upgrade the identity, the device and the connection are the same")
        until(lambda: m.ok("cavectl doctor"), "healthy after the upgrade", 40)
        as_before(m, before, "things of others survived installation, setup and upgrade", same)
        p.p.kill()
        m.run("dpkg -r cavevpn-gateway", timeout=120)
        check(phone.sees() == "-", "after removing the package the tunnel is gone")
        as_before(m, before, "everything else is exactly as before the setup")
        m.run("dpkg -i /tmp/new.deb && cavectl setup --yes --resolver-file /etc/lab/dns.json --lan-interface lan0", timeout=120)
        until(lambda: phone.sees() == HOME4, "the same device is online after installing and setting up again", 30)
        note("remove keeps the keys: after a new installation and setup the same device is online without joining again")
        m.run("dpkg --purge cavevpn-gateway", timeout=120)
        left = m.run(LEFT, check=False).strip()
        check(left == "", f"after purge nothing of the project is on the machine {left}")
        as_before(m, before, "things of others survived removal and purge")
        m.run("useradd --system --user-group --comment 'of somebody else' cavevpn-dns")
        account = "getent passwd cavevpn-dns; getent group cavevpn-dns; true"
        theirs = m.run(account)
        m.run("dpkg -i /tmp/new.deb", timeout=120)
        p = w.sign_in(m, w.setup_gateway(m))
        check(p.ask("GET", "/v1/identity")["code"] != identity and p.ask("GET", "/v1/devices")["devices"] == [], "installed again after purge, it is a new gateway that knows nobody")
        p.p.kill()

        # The desktop app uses an account of the same name.
        m.write("/tmp/desktop/usr/lib/sysusers.d/cavevpn.conf", (HERE.parents[1] / "native/linux/cavevpn.sysusers").read_text())
        m.write("/tmp/desktop/DEBIAN/control", "Package: cave-vpn\nVersion: 1\nArchitecture: all\nMaintainer: lab <lab@example.invalid>\nDescription: stand-in for the desktop app\n")
        m.write("/tmp/desktop/DEBIAN/postinst", "#!/bin/sh\nsystemd-sysusers cavevpn.conf\n", "755")
        m.run("dpkg-deb --build /tmp/desktop /tmp/desktop.deb")
        refused = m.run("dpkg -i /tmp/desktop.deb", check=False)
        check("conflicts with cave-vpn" in refused and not m.ok("dpkg -s cave-vpn | grep -q '^Status: .* installed'"), "the desktop app is refused next to the gateway")

        m.run("dpkg --purge cavevpn-gateway", timeout=120)
        check(m.run(account) == theirs and not m.ok("getent passwd cavevpn"), "purge leaves an account that was there before us and removes the one it made")
        m.run("userdel cavevpn-dns; dpkg -i /tmp/new.deb && dpkg -r cavevpn-gateway && dpkg -i /tmp/desktop.deb", timeout=120)
        shared = m.run(account)
        m.run("dpkg --purge cavevpn-gateway", timeout=120)
        check("cavevpn-dns" in shared and m.run(account) == shared and not m.ok("getent passwd cavevpn"), "purge leaves an account that the desktop app has taken over in the meantime")
    finally:
        calm(phone.m)
        phone.m.run("ip link del wg0; printf 'nameserver 127.0.0.1\n' > /etc/resolv.conf", check=False)
        docker("rm", "-f", PREFIX + "gw3", check=False)


SERVICES = "ss -Hlntu | awk '{print $1, $5}' | sort"
MACHINE_DNS = "grep -v '^#' /etc/resolv.conf"
DENIED = "journalctl -k -b --no-pager | grep 'apparmor=\"DENIED\"' | grep -v 'profile=\"unbound\"' ; true"


@test("package on Ubuntu with its own kernel")
def untouched_ubuntu(w: World) -> None:
    untouched_server(w, "ubuntu:24.04", "true")


@test("package on Debian with its own kernel")
def untouched_debian(w: World) -> None:
    # Debian still has the classic resolvconf. Ubuntu has systemd's, which
    # unbound leaves alone. The hook unbound has in there returns an error
    # while unbound is off, after the name server was taken over.
    untouched_server(w, "debian:13", "apt-get install -y -q resolvconf && test ! -L /usr/sbin/resolvconf; echo 'nameserver 10.0.2.3' | resolvconf -a eth0.lab; grep -q '^nameserver 10.0.2.3' /etc/resolv.conf")


def untouched_server(w: World, base: str, prepare: str) -> None:
    """The distribution's kernel with AppArmor, and a server nobody prepared.

    Containers of the other tests have no AppArmor and an unbound that was
    switched off by hand. Both would hide what a real owner meets."""
    vm = Computer(base)
    try:
        vm.boot()
        check("apparmor" in vm.run("cat /sys/kernel/security/lsm") and vm.ok("aa-enabled --quiet"), f"the kernel of {base}, {vm.run('uname -r').strip()}, runs with AppArmor")
        vm.run(prepare)
        dns, services = vm.run(MACHINE_DNS), vm.run(SERVICES)
        vm.run("apt-get install -y -q unbound", timeout=600)
        until(lambda: "127.0.0.1:53" in vm.run(SERVICES), "unbound starts", 60)
        if prepare != "true":
            # Its second service was only enabled, so it waits for the next start.
            vm.run("systemctl restart unbound")
            until(lambda: "nameserver 127.0.0.1" in vm.run(MACHINE_DNS), "unbound takes over the DNS", 60)
        note("the distribution's unbound alone starts a DNS server" + ("" if prepare == "true" else ", and from its next start on it is the one of the machine") + ", so the next check can fail")

        vm.boot()
        vm.run(prepare)
        rules = vm.run("ip rule; ip route; ip -br link; lsmod | grep -c nf_tables; true")
        check((vm.run(MACHINE_DNS), vm.run(SERVICES)) == (dns, services), "a second machine starts from the same state")
        vm.write("/root/cavevpn.deb", w.deb)
        vm.run("apt-get install -y -q /root/cavevpn.deb", timeout=600)
        time.sleep(3)
        check((vm.run(MACHINE_DNS), vm.run(SERVICES)) == (dns, services), "installing our package with everything it needs changes neither the DNS nor the open ports of the machine")
        check(vm.run("ip rule; ip route; ip -br link; lsmod | grep -c nf_tables; true") == rules, "routes, rules and links are the same too")
        state = vm.run("systemctl is-enabled unbound unbound-resolvconf; systemctl is-active unbound; ls -A /run/systemd/system; ls /run/cavevpn-new-unbound 2>/dev/null; true", check=False)
        check(state.split() == ["disabled", "disabled", "inactive"], f"the distribution's unbound is installed and switched off, and nothing of the installation is left in /run: {state.split()}")
        vm.run("apt-get install -y -q --reinstall unbound", timeout=600)
        check(not vm.ok("systemctl is-active -q unbound"), "a new version of it leaves it off")

        w.lab_files(vm)
        begin = time.monotonic()
        code = w.setup_gateway(vm, "")
        note(f"setup on the emulated computer took {time.monotonic() - begin:.0f} s")
        vm.run("cavectl confirm")  # over a connection of its own
        until(lambda: vm.ok("cavectl doctor"), "the gateway is healthy", 180)
        label = lambda: vm.run("for p in $(pgrep -x unbound); do cat /proc/$p/attr/apparmor/current; done")
        check(set(label().splitlines()) == {"cavevpn-resolver (enforce)"}, f"the resolver runs and AppArmor enforces its own profile: {label().split(chr(10))[0]}")
        vm.run("printf 'cavelab-vm.net\n' > /tmp/names; cavectl filters import malware /tmp/names --source lab --license none", timeout=300)
        vm.run("apt-get install -y -q dnsutils", timeout=300)
        place = "conf=$(ls /run/cavevpn-net/dns/*.conf | head -1); slot=$(basename $conf .conf); at=$(sed -n 's/^ *interface: *\\([0-9.]*\\)$/\\1/p' $conf | head -1)"
        dig = lambda name: vm.run(f"{place}; nsenter --net=/run/cavevpn-net/ns/$slot dig +time=3 +tries=1 @$at {name}", check=False)
        until(lambda: "NXDOMAIN" in dig("cavelab-vm.net"), "a new list is read", 60)
        until(lambda: WEB4 in dig("web.example"), "names are answered", 60)
        note("it reads a new list and answers names")
        check(vm.run(DENIED).strip() == "", "AppArmor refused nothing the gateway needs")

        # The same program, once with our profile and once without any.
        peek = lambda profile: vm.run(f"aa-exec -p {profile} -- /usr/sbin/unbound -d -c /etc/shadow 2>&1; true")
        check("unknown keyword" in peek("unconfined") and "Permission denied" in peek("cavevpn-resolver"), "with our profile the resolver cannot read a file outside its own, which it reads without the profile")

        # What somebody meets when the profile is lost.
        slot = vm.run("systemctl list-units --no-legend --plain 'cavevpn-resolver@*' | awk '{print $1; exit}'").strip()
        vm.run(f"apparmor_parser -R /etc/apparmor.d/cavevpn-resolver; systemctl restart {slot}", check=False)
        refused = vm.run("journalctl -k -b --no-pager | grep 'apparmor=\"DENIED\"' | grep 'profile=\"unbound\"'", check=False)
        said = vm.run("cavectl doctor", check=False)
        check(not vm.ok(f"systemctl is-active -q {slot}") and "cavevpn-net" in refused, "with the distribution's profile alone the resolver does not start, because it may not read its configuration")
        fix = re.search(r"Load it with: sudo (.+)", said)
        check(bool(fix) and "PROBLEM    AppArmor" in said, "cavectl doctor names AppArmor as the reason and says what to run")
        vm.run(fix.group(1))
        until(lambda: vm.ok("cavectl doctor"), "healthy again", 180)
        note("that command alone brings the gateway back")

        vm.run("systemctl reboot", check=False)
        time.sleep(5)
        vm.wait_boot()
        until(lambda: vm.ok("cavectl doctor"), "healthy after a restart of the machine", 240)
        check(set(label().splitlines()) == {"cavevpn-resolver (enforce)"} and vm.run(DENIED).strip() == "", "after a restart of the machine the gateway is healthy and its resolver is confined again")

        # The owner decides about the distribution's unbound from here on.
        vm.run("systemctl enable --now unbound")
        until(lambda: vm.ok("systemctl is-active -q unbound"), "unbound starts when the owner wants it", 60)
        vm.run("dpkg-reconfigure cavevpn-gateway; dpkg -i /root/cavevpn.deb", timeout=600)
        check(vm.ok("systemctl is-active -q unbound && systemctl is-enabled -q unbound"), "an unbound that the owner switched on stays on when our package is configured or installed again")
        vm.run("systemctl disable --now unbound unbound-resolvconf 2>/dev/null; true")

        gone = vm.run("apt-get purge -y -q cavevpn-gateway", timeout=600)
        check("switched off" in gone and "enable --now unbound" in gone, "purge says that unbound stays, switched off, and how to switch it on")
        vm.run("rm /root/cavevpn.deb")
        left = vm.run(LEFT + "; grep cavevpn /sys/kernel/security/apparmor/profiles; true", check=False).strip()
        check(left == "", f"after purge nothing of the project is left, in AppArmor neither {left}")
        vm.run(prepare)  # what a network card tells resolvconf is lost with a restart
        check((vm.run(MACHINE_DNS), vm.run(SERVICES)) == (dns, services), "DNS and open ports are those of the first minute")

        # A run that breaks between our first and our last step.
        def again() -> tuple[str, str]:
            vm.boot()
            vm.run(prepare)
            vm.write("/root/cavevpn.deb", w.deb)
            return vm.run(MACHINE_DNS), vm.run(SERVICES)

        held = "ls -A /run/systemd/system; ls /run/cavevpn-new-unbound /run/cavevpn-install-end 2>/dev/null; true"
        state = lambda: vm.run("dpkg-query -W -f '${db:Status-Status}' cavevpn-gateway")
        same = again()
        vm.run("""cd /root; dpkg-deb -R /opt/packages/nftables_*.deb x; printf '#!/bin/sh\nexit 1\n' > x/DEBIAN/postinst; chmod 755 x/DEBIAN/postinst
sed -i 's/^Version: .*/Version: 9999/' x/DEBIAN/control; dpkg-deb -b x broken.deb >/dev/null""")
        vm.run("apt-get install -y -q /root/broken.deb /root/cavevpn.deb", check=False, timeout=600)
        check(state() == "unpacked" and vm.run("dpkg-query -W -f '${db:Status-Status}' unbound") == "installed", "another package fails, and our last step never comes")
        until(lambda: vm.run(held).strip() == "", "the trace of the installation is gone", 180)
        check((vm.run(MACHINE_DNS), vm.run(SERVICES)) == same and not vm.ok("systemctl is-enabled -q unbound"), "nothing stays behind in /run, and unbound is off")
        vm.run("printf '#!/bin/sh\nexit 0\n' > /var/lib/dpkg/info/nftables.postinst; mv /usr/bin/systemd-sysusers /usr/bin/kept; printf '#!/bin/sh\nexit 1\n' > /usr/bin/systemd-sysusers; chmod 755 /usr/bin/systemd-sysusers")
        vm.run("dpkg --configure -a", check=False, timeout=300)
        check(state() == "half-configured" and vm.run(held).strip() == "" and vm.run(SERVICES) == same[1], "our own last step fails, and still nothing stays behind and no port opens")
        vm.run("mv /usr/bin/kept /usr/bin/systemd-sysusers; dpkg --configure -a", timeout=300)
        check(state() == "installed" and (vm.run(MACHINE_DNS), vm.run(SERVICES)) == same, "once the cause is gone the installation finishes, and the machine is as before")

        same = again()
        vm.run("dpkg -i /root/cavevpn.deb", check=False, timeout=300)
        until(lambda: vm.run("ls -A /run/systemd/system").strip() == "", "nothing holds unbound back", 180)
        vm.run("apt-get install -y -q -f", timeout=600)
        check(state() == "installed" and (vm.run(MACHINE_DNS), vm.run(SERVICES)) == same and not vm.ok("systemctl is-enabled -q unbound") and vm.run(held).strip() == "", "with the dependencies installed afterwards the machine ends in the same state")
    finally:
        docker("rm", "-f", vm.id, check=False)


@test("T09 console")
def console_without_anything(w: World) -> None:
    gw = w.lab.gw
    gw.run("systemctl stop cavevpn-gatewayd; ip link set wan0 down; ip link set lan0 down")
    out = gw.run("cavectl doctor", check=False)
    check("cavevpn-gatewayd does not run" in out, "without network and daemon the doctor still answers and names the reason")
    gw.run(f"cavectl revoke --yes {w.c2.code()}")
    check(w.c2.public not in gw.run("wg show cavevpn0 peers"), "a device can be revoked on the console without the daemon")
    gw.run("ip link set wan0 up; ip link set lan0 up; /lab/net.sh; systemctl start cavevpn-gatewayd")
    w.panel.p.kill()
    w.panel = w.sign_in(gw)
    until(lambda: next(d for d in w.panel.ask("GET", "/v1/devices")["devices"] if d["id"] == w.c2.id)["status"] == "revoked", "the daemon learns about it", 30)
    note("the panel shows the revocation after the daemon is back")
    out = gw.run("cavectl recover")
    code = re.search(r"\b([A-Z2-9]{4}(?:-[A-Z2-9]{4}){3})\b", out).group(1)
    check(w.panel.raw("GET", "/v1/status")["status"] == 401, "asking for a recovery code signs everybody out")
    w.panel.ask("POST", "/v1/recovery", {"code": code, "password": PASSWORD})
    note("the owner is back in with the code of the console")


@test("E08-08 management")
def ssh_tunnel(w: World) -> None:
    lab = w.lab
    lab.admin.run("pkill -f 'ssh -N' ; ip link set wg0 down 2>/dev/null; true", check=False)
    lab.admin.run("systemd-run -q --unit=lab-tunnel ssh -N -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=/root/.ssh/known_hosts -i /root/.ssh/id_ed25519 -L 7879:localhost:7879 owner@10.83.40.2", check=False)
    got = ""
    for _ in range(30):
        got = lab.admin.run("curl -s -m 2 http://localhost:7879/v1/identity", check=False)
        if "gatewayId" in got:
            break
        time.sleep(0.3)
    if "gatewayId" not in got:
        note("the management network is no home network for the gateway: SSH from there is refused by design, so the tunnel is tested from the home network")
        key = lab.admin.run("cat /root/.ssh/id_ed25519")
        lab.neighbour.write("/root/.ssh/id_ed25519", key, "600")
        lab.neighbour.run("systemd-run -q --unit=lab-tunnel ssh -N -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=/root/.ssh/known_hosts -i /root/.ssh/id_ed25519 -L 7879:localhost:7879 owner@10.83.10.2")
        until(lambda: "gatewayId" in lab.neighbour.run("curl -s -m 2 http://localhost:7879/v1/identity", check=False), "the panel through SSH")
    note("through an SSH tunnel the panel answers on localhost of another computer")
    lab.admin.run("systemctl stop lab-tunnel", check=False)
    lab.neighbour.run("systemctl stop lab-tunnel", check=False)
    # The machine behind the address is another one now.
    lab.gw.run("rm /etc/ssh/ssh_host_*; ssh-keygen -A >/dev/null; systemctl restart ssh")
    r = lab.neighbour.run("ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -i /root/.ssh/id_ed25519 owner@10.83.10.2 true", check=False)
    check("HOST IDENTIFICATION HAS CHANGED" in r or "Host key verification failed" in r, "a changed SSH key of the gateway stops the connection")


def confined_ssh(pc: Desktop) -> None:
    """What the service sees of the home folders, and what the ssh it starts
    for a person may do."""
    agent = pc.run("systemctl show -p MainPID --value cavevpn-agent").strip()
    pc.run("mkdir -p /run/user/1000; echo secret > /run/user/1000/marker; echo secret > /root/marker")
    inside = lambda cmd: pc.run(f"nsenter -t {agent} -m -- sh -c {shlex.quote(cmd)} 2>&1; true")
    check(inside(f"cat {pc.HOME}/.ssh/id_ed25519.pub").startswith("ssh-ed25519"), "inside the service a home folder can be read")
    check("Read-only file system" in inside(f"touch {pc.HOME}/x") and "Read-only file system" in inside(f"echo x >> {pc.HOME}/.ssh/known_hosts"), "and not written, not even by root")
    look = "cat /root/marker /run/user/1000/marker 2>/dev/null; ls -A /root /run/user 2>/dev/null | grep -v ':$'; true"
    check(pc.run(look).count("secret") == 2, "outside the service root reads the folders of root and of running sessions")
    check(inside(look).strip() == "", "inside there is nothing in them")

    def files(pid: str) -> set[str]:
        return set(pc.run(f"for f in /proc/{pid}/fd/*; do readlink $f; done; true").split("\n")) - {"", "/dev/null"}

    ours, person = files(agent), pc.person("id -u; id -g; id -G").split("\n")
    child = pc.run(f"pgrep -P {agent} -x ssh").strip()
    for what, status, open_files in (("the running ssh", pc.run(f"cat /proc/{child}/status"), files(child)), ("a ProxyCommand of that person", inside("cat /tmp/proxy"), set(inside("cat /tmp/proxy-files").split("\n")) - {"", "/dev/null"})):
        field = {k: v.split() for k, v in (line.split(":", 1) for line in status.splitlines() if ":" in line)}
        check(field["Uid"] == [person[0]] * 4 and field["Gid"] == [person[1]] * 4 and sorted(field["Groups"]) == sorted(person[2].split()), f"{what} has the user and the groups of the person and no others")
        check(all(int(field[c][0], 16) == 0 for c in ("CapEff", "CapPrm", "CapAmb", "CapInh")) and field["NoNewPrivs"] == ["1"], "it has no capability and can gain none")
        shared = open_files & ours
        check(len(shared) <= 1 and all(f.startswith("pipe:") for f in shared), f"of the files of the service it holds only its own error output: {len(ours)} there, {len(shared)} shared")


@test("T02 E08-02 E08-08 desktop")
def desktop_joins(w: World) -> None:
    """The desktop's own service as an ordinary person uses it."""
    lab, p = w.lab, w.panel
    pc = Desktop(lab.internet.run("ldns-key2ds -n -2 /lab/root.key").strip().replace("\t", " "))
    try:
        w.fresh()
        e = p.ask("POST", "/v1/enrollments", {"name": "Computer", "groupId": "home"})
        offer = pc.ask("gateway.inspect", {"invite": e["invite"]})["offer"]
        check(offer["gatewayFingerprint"] == e["gatewayCode"], f"the app shows the code of the gateway: {offer['gatewayFingerprint']}")
        b = pc.ask("gateway.enroll", {"invite": e["invite"], "label": "Home"})
        me = {"publicKey": b["devicePublicKey"], "fingerprint": b["deviceFingerprint"]}
        gateway = {"gatewayId": b["gatewayId"], "gatewayFingerprint": offer["gatewayFingerprint"]}
        wrong = "0000-1111-2222-3333-4444-5555"
        r = p.raw("POST", f"/v1/enrollments/{e['device']['id']}/confirm", {**me, "fingerprint": wrong})
        check(r["status"] >= 400, "the gateway refuses the device when its code differs")
        check(pc.refuses("gateway.confirm", {**gateway, "gatewayFingerprint": wrong}) != "", "the app refuses the gateway when its code differs")
        p.ask("POST", f"/v1/enrollments/{e['device']['id']}/confirm", me)
        until(lambda: "status" in pc.ask("gateway.inspect", {}).get("binding", {}) and pc.refuses("gateway.confirm", gateway) == "", "the app confirms the gateway from inside the tunnel", 40)
        check(pc.ask("gateway.inspect", {})["binding"]["status"] == "active", "both sides confirmed, the computer is a device of the gateway")

        # Its own SSH, with a key only this person may read.
        pc.person(f"mkdir -p -m 700 ~/.ssh; ssh-keygen -q -t ed25519 -N '' -f ~/.ssh/id_ed25519")
        key = pc.person("cat ~/.ssh/id_ed25519.pub").strip()
        lab.gw.run(f"echo '{key}' >> /srv/owner/.ssh/authorized_keys")
        target = {"gatewayId": b["gatewayId"], "fingerprint": gateway["gatewayFingerprint"], "sshTarget": "owner@10.83.10.2"}
        said = pc.refuses("gatewayAdmin.open", target)
        check("SSH_HOST_UNKNOWN" in said, "a gateway whose SSH key this person never accepted is refused")
        pc.person("ssh -T -o StrictHostKeyChecking=accept-new owner@10.83.10.2 true")
        pc.person(f"""cat > ~/.ssh/config <<'X'
Host gateway-through
  HostName 10.83.10.2
  User owner
  ProxyCommand sh -c 'cat /proc/self/status > /tmp/proxy; for f in /proc/self/fd/*; do readlink $f; done > /tmp/proxy-files; exec nc %h %p'
Host gateway-locked
  HostName 10.83.10.2
  User owner
  IdentityFile ~/.ssh/locked
  IdentitiesOnly yes
X
chmod 600 ~/.ssh/config; ssh-keygen -q -t ed25519 -N 'a phrase nobody can type here' -f ~/.ssh/locked""")
        lab.gw.run(f"echo '{pc.person('cat ~/.ssh/locked.pub').strip()}' >> /srv/owner/.ssh/authorized_keys")
        said = pc.refuses("gatewayAdmin.open", {**target, "sshTarget": "gateway-locked"})
        check("SSH_LOGIN_REFUSED" in said, "a key with a passphrase cannot be used, and the reason says so")
        channel = pc.ask("gatewayAdmin.open", {**target, "sshTarget": "gateway-through"})["sessionId"]
        confined_ssh(pc)
        send = lambda method, path, **more: pc.ask("gatewayAdmin.request", {"sessionId": channel, "method": method, "path": path, **({} if method == "GET" else {"idempotencyKey": f"lab-{time.monotonic_ns()}"}), **more})
        check(send("GET", "/v1/devices")["status"] == 401, "the open channel alone may not read anything")
        begun = send("POST", "/v1/session", body={"password": PASSWORD})
        check(begun["status"] == 201 and "csrf" not in json.dumps(begun["body"]).lower(), "the person signs in through it, and the app never sees the token")
        names = [d["name"] for d in send("GET", "/v1/devices")["body"]["devices"]]
        check("Computer" in names, f"the app reads the devices of the gateway: {names}")
        pc.ask("gatewayAdmin.close", {"sessionId": channel})
        check(pc.refuses("gatewayAdmin.open", {**target, "fingerprint": wrong}) != "", "another key behind the same address is refused")

        profile = lambda name, mode, failure="strict": pc.ask("profiles.save", {"profile": {"profileId": name, "displayName": name, "routingMode": mode, "dnsPolicy": "gateway", "failureMode": failure, "preferredExitId": None, "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0, "gatewayId": b["gatewayId"], "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}}})
        profile("home", "HOME_GATEWAY")
        o = pc.ask("run", "connection.connect", {"profileId": "home"})
        check(o["result"] == "ok", f"the app connects: {o.get('reasonCode')}")
        seen = lambda: pc.person(f"curl -s -m 4 http://{WEB4}/ || echo -", check=False).strip().splitlines()[-1]
        state = lambda: pc.ask("core.snapshot", {})
        until(lambda: state()["state"] == "HOME_ACTIVE", "the app says that it goes out through the house", 30)
        check(seen() == HOME4, f"websites see the house: {HOME4}")
        check("192.0" not in pc.person("getent ahostsv4 doubleclick.net", check=False) and WEB4 in pc.person("getent ahostsv4 web.example", check=False), "names come from the gateway, filtered")
        if getattr(w, "group", ""):
            w.fresh()
            p.change({"kind": "device.group", "deviceId": e["device"]["id"], "groupId": w.group})
            begin = time.monotonic()
            until(lambda: seen() == EXIT4, "the computer leaves through the exit", 20)
            # The profile asks for the house, so the app does not go on with
            # another path as if nothing had happened.
            until(lambda: (state()["state"], state()["reasonCode"]) == ("BLOCKED", "GATEWAY_OTHER_ROUTE"), "the app closes the line and says that the gateway gives another path", 60)
            note(f"it noticed {time.monotonic() - begin:.0f} s after the change")
            check(seen() == "-", "websites are not reached meanwhile")
            profile("away", "GATEWAY_EXIT")
            o = pc.ask("run", "connection.connect", {"profileId": "away"})
            check(o["result"] == "ok", f"the profile that fits connects: {o.get('reasonCode')}")
            until(lambda: state()["state"] == "EXIT_ACTIVE", "the app says that it goes out through the exit", 40)
            check(seen() == EXIT4, f"websites see the exit: {EXIT4}")
            moved_away(w, pc, e["device"]["id"], profile, seen, state)
            o = pc.ask("run", "connection.connect", {"profileId": "away"})
            check(o["result"] == "ok", f"the profile that fits connects again: {o.get('reasonCode')}")
            until(lambda: state()["state"] == "EXIT_ACTIVE", "the app says again that it goes out through the exit", 40)
        w.fresh()
        begin = time.monotonic()
        p.ask("POST", f"/v1/devices/{e['device']['id']}/revoke", {})
        check(seen() == "-", "revoked on the gateway, the computer reaches nothing")
        until(lambda: state()["state"] not in ("HOME_ACTIVE", "EXIT_ACTIVE"), "the app no longer says that it is protected", 60)
        note(f"it stopped saying so after {time.monotonic() - begin:.0f} s")
        until(lambda: state()["state"] == "BLOCKED", "it settles on a closed line", 90)
        check(seen() == "-", f"and the line stays closed, with the reason {state()['reasonCode']}")
    finally:
        docker("rm", "-f", PREFIX + "pc", check=False)


def moved_away(w: World, pc: Desktop, device: str, profile, seen, state) -> None:
    """The gateway gives the computer another path while a profile is connected
    in which the person decides. Nobody disconnects, so nothing may pass by."""
    move = lambda group: w.panel.change({"kind": "device.group", "deviceId": device, "groupId": group})
    pc.ask("run", "connection.disconnect", {})
    w.fresh()
    move("home")
    # Without a router at home nothing could leave beside the tunnel, and the
    # capture below would prove nothing.
    house_router(w.lab)
    pc.run("ip -6 route replace default via fd83:10::1 dev lan0")
    check(seen() == LINE4, f"without a VPN websites see the line of the house: {LINE4}")
    profile("mine", "HOME_GATEWAY", "manual")
    # The service does not ask the gateway again so soon after its last word. A
    # connection before that is refused with GATEWAY_OTHER_ROUTE.
    time.sleep(21)
    o = pc.ask("run", "connection.connect", {"profileId": "mine"})
    check(o["result"] == "ok", f"a profile that is not strict connects: {o.get('reasonCode')}")
    until(lambda: state()["state"] == "HOME_ACTIVE", "the app says that it goes out through the house", 40)
    busy(pc)
    try:
        # On its own card, whatever is meant for a website or a name server is
        # beside the tunnel. Inside it only the gateway can be seen.
        w.fresh()
        cap = Capture(pc, "lan0", LEAK)
        begin = time.monotonic()
        move(w.group)
        until(lambda: (state()["state"], state()["reasonCode"]) == ("BLOCKED", "GATEWAY_OTHER_ROUTE"), "the app closes the line here too, and says why", 60)
        note(f"it noticed {time.monotonic() - begin:.0f} s after the change")
        time.sleep(30)
        leaked = cap.stop()
        check(leaked == [], f"from the change until 30 s after the line was closed not one packet went beside the tunnel{': ' + leaked[0][:110] if leaked else ''}")
        check(state()["state"] == "BLOCKED" and seen() == "-", "it stays closed, and websites are not reached")
        caps = [Capture(pc, "lan0", f"({LEAK}) and {family}") for family in ("ip", "ip6")]
        pc.ask("run", "connection.disconnect", {})
        until(lambda: seen() == LINE4, "the person disconnects and gets the ordinary network back", 20)
        pc.person(f"curl -s -6 -m 3 http://[{WEB6}]/", check=False)
        check(all([cap.stop() for cap in caps]), "and the same capture sees those packets, of both families")
    finally:
        calm(pc)
        pc.run("ip -6 route del default", check=False)
        no_house_router(w.lab)


@test("E08-08 desktop")
def window_connects(w: World) -> None:
    """The requests that the window sends for a connection through a gateway,
    and no others, from a real service to a real gateway. The tests of the
    window compare the same file with what it really sends."""
    p = w.panel
    asked = json.loads((HERE.parents[1] / "packages/contracts/v1/flows/home-gateway.json").read_text())["requests"]
    pc = Desktop(w.lab.internet.run("ldns-key2ds -n -2 /lab/root.key").strip().replace("\t", " "))
    try:
        w.fresh()
        e = p.ask("POST", "/v1/enrollments", {"name": "Window", "groupId": "home"})
        offer = pc.ask("gateway.inspect", {"invite": e["invite"]})["offer"]
        b = pc.ask("gateway.enroll", {"invite": e["invite"], "label": "Home"})
        p.ask("POST", f"/v1/enrollments/{e['device']['id']}/confirm", {"publicKey": b["devicePublicKey"], "fingerprint": b["deviceFingerprint"]})
        gateway = {"gatewayId": b["gatewayId"], "gatewayFingerprint": offer["gatewayFingerprint"]}
        until(lambda: pc.refuses("gateway.confirm", gateway) == "", "the computer is a device of the gateway", 40)
        known = {"$profile": "profile-0123456789abcdef", "$gateway": b["gatewayId"]}
        seen = lambda: pc.person(f"curl -s -m 4 http://{WEB4}/ || echo -", check=False).strip().splitlines()[-1]
        state = lambda: pc.ask("core.snapshot", {})["state"]
        where = {"HOME_ACTIVE": ("the house", HOME4), "EXIT_ACTIVE": ("the exit of the gateway", EXIT4)}
        met = []
        for r in asked:
            text = json.dumps(r["payload"])
            for name, value in known.items():
                text = text.replace(json.dumps(name), json.dumps(value))
            check("$" not in text, f"the window asks for {r['command']}")
            if r["command"] == "policy.preview":
                # The person chose the other way in the window, and the gateway has to give it.
                w.fresh()
                p.change({"kind": "device.group", "deviceId": e["device"]["id"], "groupId": w.group})
                # The service does not ask the gateway again so soon after its last word. A
                # connection before that is refused with GATEWAY_OTHER_ROUTE.
                time.sleep(21)
            if "until" not in r:
                pc.ask(r["command"], json.loads(text))
                continue
            o = pc.ask("run", r["command"], json.loads(text))
            check(o["result"] == "ok", f"it is done: {o.get('reasonCode')}")
            until(lambda: state() == r["until"], f"the state is {r['until']}", 40)
            met.append(r["until"])
            if r["until"] in where:
                name, address = where[r["until"]]
                check(seen() == address, f"a website sees {name}: {address}")
                s = pc.ask("core.snapshot", {})
                check(s["activeExitId"] is None and s["activeProfileId"] == known["$profile"], "the service names the profile and no exit of this computer")
        check(met == ["HOME_ACTIVE", "OFF", "EXIT_ACTIVE", "OFF"], "both ways were connected and ended")
    finally:
        docker("rm", "-f", PREFIX + "pc", check=False)


def joined(w: World, name: str) -> tuple[Desktop, dict]:
    """A computer with the app's service that is a device of the gateway."""
    pc = Desktop(w.lab.internet.run("ldns-key2ds -n -2 /lab/root.key").strip().replace("\t", " "))
    w.fresh()
    e = w.panel.ask("POST", "/v1/enrollments", {"name": name, "groupId": "home"})
    b = pc.ask("gateway.enroll", {"invite": e["invite"], "label": "Home"})
    gateway = {"gatewayId": b["gatewayId"], "gatewayFingerprint": e["gatewayCode"]}
    w.panel.ask("POST", f"/v1/enrollments/{e['device']['id']}/confirm", {"publicKey": b["devicePublicKey"], "fingerprint": b["deviceFingerprint"]})
    until(lambda: pc.refuses("gateway.confirm", gateway) == "", "the computer is a device of the gateway", 40)
    return pc, gateway


@test("T05 gateway lost")
def gateway_lost(w: World) -> None:
    """The gateway at home loses its power under a connected computer, while the
    router of the house would take everything."""
    gw = w.lab.gw
    try:
        pc, gateway = joined(w, "Kitchen")
        house_router(w.lab)
        pc.run("ip -6 route replace default via fd83:10::1 dev lan0")
        seen = lambda: pc.person(f"curl -s -m 4 http://{WEB4}/ || echo -", check=False).strip().splitlines()[-1]
        state = lambda: pc.ask("core.snapshot", {})
        online = lambda: state()["state"] == "HOME_ACTIVE" and seen() == HOME4
        check(seen() == LINE4, f"without a VPN websites see the line of the house: {LINE4}")
        pc.ask("profiles.save", {"profile": {"profileId": "home", "displayName": "home", "routingMode": "HOME_GATEWAY", "dnsPolicy": "gateway", "failureMode": "strict", "preferredExitId": None, "allowedExitIds": [], "lanAccess": False, "preset": "none", "revision": 0, "gatewayId": gateway["gatewayId"], "autoConnect": {"onLogin": False, "onUntrustedWifi": False, "trustedNetworkIds": [], "onlyOnAcPower": False}}})
        o = pc.ask("run", "connection.connect", {"profileId": "home"})
        check(o["result"] == "ok", f"the app connects: {o.get('reasonCode')}")
        until(online, "the computer goes out through the gateway", 40)
        busy(pc)
        cap = Capture(pc, "lan0", LEAK)
        gw.power_loss()
        try:
            begin = time.monotonic()
            check(seen() == "-", "from the first moment the computer reaches nothing")
            until(lambda: state()["state"] != "HOME_ACTIVE", "the app no longer says that the computer goes out through the house", 95)
            s = state()
            note(f"{time.monotonic() - begin:.0f} s after the power went the app says {s['state']}, {s['reasonCode']}")
            time.sleep(15)
            check(seen() == "-" and state()["state"] != "HOME_ACTIVE", "it stays so")
            leaked = cap.stop()
            check(leaked == [], f"in all that time not one packet for a website or a name server went beside the tunnel{': ' + leaked[0][:110] if leaked else ''}")
        finally:
            gw.power_on()
        w.panel.p.kill()
        w.panel = w.sign_in(gw)
        took = until(online, "the computer is back when the gateway is back", 120)
        note(f"{took:.0f} s after the gateway was up the computer was online again, and nobody touched it")
        caps = [Capture(pc, "lan0", f"({LEAK}) and {family}") for family in ("ip", "ip6")]
        pc.ask("run", "connection.disconnect", {})
        until(lambda: seen() == LINE4, "the person disconnects and gets the ordinary network back", 20)
        pc.person(f"curl -s -6 -m 3 http://[{WEB6}]/", check=False)
        check(all([cap.stop() for cap in caps]), "after that the same capture sees those packets, of both families")
    finally:
        docker("rm", "-f", PREFIX + "pc", check=False)
        no_house_router(w.lab)


@test("E08-08 changed identity")
def gateway_changed(w: World) -> None:
    """The gateway really gets another certificate, and then another SSH key,
    after the app has learned the first ones."""
    gw = w.lab.gw
    key, restart = "/var/lib/cavevpn-gateway/channel.key", "systemctl restart cavevpn-gatewayd"
    try:
        pc, gateway = joined(w, "Study")
        pc.person("mkdir -p -m 700 ~/.ssh; ssh-keygen -q -t ed25519 -N '' -f ~/.ssh/id_ed25519")
        gw.run(f"echo '{pc.person('cat ~/.ssh/id_ed25519.pub').strip()}' >> /srv/owner/.ssh/authorized_keys")
        pc.person("ssh -T -o StrictHostKeyChecking=accept-new owner@10.83.10.2 true")

        def opens() -> str:
            """Nothing when the app reaches the administration, else its reason."""
            try:
                s = pc.ask("gatewayAdmin.open", {"gatewayId": gateway["gatewayId"], "fingerprint": gateway["gatewayFingerprint"], "sshTarget": "owner@10.83.10.2"})
            except Failed as e:
                return str(e)
            pc.ask("gatewayAdmin.close", {"sessionId": s["sessionId"]})
            return ""

        trusted = lambda: pc.run("find /etc/ssl /usr/local/share/ca-certificates -type f | sort | xargs sha256sum; cat /home/ann/.ssh/known_hosts")
        code = lambda: json.loads(gw.run("curl -s -m 2 http://localhost:7879/v1/identity", check=False) or "{}").get("code")
        check(opens() == "", "with the certificate and the SSH key that the computer knows, the app reaches the administration")
        before = trusted()

        gw.run(f"cp -p {key} /root/channel.kept; rm {key}; {restart}")
        try:
            until(code, "the gateway runs with another certificate", 30)
            check(code() != gateway["gatewayFingerprint"], "the gateway made itself another certificate, and its own console shows another code")
            said = opens()
            check("GATEWAY_KEY_DIFFERS" in said, "the app refuses it with the reason that the key of the gateway differs")
        finally:
            gw.run(f"cp -p /root/channel.kept {key}; rm /root/channel.kept; {restart}")
        until(lambda: code() == gateway["gatewayFingerprint"], "the gateway has its certificate back", 30)
        # Shortly after a restart the first question can end without an answer. The app says so
        # and offers to try again. Any other reason is a mistake at once.
        def goes_on(what: str) -> None:
            asked = 0

            def answered() -> bool:
                nonlocal asked
                asked += 1
                said = opens()
                if said and "AGENT_UNREACHABLE" not in said:
                    raise Failed(f"{what}: {said}")
                return not said

            until(answered, what, 15)
            note(what if asked == 1 else f"{what}, at question {asked}")

        goes_on("with the old certificate the app goes on")

        gw.run("mkdir /root/ssh.kept; mv /etc/ssh/ssh_host_* /root/ssh.kept; ssh-keygen -A > /dev/null; systemctl restart ssh")
        try:
            said = opens()
            check("SSH_HOST_CHANGED" in said, "another SSH key is refused as well, with its own reason")
        finally:
            gw.run("rm /etc/ssh/ssh_host_*; mv /root/ssh.kept/* /etc/ssh/; rmdir /root/ssh.kept; systemctl restart ssh")
        goes_on("with the old SSH key the app goes on")
        check(trusted() == before, "no refusal changed which certificates and SSH hosts the computer trusts")
        w.panel.p.kill()
        w.panel = w.sign_in(gw)
    finally:
        docker("rm", "-f", PREFIX + "pc", check=False)


@test("speed")
def speed(w: World) -> None:
    p, gw = w.panel, w.lab.gw
    # The same machine carries other work, so every number needs one beside it
    # that has nothing to do with the product.
    control = lambda: sorted(float(x) for x in gw.run("""python3 -c '
import os, time
f = os.open("/var/lib/lab-sync", os.O_CREAT | os.O_WRONLY)
for i in range(60):
    t = time.perf_counter(); os.pwrite(f, b"x" * 4096, 0); os.fsync(f); print((time.perf_counter() - t) * 1000)'""").split())
    t = control()
    note(f"control: load of the whole computer {gw.run('cat /proc/loadavg').split()[0]}, one synced write takes {statistics.median(t):.2f} ms in the middle, {t[56]:.2f} ms at 95 %")
    before = gw.run("cat /proc/sys/kernel/ns_last_pid")
    for path in ("/v1/status", "/v1/devices", "/v1/policy", "/v1/identity"):
        t = p.ask("GET", path + ("?background=1" if "identity" not in path else ""), repeat=400)
        note(f"GET {path}: median {statistics.median(t):.2f} ms, 95th percentile {t[int(len(t) * .95)]:.2f} ms, slowest {t[-1]:.2f} ms ({len(t)} requests)")
    made = int(gw.run("cat /proc/sys/kernel/ns_last_pid")) - int(before)
    note(f"processes and threads started on the gateway during 1600 requests: {made} (the measurement itself starts a few)")
    add, drop = [], []
    for i in range(40):
        if i % 20 == 0:
            w.fresh()
        key = w.lab.c2.run("k=$(wg genkey); echo $k; echo $k | wg pubkey").split()
        c = Client(w.lab.c2, key[0])
        e = p.ask("POST", "/v1/enrollments", {"name": f"Load {i}", "groupId": "home"})
        r = p.raw("POST", f"/v1/enrollments/{e['device']['id']}/confirm", {"publicKey": c.public, "fingerprint": c.code()})
        add.append(r["ms"])
        r = p.raw("POST", f"/v1/devices/{e['device']['id']}/revoke")
        if r["status"] != 200:
            raise Failed(str(r))
        drop.append(r["ms"])
    add.sort(), drop.sort()
    note(f"approval until the peer is in the kernel: median {statistics.median(add):.1f} ms, 95th percentile {add[37]:.1f} ms")
    note(f"revocation until the peer is out of the kernel: median {statistics.median(drop):.1f} ms, 95th percentile {drop[37]:.1f} ms")
    cg = "/sys/fs/cgroup/cavevpn.slice"
    use = lambda: int(re.search(r"usage_usec (\d+)", gw.run(f"cat {cg}/cpu.stat")).group(1))
    w.lab.c1.run("ip link set wg0 down"), w.lab.c2.run("ip link del wg0", check=False)
    time.sleep(5)
    a = use()
    time.sleep(60)
    spent = use() - a
    anon = int(re.search(r"^anon (\d+)", gw.run(f"cat {cg}/memory.stat"), re.M).group(1))
    note(f"idle with open profiles: {spent / 60e6 * 100:.3f} % of one CPU over 60 s, {anon / 1e6:.0f} MB in use by all programs, without file cache")
    w.lab.c1.run("ip link set wg0 up; ip route replace default dev wg0; ip -6 route replace default dev wg0")


@test("T01 T19 P13-03")
def uninstall(w: World) -> None:
    gw, ex = w.lab.gw, w.lab.exit
    k = w.k
    out = w.ssh(EXIT4, "sudo cavectl exit list")
    check(k.code() in out, "the exit lists its computers")
    w.lab.admin.run("ip link set wg0 up; ip route replace default dev wg0; ip -6 route replace default dev wg0", check=False)
    until(lambda: w.direct.sees() == EXIT4, "the computer is online before it is removed", 20)
    w.lab.admin.run(f"ip route add {EXIT4}/32 dev core0 2>/dev/null; true")
    w.ssh(EXIT4, f"sudo cavectl exit remove --yes --device {k.code()}")
    check(w.direct.sees() == "-" and k.public not in ex.run("wg show cavevpn0 peers"), "a removed computer is offline at once")
    r = w.ssh(EXIT4, f"sudo cavectl exit add --device-key {k.public} --yes --expect-fingerprint {k.code()} --out again.json", check=False)
    check("never works again" in r, "its key is refused afterwards")
    with Restless(ex):
        w.ssh(EXIT4, "sudo cavectl uninstall --yes")
    as_before(ex, w.exit_before, "after uninstalling, the exit server is exactly as it was before, foreign rules and settings included")
    # The package stays until apt removes it, and with it the list of the accounts it made.
    left = ex.run("ls -d /etc/cavevpn /var/lib/cavevpn* 2>/dev/null | grep -v cavevpn-package; ip -br link | grep cavevpn; nft list tables | grep cavevpn; ip netns; ip rule | grep 177; systemctl list-units --all --no-legend 'cavevpn*' | grep -v slice; ls /etc/systemd/system/multi-user.target.wants | grep cavevpn; true", check=False).strip()
    check(left == "", "nothing of the project is left on it")
    with Restless(gw):
        gw.run("cavectl uninstall --yes")
    as_before(gw, w.before, "the gateway machine is as it was before too")
    check(gw.run("ls -d /etc/cavevpn /var/lib/cavevpn* 2>/dev/null | grep -v cavevpn-package; ip -br link | grep cavevpn; ip netns; true", check=False).strip() == "", "nothing of the project is left on it either")
    check(gw.run("cavectl uninstall --yes; echo $?").strip().endswith("0"), "a second uninstall is no error")
    ex.run("rm /srv/owner/cavevpn-exit.json")  # the owner's own copy of the file for the app
    for m in (gw, ex):
        m.run("dpkg -r cavevpn-gateway && dpkg --purge cavevpn-gateway")
        check(m.run(LEFT, check=False).strip() == "" and not m.ok("command -v cavectl"), f"after apt removed the package nothing of it is left on {m.name}")


def keep_logs(place: pathlib.Path, seconds: float) -> None:
    """What the machines wrote down until a test failed. The lab is gone soon.
    A service that has nothing to say is quiet for minutes, so all of it is kept."""
    for name in docker("ps", "--filter", f"name=^{PREFIX}", "--format", "{{.Names}}").stdout.decode().split():
        r = docker("exec", name, "sh", "-c", f"journalctl -b --no-pager -o short-iso-precise -n 5000 -u 'cavevpn*' 2>/dev/null | grep -v '^-- No entries' && date -d '-{int(seconds)} seconds' '+-- the test that failed began at %Y-%m-%dT%H:%M:%S%:z'", check=False)
        if r.stdout.strip():
            file = place.with_name(f"{place.name}-{name.removeprefix(PREFIX)}.log")
            file.write_bytes(r.stdout)
            print(f"   the journal of {name} is in {file}", flush=True)


def main() -> int:
    a = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    a.add_argument("--deb", required=True)
    a.add_argument("--old", help="a package of a lower version, for the upgrade")
    a.add_argument("--out", help="write the results as JSON, and beside it the journals of a test that fails")
    a.add_argument("--keep", action="store_true", help="leave the lab running")
    a.add_argument("--stop", action="store_true", help="stop at the first failure and leave the lab running")
    a.add_argument("--minutes", type=float, default=World.minutes, help="length of the test named video. Its result needs 30, less is for trying it out")
    a.add_argument("names", nargs="*", help="only these tests, plus the ones they build on")
    o = a.parse_args()
    lab, bad, different, stopped = Lab(), 0, {}, ""
    try:
        with borrowed(lab, lambda: o.keep or o.stop and bad) as different:
            bad = run_tests(lab, o)
    except KeyboardInterrupt as e:
        stopped = str(e) or "SIGINT"
    for part, lines in different.items():
        print(f"   the computer that ran the lab is not as it was: {part}\n" + "\n".join("      " + x for x in lines), flush=True)
    if stopped:
        print(f"stopped in the middle by {stopped}, and the lab is {'still there' if o.keep else 'down'}")
        return 130
    if not (o.keep or o.stop and bad):
        # Addresses of a real computer stay out of the file.
        results["the_computer_of_the_lab"] = {"ids": "P08-01", "result": "fail" if different else "pass", "seconds": 0, "evidence": [f"different: {part}" for part in different] or ["after the lab this computer has the same addresses, routes and name servers as before, and nothing of the lab is left"]}
        bad += bool(different)
    if o.out:
        pathlib.Path(o.out).write_text(json.dumps(results, indent=1, ensure_ascii=False) + "\n")
    print(f"{sum(r['result'] == 'pass' for r in results.values())} passed, {bad} failed")
    return 1 if bad else 0


def run_tests(lab: Lab, o: argparse.Namespace) -> int:
    """The tests. The answer is how many failed."""
    begin = time.monotonic()
    lab.up()
    print(f"the lab is up ({time.monotonic() - begin:.0f} s)", flush=True)
    w = World(lab, pathlib.Path(o.deb).read_bytes(), pathlib.Path(o.old).read_bytes() if o.old else b"")
    w.minutes = o.minutes
    last = max((i for i, t in enumerate(tests) if t[0] in o.names), default=len(tests) - 1)
    skip = {"invitation_ends", "names", "boundaries", "local_access", "quick_return", "silent_provider", "interrupted_changes", "two_homes", "one_card", "crash_tells_nothing", "keys_and_guests", "gateway_lost", "gateway_changed", "foreign_backup", "package_life", "untouched_ubuntu", "untouched_debian", "desktop_joins", "window_connects", "speed", "one_family", "small_packets", "same_addresses", "foreign_routes", "exit_confirmation_needs_a_new_connection", "exit_restart", "capture_can_see_a_leak"}
    long = {"video"}  # only when somebody names it
    bad = 0
    for i, (name, ids, f) in enumerate(tests):
        if i > last or name in long - set(o.names) or o.names and name in skip and name not in o.names:
            continue
        print(f"{name} [{ids}]", flush=True)
        notes.clear()
        t = time.monotonic()
        try:
            f(w)
            results[name] = {"ids": ids, "result": "pass"}
        except Exception as e:  # noqa: BLE001 - one failure must not hide the others
            bad += 1
            results[name] = {"ids": ids, "result": "fail", "error": str(e)[:2000]}
            print("   FAIL", str(e)[:3000], flush=True)
            if not isinstance(e, Failed):
                traceback.print_exc()
            try:
                for what in refusals(lab.gw, time.monotonic() - t)[-10:]:
                    print("   refused by AppArmor:", what[:300], flush=True)
            except (Failed, ValueError, subprocess.TimeoutExpired) as e2:
                print(f"   what AppArmor refused is unknown: {e2}", flush=True)
            if o.out:
                try:
                    keep_logs(pathlib.Path(o.out).with_suffix("").with_name(f"{pathlib.Path(o.out).stem}-{name}"), time.monotonic() - t)
                except (OSError, Failed, subprocess.TimeoutExpired) as e2:
                    print(f"   the journals could not be saved: {e2}", flush=True)
            if o.stop:
                break
        results[name] |= {"seconds": round(time.monotonic() - t, 1), "evidence": list(notes)}
        print(f"   {results[name]['result']} ({results[name]['seconds']} s)", flush=True)
    return bad


if __name__ == "__main__":
    sys.exit(main())
