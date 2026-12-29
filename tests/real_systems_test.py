#!/usr/bin/env python3
"""What can be tested of tools/real-systems without a computer that may be changed.

    python3 tests/real_systems_test.py
"""
import contextlib
import io
import json
import os
import re
import struct
import subprocess
import sys
import tempfile
import threading
import time
import types
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parent.parent
TOOLS = ROOT / "tools" / "real-systems"
sys.path.insert(0, str(TOOLS))
import common  # noqa: E402
import macos  # noqa: E402

MAC, OTHER = bytes.fromhex("0200000077aa"), bytes.fromhex("020000007701")


def ip4(src, dst, proto, rest=b"", offset=0):
    head = struct.pack(">BBHHHBBH4s4s", 0x45, 0, 20 + len(rest), 1, offset, 64, proto, 0, bytes(map(int, src.split("."))), bytes(map(int, dst.split("."))))
    return b"\x08\x00", head + rest


def ip6(dst, proto, rest=b"", src="fd77::2"):
    import ipaddress
    return b"\x86\xdd", struct.pack(">IHBB", 6 << 28, len(rest), proto, 64) + ipaddress.ip_address(src).packed + ipaddress.ip_address(dst).packed + rest


def frame(packet, mac=MAC):
    return OTHER + mac + packet[0] + packet[1]


def ports(a, b):
    return struct.pack(">HHHH", a, b, 8, 0)


def capture(frames, order="<", magic=0xA1B2C3D4):
    out = struct.pack(order + "IHHiIII", magic, 2, 4, 0, 0, 65535, 1)
    unit = 1e9 if magic == 0xA1B23C4D else 1e6
    for at, f in frames:
        out += struct.pack(order + "IIII", int(at), round((at % 1) * unit), len(f), len(f)) + f
    return out


class Refusal(unittest.TestCase):
    good = {"GITHUB_ACTIONS": "true", "RUNNER_ENVIRONMENT": "github-hosted"}

    def test_only_a_hosted_machine(self):
        self.assertIsNone(common.refusal(self.good, True))
        for env in ({}, {"GITHUB_ACTIONS": "true"}, {"RUNNER_ENVIRONMENT": "github-hosted"}, {**self.good, "RUNNER_ENVIRONMENT": "self-hosted"}, {**self.good, "GITHUB_ACTIONS": "1"}):
            self.assertIn("GITHUB_ACTIONS=true", common.refusal(env, True), env)
        self.assertIn("not a virtual machine", common.refusal(self.good, False))

    def test_every_program_refuses_here(self):
        """The real programs, started without what GitHub sets. None of them may get as far as its arguments."""
        env = {k: v for k, v in os.environ.items() if k not in self.good}
        for script in sorted(TOOLS.glob("*.py")):
            for args in (["run"], ["traffic"], ["watchdog", "x", "y", "1"], []):
                r = subprocess.run([sys.executable, str(script), *args], env=env, capture_output=True, text=True)
                self.assertNotEqual(r.returncode, 0, f"{script.name} {args}")
                self.assertRegex(r.stderr, "refused: |usage: ", f"{script.name} {args}")
                self.assertEqual(r.stdout, "", f"{script.name} {args}")

    def test_every_program_asks_first(self):
        for script in TOOLS.glob("*.py"):
            main = script.read_text().split("\ndef main():\n")[1]
            before = main.split("only_on_a_hosted_machine()")[0]
            self.assertNotIn("subprocess", before, script.name)
        self.assertLess((TOOLS / "apple.swift").read_text().index("RUNNER_ENVIRONMENT"), (TOOLS / "apple.swift").read_text().index("NWConnection("))
        go = (TOOLS / "exit" / "main.go").read_text().split("func main() {")[1]
        self.assertLess(go.index("refuse(os.Getenv)"), go.index("run("))


class WhatWasSent(unittest.TestCase):
    def test_kinds(self):
        me = "172.31.77.2"
        for kind, f in (
                ("transport", ip4(me, "203.0.113.1", 17, ports(5000, 51820))),
                ("udp4", ip4(me, "203.0.113.1", 17, ports(5000, 51821))),  # another port of the exit is no tunnel
                ("udp4", ip4(me, "203.0.113.2", 17, ports(5000, 51820))),
                ("tcp4", ip4(me, "203.0.113.1", 6, ports(5000, 51820))),
                ("tcp4", ip4(me, "198.51.100.10", 6, ports(5000, 80))),
                ("dns", ip4(me, "172.31.77.1", 17, ports(5000, 53))),
                ("dns", ip4(me, "9.9.9.9", 6, ports(5000, 853))),
                ("icmp", ip4(me, "198.51.100.10", 1, b"\x08\x00")),
                ("igmp", ip4(me, "224.0.0.22", 2, b"\x22")),
                ("udp4", ip4(me, "224.0.0.251", 17, ports(5353, 5353))),
                ("udp4", ip4(me, "203.0.113.1", 17, ports(5000, 51820), offset=100)),  # a later piece has no port
                ("housework", ip4("0.0.0.0", "255.255.255.255", 17, ports(68, 67))),
                ("housework", ip6("ff02::1:2", 17, ports(546, 547))),
                ("housework", ip6("ff02::2", 58, b"\x85\x00")),
                ("housework", ip6("ff02::16", 0, bytes([58, 0, 5, 2, 0, 0, 1, 0]) + b"\x8f\x00")),
                ("icmp6", ip6("2001:db8:100::10", 58, b"\x80\x00")),
                ("tcp6", ip6("2001:db8:100::10", 6, ports(5000, 80))),
                ("dns", ip6("2001:db8:100::10", 17, ports(5000, 53))),
                ("housework", (b"\x08\x06", b"\0" * 28)),
                ("other", (b"\x88\x8e", b"\0" * 28))):
            got = common.classify(frame(f), MAC)
            self.assertEqual(got[0], kind, got)
            self.assertIsNone(common.classify(frame(f, OTHER), MAC), "a packet that arrived was counted")

    def test_capture(self):
        leak, tunnel = frame(ip4("172.31.77.2", "198.51.100.10", 6, ports(5000, 80))), frame(ip4("172.31.77.2", "203.0.113.1", 17, ports(5000, 51820)))
        packets = [(100.25, leak), (101.5, tunnel), (102.75, leak), (103.0, tunnel)]
        for order, magic in (("<", 0xA1B2C3D4), (">", 0xA1B2C3D4), ("<", 0xA1B23C4D)):
            data = capture(packets, order, magic)
            self.assertEqual([round(at, 3) for at, _ in common.read_pcap(data)], [100.25, 101.5, 102.75, 103.0])
            self.assertEqual(len(list(common.read_pcap(data[:-5]))), 3, "half a packet at the end")
        t = common.tally(common.read_pcap(data), MAC, 101, 102.9)
        self.assertEqual(t, {"kinds": {"tcp4": 1, "transport": 1}, "leaks": 1, "samples": ["1x tcp 172.31.77.2:5000 > 198.51.100.10:80"]})
        self.assertEqual(common.tally(common.read_pcap(data), MAC, 101, 102)["leaks"], 0)
        self.assertEqual(list(common.read_pcap(b"")), [])
        with self.assertRaises(common.Failed):
            list(common.read_pcap(b"\0" * 40))


ROUTES = """Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            192.168.64.1       UGScg                 en0
default            172.31.77.1        UGScIg             feth77
127                127.0.0.1          UCS                   lo0
127.0.0.1          127.0.0.1          UH                    lo0
169.254            link#4             UCS                   en0      !
192.168.64         link#4             UCS                   en0      !
192.168.64.1/32    link#4             UCS                   en0      !
192.168.64.1       1a:2b:3c:4d:5e:6f  UHLWIir               en0   1163
198.51.100.10      192.168.64.1       UGHWIg                en0
203.0.113.1        172.31.77.1        UGHS               feth77
"""

CARDS = """lo0: flags=8049<UP,LOOPBACK,RUNNING,MULTICAST> mtu 16384
	options=1203<RXCSUM,TXCSUM,TXSTATUS,SW_TIMESTAMP>
	inet 127.0.0.1 netmask 0xff000000
en0: flags=8963<UP,BROADCAST,SMART,RUNNING,PROMISC,SIMPLEX,MULTICAST> mtu 1500
	ether 02:00:00:00:00:01
	inet 192.168.64.5 netmask 0xffffff00 broadcast 192.168.64.255
	nd6 options=201<PERFORMNUD,DAD>
	media: autoselect
	status: active
"""


class Pictures(unittest.TestCase):
    def test_routes(self):
        clean = macos.clean_routes(ROUTES)
        self.assertEqual(len(clean), 8, clean)
        self.assertIn("default 192.168.64.1 UGScg en0", clean)
        # A neighbour that is asked for again and a note about one host are no change.
        later = ROUTES.replace("1163", "42").replace("198.51.100.10      192.168.64.1       UGHWIg                en0\n", "").replace("UHLWIir", "UHLWI")
        self.assertEqual(common.difference({"r": clean}, {"r": macos.clean_routes(later)}), [])
        # A route that stayed behind is one.
        left = ROUTES + "0/1                utun4300           USc              utun4300\n"
        self.assertEqual(common.difference({"r": clean}, {"r": macos.clean_routes(left)}), ["r: new: 0/1 utun4300 USc utun4300"])
        gone = ROUTES.replace("default            192.168.64.1       UGScg                 en0\n", "")
        self.assertEqual(common.difference({"r": clean}, {"r": macos.clean_routes(gone)}), ["r: gone: default 192.168.64.1 UGScg en0"])

    def test_cards(self):
        clean = macos.clean_cards(CARDS)
        self.assertEqual(clean, macos.clean_cards(CARDS.replace("PROMISC,", "").replace("active", "inactive")))
        d = common.difference({"c": clean}, {"c": macos.clean_cards(CARDS.replace("mtu 1500", "mtu 1420"))})
        self.assertEqual(len(d), 2, d)
        d = common.difference({"c": clean}, {"c": macos.clean_cards(CARDS + "utun4300: flags=8051<UP,POINTOPOINT,RUNNING,MULTICAST> mtu 1420\n\tinet 10.77.201.2 --> 10.77.201.2 netmask 0xffffffff\n")})
        self.assertEqual(len(d), 2, d)

    def test_pf(self):
        self.assertEqual(macos.clean_pf_state("Status: Disabled                              Debug: Urgent\n"), ["Disabled"])
        self.assertEqual(macos.clean_pf_state("Status: Enabled for 0 days 00:00:07           Debug: Urgent\n"), ["Enabled"])
        self.assertEqual(macos.clean_pf_state(""), ["unknown"])
        held = "TOKENS:\nPID      Process Name                 TOKEN                    TIMESTAMP\n1234     pfctl                        18446744072637906947     0 days 00:00:07\n"
        self.assertEqual(macos.clean_references(held), ["pfctl"])
        self.assertEqual(macos.clean_references("No pf-enable references\n"), [])

    def test_names(self):
        a = "resolver #1\n  nameserver[0] : 192.168.64.1\n  reach    : 0x00020002 (Reachable,Directly Reachable Address)\n"
        self.assertEqual(macos.clean_names(a), macos.clean_names(a.replace("0x00020002", "0x00000002")))
        self.assertNotEqual(macos.clean_names(a), macos.clean_names(a.replace("192.168.64.1", "10.77.201.1")))
        self.assertEqual(macos.clean_keys("  subKey [0] = State:/Network/Global/DNS\n"), macos.clean_keys("  subKey [7] = State:/Network/Global/DNS\n"))

    def test_the_first_name_server(self):
        text = ("DNS configuration\n\nresolver #1\n  domain   : local\n  options  : mdns\n\nresolver #2\n  nameserver[0] : 10.77.201.1\n  flags    : Supplemental\n\n"
                "resolver #3\n  nameserver[0] : 192.168.64.1\n\nDNS configuration (for scoped queries)\n\nresolver #1\n  nameserver[0] : 9.9.9.9\n")
        self.assertEqual(macos.first_server(text), "10.77.201.1")
        self.assertEqual(macos.first_server("DNS configuration\n\nDNS configuration (for scoped queries)\n\nresolver #1\n  nameserver[0] : 9.9.9.9\n"), "none")

    def test_the_same_twice_counts(self):
        self.assertEqual(common.difference({"x": ["a"]}, {"x": ["a", "a"]}), ["x: new: a"])
        self.assertEqual(common.difference({"x": ["a"]}, {}), ["x: gone: a"])
        self.assertEqual(common.difference({"x": ["a"]}, {"x": ["a"], "y": []}), [])


class Phases(unittest.TestCase):
    def test_every_need_comes_first(self):
        seen = set()
        for name, what, limit, needs, _ in macos.PHASES:
            self.assertTrue(set(needs) <= seen, f"{name} needs {needs}")
            self.assertTrue(what.strip() and 0 < limit <= 300, name)
            seen.add(name)
        self.assertEqual(macos.PHASES[-1][0], "uninstall")

    def test_the_names_are_those_of_the_product(self):
        """The script looks for things by name. If the product calls them otherwise, it would find nothing left behind."""
        adapter = "".join((ROOT / "internal/platform/darwin" / f).read_text() for f in ("adapter.go", "pf.go", "system.go"))
        for name in (macos.ANCHOR, macos.TUNNEL, macos.SERVICE.rsplit("/", 1)[1], macos.HOME):
            self.assertIn(f'"{name}', adapter)
        self.assertIn(macos.SOCKET, (ROOT / "cmd/cavevpn-agent/platform_darwin.go").read_text())
        self.assertIn(macos.LABEL, (ROOT / "native/macos" / Path(macos.PLIST).name).read_text())
        self.assertIn(macos.STORE, (ROOT / "internal/secrets/keychain.go").read_text())
        self.assertIn(macos.CAVEVPN, (ROOT / "native/macos/postinstall").read_text())
        self.assertIn(f"id={macos.PACKAGE}\n", (ROOT / "scripts/desktop/macos-pkg.sh").read_text())

    def test_both_sides_use_the_same_addresses(self):
        go = (TOOLS / "exit" / "main.go").read_text() + (TOOLS / "exit" / "services.go").read_text()
        for a in (common.EXIT, common.WEB4, common.WEB6, common.NAMES, f"{macos.INSIDE4}/32", f"{macos.INSIDE6}/128", str(common.PORT), "127.0.0.1:47177", f"echoPort = {common.ECHO}"):
            self.assertIn(a, go)

    def test_report(self):
        with tempfile.TemporaryDirectory() as d:
            r = common.Report(Path(d) / "out")
            r.add("a", "Does it?", "PASS", "yes | no\nmore", 1.234)
            r.add("b", "And this?", "FAIL", "no", 2)
            self.assertEqual(r.failed(), ["b"])
            text = (Path(d) / "out" / "summary.md").read_text()
            self.assertIn("| PASS | a | Does it? | yes \\| no<br>more | 1.2 |", text)
            self.assertEqual(len(re.findall(r"^\|", text, re.M)), 4)


class PretendedMac(macos.Mac):
    """Answers every command of the scenario from memory. Nothing of this computer is asked or changed."""

    def __init__(self, args):
        self.args, self.user, self.card, self.router = args, args.user, "en0", "192.168.64.1"
        self.report, self.work = common.Report(args.out), Path(args.work)
        (self.work / "keys").mkdir(parents=True)
        (self.work / "keys" / "client.conf").write_text("a file")
        self.dog = types.SimpleNamespace(within=lambda _: contextlib.nullcontext(), stop=lambda: None, fired=self.report.folder / "fired")
        self.exit_process, self.beside, self.taps = None, [], {}
        self.installed = self.loaded = self.on = self.guard = self.card_down = False
        self.live, self.pids, self.repair, self.dead, self.tries = 0, 100, 0, 0, []
        self.broken = args.broken

    def start(self):
        self.pids += 1
        self.live, self.loaded = self.pids, True

    def exists(self, path):
        return self.installed

    def size(self, path):
        return 1234

    def kill_service(self):
        self.live = 0

    def picture(self, keep=None):
        usual = {p: ["as always"] for p in ("routes IPv6", "cards", "names", "network settings")}
        return {**usual, "PF our anchor": ["rule"] if self.guard else [], "routes IPv4": ["default"] + (["0/1"] if self.on and self.live else [])}

    def plug_in(self):
        pass

    def join_network(self):
        self.card_down = False

    def listen(self):
        self.taps = {"en0": 1, macos.NEAR: 1}

    def start_exit(self):
        self.exit_process = types.SimpleNamespace(poll=lambda: None)

    def stop_exit(self):
        self.exit_process, self.dead = None, 0

    def background(self, *cmd, user=None, out=None):
        if "flow" in cmd:
            out.write_text(json.dumps({"last": {"tcp": time.time() - 9, "udp": time.time() - 9}, "sent": {}}))
        elif out:
            out.write_text("1.0 inside 10.77.201.2\n")

    def at_the_exit(self):
        return {"names": {"n1.where.test.": 1}, "packets": {}}

    def sent(self, start, end=None):
        seen = [t for t in self.tries if t[0] >= start]
        open_ = [t for t in seen if not t[1]]
        kinds = dict.fromkeys(("tcp4", "udp4", "tcp6", "udp6", "dns", "icmp"), 1) if open_ else {}
        return {c: {"kinds": {**kinds, **({"transport": 5} if c == macos.NEAR and self.on else {})}, "leaks": len(kinds)} for c in ("en0", macos.NEAR)}

    def tunnel(self):
        return self.on and self.live and self.exit_process and not self.card_down

    def sh(self, *cmd, user=None, ok=True, given=None, timeout=30, secret=False):
        cmd = [str(x) for x in cmd]
        code, out = self.answer(cmd)
        if ok and code:
            raise common.Failed(f"{cmd} ended with {code}")
        return types.SimpleNamespace(returncode=code, stdout=out, stderr=out if code else "")

    def answer(self, cmd):
        tool, line = cmd[0].rsplit("/", 1)[-1], " ".join(cmd)
        guarded = self.guard or self.on
        if tool == self.broken and self.on:
            return 1, "broken on purpose"
        if tool == "installer":
            self.installed = True
            self.start()
        elif tool == "find":
            return 0, macos.HOME if self.installed else ""
        elif tool in ("dscl", "pkgutil", "ps"):
            return 0, "_cavevpndns" if self.installed and tool == "dscl" else ""
        elif tool == "security":
            return (0 if self.installed else 44), ""
        elif tool == "launchctl":
            if cmd[1] == "print":
                if self.loaded and not self.live:
                    self.start()
                return (0, f"\tpid = {self.live}\n") if self.loaded else (113, "")
            if cmd[1] == "bootout":
                self.loaded, self.live = False, 0
            else:
                self.start()
        elif tool == "stat":
            return 0, "501" if "%u" in cmd else "root:wheel " + ("644" if cmd[-1].endswith(".plist") else "755")
        elif tool == "id":
            return 0, "501"
        elif tool == "cavevpn":
            if cmd[1] == "recover":
                self.on = self.guard = False
            if cmd[1] == "doctor":
                return (0, "The service is running. Cave VPN does not stop any traffic.") if self.live else (1, "It is not running. Cave VPN stops traffic")
            return 0, "Blocked"
        elif tool == "uninstall":
            self.installed = self.loaded = self.on = self.guard = False
        elif tool == "pfctl":
            if "-F" in cmd:
                self.guard, self.repair = False, 3
            elif "-a" in cmd:
                if self.repair:
                    self.repair -= 1
                    self.guard = self.repair == 0
                return 0, "block drop out quick all\n" if self.guard else ""
            return 0, "Status: Disabled"
        elif tool == "ifconfig":
            self.card_down = self.card_down or cmd[-1] == "down"
            return 0, "lo0 en0"
        elif tool == "route":
            return 0, "interface: en0"
        elif tool == "scutil":
            return 0, "resolver #1\n  nameserver[0] : 192.168.64.1\n"
        elif tool == "dscacheutil":
            return 0, "ip_address: 198.51.100.10\n" if self.tunnel() else "ip_address: 1.2.3.4\n" if cmd[-1] == "github.com" and not guarded else ""
        elif tool == "curl":
            url = cmd[-1]
            if "--data-binary" in cmd:
                return 0, "inside 1234"
            if "/bytes/" in url:
                return 0, f"{url.rsplit('/', 1)[1]} 1000000"
            six = "[" in url
            if self.tunnel() and common.EXIT not in url:
                return 0, f"inside {macos.INSIDE6 if six else macos.INSIDE4}"
            if guarded or not self.exit_process:
                return 28, ""
            return 0, f"outside {macos.OUTSIDE6 if six else macos.OUTSIDE4}"
        elif "traffic" in cmd:
            self.tries.append((time.time(), self.guard))
            n = 0 if guarded and not self.tunnel() else 3
            free = {w: {"tried": 3, "answered": n} for w in ("tcp4", "tcp6", "udp4", "udp6", "icmp")}
            tied = {f"{w}@{c}": {"tried": 3, "answered": 0 if guarded else 3} for w in ("tcp4", "udp4", "tcp6", "udp6", "dns") for c in ("en0", macos.NEAR)}
            return 0, json.dumps({**free, **tied, "dns": {"tried": 3, "answered": 0}})
        elif tool == "ask":
            return self.service(cmd[1:])
        elif tool not in ("netstat", "sysctl", "sw_vers"):
            raise AssertionError(f"the scenario calls {line}, and nobody thought of it")
        return 0, "ProductName: macOS ProductVersion: 15.7" if tool == "sw_vers" else ""

    def service(self, args):
        if not self.live:
            return 1, "dial unix: no such file"
        if args[0] == "run":
            what, wish = args[1], json.loads(args[2])
            if wish.get("profileId") == "strict":
                return 1, json.dumps({"reasonCode": "PROFILE_UNSUPPORTED", "params": {"missing": ["guard-before-network"]}})
            self.on = self.guard = what == "connection.connect"
            return 0, json.dumps({"result": "ok", "reasonCode": None})
        state, reason = ("EXIT_ACTIVE", None) if self.on else ("OFF", None)
        if self.on and not self.tunnel():
            self.dead += 1
            state, reason = ("CHECKING", "TUNNEL_SILENT") if self.dead < 3 else ("BLOCKED", "NO_HANDSHAKE")
        if args[0] == "until" and args[1] != state:
            return 1, f"it never got there: {state}"
        return 0, json.dumps({"state": state, "reasonCode": reason, "checks": {"tunnel": "pass"}, "evidence": [], "problems": [], "handle": "h",
                              "items": [{"name": "wireguard", "supported": True}, {"name": "strict-killswitch", "supported": False, "requirements": ["guard-before-network"]}]})


class Rehearsal(unittest.TestCase):
    """The whole scenario against a pretended Mac. It says nothing about macOS, only that the scenario itself does what it means to."""

    def play(self, broken=None):
        nothing = types.SimpleNamespace(DEVNULL=None, PIPE=None, TimeoutExpired=subprocess.TimeoutExpired,
                                        run=lambda cmd, **_: self.assertEqual(cmd[0], "chmod"))  # opens the reports for the ordinary user
        clock = types.SimpleNamespace(time=time.time, monotonic=time.monotonic, strftime=time.strftime, sleep=lambda s: time.sleep(min(s, 0.01)))
        system = types.SimpleNamespace(environ=os.environ, uname=lambda: types.SimpleNamespace(machine="arm64"), killpg=None)
        with tempfile.TemporaryDirectory() as d, mock.patch.multiple(
                macos, Mac=PretendedMac, subprocess=nothing, time=clock, os=system, end=lambda _: None, open_the_network=lambda: "opened"), \
                mock.patch.object(macos.signal, "signal"), contextlib.redirect_stdout(io.StringIO()):
            (Path(d) / "apple").touch()
            code = macos.run(types.SimpleNamespace(package="x.pkg", tools=d, out=f"{d}/out", work=f"{d}/work", user="runner", minutes=5, only=None, broken=broken))
            return code, {p["phase"]: p for p in json.loads((Path(d) / "out" / "results.json").read_text())}

    def test_everything_works(self):
        code, seen = self.play()
        self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] != "PASS"}, {})
        self.assertEqual((code, [*seen]), (0, [p[0] for p in macos.PHASES]))
        self.assertIn("CHECKING TUNNEL_SILENT after 0 s, BLOCKED NO_HANDSHAKE", seen["exit_dies"]["text"])

    def test_a_failure_does_not_stop_the_rest(self):
        """Names do not work inside the tunnel. The phases that need them fail, the others go on, and everything is removed at the end."""
        code, seen = self.play("dscacheutil")
        self.assertEqual(code, 1)
        self.assertEqual({n for n, p in seen.items() if p["result"] == "PASS"}, {"install", "baseline", "name_servers", "import_exit", "strict", "without_guard", "network_moves", "recover", "uninstall"})
        self.assertIn("names do not go through the tunnel", seen["connected"]["text"])
        self.assertEqual([*seen], [p[0] for p in macos.PHASES])


class TheWatchdog(unittest.TestCase):
    def watch(self, d, alive):
        opened = []
        t = threading.Thread(target=common.watch, args=(d / "deadline", d / "fired", 1, lambda: opened.append(1) or "opened", alive), daemon=True)
        t.start()
        return t, opened

    def test_it_acts_when_a_phase_takes_too_long(self):
        with tempfile.TemporaryDirectory() as d:
            d, here = Path(d), [True]
            (d / "deadline").write_text(repr(time.time() + 0.6))
            t, opened = self.watch(d, lambda _: here[0])
            time.sleep(0.3)
            self.assertEqual(opened, [])
            common.until("the watchdog", lambda: (d / "fired").exists() and (d / "deadline").read_text() == "inf", 5)
            time.sleep(0.7)
            self.assertEqual(opened, [1], "it acts once for each deadline")
            here[0] = False
            t.join(5)
            self.assertFalse(t.is_alive(), "it stays after the test")
            self.assertEqual(opened, [1], "it acts although the test ended in order")

    def test_it_acts_when_the_test_dies(self):
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            (d / "deadline").write_text(repr(time.time() + 1000))
            t, opened = self.watch(d, lambda _: False)
            t.join(5)
            self.assertEqual(opened, [1])
            self.assertIn("the test died", (d / "fired").read_text())


if __name__ == "__main__":
    unittest.main()
