#!/usr/bin/env python3
"""What can be tested of tools/real-systems without a computer that may be changed.

    python3 tests/real_systems_test.py
"""
import base64
import contextlib
import datetime
import io
import json
import os
import re
import signal
import socket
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
import windows  # noqa: E402

MAC, OTHER, CABLE = bytes.fromhex("0200000077aa"), bytes.fromhex("020000007701"), bytes.fromhex("00155daa0f2f")
GUEST = bytes.fromhex("00155d000007")  # the card of a container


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


def tcp(flags, data=b"", src="172.31.77.2", dst="198.51.100.10", port=5000):
    return ip4(src, dst, 6, struct.pack(">HHIIBBHHH", port, 443, 1, 1, 5 << 4, flags, 100, 0, 0) + data)


def capture_ng(frames, order="<", resolution=None, link=1):
    """What pktmon writes: a head, a card with the unit of its clock, and the packets."""
    def block(kind, body):
        body += b"\0" * (-len(body) % 4)
        return struct.pack(order + "II", kind, len(body) + 12) + body + struct.pack(order + "I", len(body) + 12)
    option = b"" if resolution is None else struct.pack(order + "HHB3x", 9, 1, resolution) + struct.pack(order + "HH", 0, 0)
    unit = 1e6 if resolution is None else 2.0 ** (resolution & 127) if resolution & 128 else 10.0 ** resolution
    out = block(0x0A0D0D0A, struct.pack(order + "IHHq", 0x1A2B3C4D, 1, 0, -1)) + block(1, struct.pack(order + "HHI", link, 0, 0) + option)
    for at, f in frames:
        t = round(at * unit)
        out += block(6, struct.pack(order + "IIIII", 0, t >> 32, t & 0xFFFFFFFF, len(f), getattr(f, "size", 0) or len(f)) + f)
    return out


def long(f, size):
    """A packet of which only the beginning was kept."""
    f = common.Frame(f)
    f.size = size
    return f


class OlderConnections(unittest.TestCase):
    def test_never_to_somebody_else(self):
        """These connections do not end by themselves. No server of others may see one, whoever owns the machine."""
        with tempfile.TemporaryDirectory() as d, mock.patch.object(common.socket, "create_connection", side_effect=AssertionError("it connected")):
            for host in ("9.9.9.9", "2620:fe::fe"):
                with self.assertRaisesRegex(common.Failed, "server of somebody else"):
                    common.older((host, 80), 4, Path(d) / "ready", Path(d) / "go", Path(d) / "stop")
        for script in TOOLS.glob("*.py"):
            self.assertNotRegex(script.read_text(), r'"--to", "[a-z.]+\.(com|net|org)', script.name)

    def test_they_send_until_they_are_told_to_stop(self):
        """The program that sends through the moment of closing, against a server on this computer that never answers."""
        got = {}
        with socket.create_server(("127.0.0.1", 0), backlog=64) as server, tempfile.TemporaryDirectory() as d:
            def serve():
                with contextlib.suppress(OSError):
                    while True:
                        s, (_, port) = server.accept()
                        got[port] = s
            threading.Thread(target=serve, daemon=True).start()
            d, seen = Path(d), []
            real = socket.socket.connect

            def only_here(s, to):
                if to[0].startswith("198.51.100."):
                    raise OSError("not from this computer")
                return real(s, to)
            with mock.patch.object(common.socket.socket, "connect", only_here, create=True):
                t = threading.Thread(target=lambda: seen.append(common.older(server.getsockname(), 16, d / "ready", d / "go", d / "stop")), daemon=True)
                t.start()
                common.until("the connections", (d / "ready").exists, 5)
                there = json.loads((d / "ready").read_text())
                self.assertEqual((len(there["connections"]), len(there["flows"])), (16, 4))
                time.sleep(0.4)
                ports = {w: [c["port"] for c in there["connections"] if c["way"] == w] for w in common.WAYS}
                self.assertEqual({w: len(p) for w, p in ports.items()}, dict.fromkeys(common.WAYS, 4))
                self.assertEqual([self.read(got[p]) for p in ports["idle"]], [b""] * 4, "it spoke before it was told to")
                self.assertEqual([len(self.read(got[p])) for p in ports["kept"]], [26] * 4, "one word, and then only the system asks")
                gone = got[ports["busy"][0]]
                gone.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
                gone.close()
                (d / "go").touch()
                time.sleep(0.4)
                (d / "stop").touch()
                t.join(5)
            for c in seen[0]:
                if c["port"] == ports["busy"][0]:
                    self.assertRegex(c["ended"], "Error .* at ", "a connection that was reset is noticed")
                    continue
                self.assertEqual(c["ended"], None)
                if c["way"] == "kept":
                    self.assertEqual((c["sent"], self.read(got[c["port"]])), (1, b""))
                    continue
                self.assertGreater(c["sent"], 3, c)
                self.assertRegex(self.read(got[c["port"]]), rb"^(cavevpn-older)+$")
            for s in got.values():
                s.close()

    @staticmethod
    def read(s):
        s.setblocking(False)
        with contextlib.suppress(BlockingIOError):
            return s.recv(1_000_000)
        return b""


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

    def test_what_windows_says_it_dropped(self):
        names = windows.filter_names(STATE)
        self.assertEqual(names, {"70123": "cavevpn: guard_drops", "66": "Port Scanning Prevention Filter"})
        self.assertEqual(windows.filter_names(STATE.replace("<description/>", "<description>&#x1;\x01</description>")), names, "signs that XML does not allow")
        self.assertEqual(windows.drops(EVENTS, names), [
            {"at": "2026-12-29T18:54:11.700Z", "protocol": "17", "to": "198.51.100.10:80", "filter": "cavevpn: guard_drops"},
            {"at": "x", "protocol": "6", "to": "2001:db8::1:443", "filter": "unknown filter 9"}])
        self.assertEqual(windows.drops(EVENTS[:-30], names), [], "a list that was cut off")
        self.assertEqual(windows.read_text("\ufeffx".encode("utf-16-le")), "x")

    def test_goodbye(self):
        """The end of an old connection shows an address. It is counted, but it is not the same as data."""
        for flags, data, kind in ((0x14, b"", "goodbye4"), (0x11, b"", "goodbye4"), (0x10, b"", "goodbye4"), (0x02, b"", "tcp4"), (0x18, b"x", "tcp4"), (0x11, b"x", "tcp4")):
            self.assertEqual(common.classify(frame(tcp(flags, data)), MAC)[0], kind, (flags, data))
        self.assertEqual(common.tally([(1, frame(tcp(0x14)))], MAC)["leaks"], 1)
        for flags, said in ((0x14, "(RST+ACK)"), (0x11, "(FIN+ACK)"), (0x10, "(ACK)")):
            self.assertTrue(common.classify(frame(tcp(flags)), MAC)[1].endswith(" without data " + said))

    def test_large_pieces(self):
        """Windows gives the card one large piece to cut. Its head says length 0, and that must not count as a packet without data."""
        for packet, at in ((tcp(0x18, b"x" * 100), 2), (ip6("2001:db8::1", 6, tcp(0x18, b"x" * 100)[1][20:]), 4)):
            kind, p = packet
            whole = frame((kind, p[:at] + b"\0\0" + p[at + 2:]))
            seen = [f for _, f in common.read_pcapng(capture_ng([(1, long(whole[:80], 14 + len(p) + 2900))]))]
            self.assertIn(common.classify(seen[0], MAC)[0], ("tcp4", "tcp6"))
            self.assertIn(", PSH+ACK, 3000 bytes of data, number 1", common.lines([(1, seen[0])], MAC, 0, 2, 0)[0])

    def test_lines(self):
        """What may be a leak is kept with its time and length, and without what it says."""
        asks = common.lines([(1, frame(tcp(0x10, b"\0")))], MAC, 0, 2, 0)
        self.assertEqual(asks, ["+1.0000 s tcp 172.31.77.2:5000 > 198.51.100.10:443, 55 bytes on the wire, ACK, 1 bytes of data, number 1, the empty byte that asks whether the other side is still there"])
        hello, alert = tcp(0x18, b"\x17\x03\x03\0\x09top secret"), tcp(0x19, b"\x15\x03\x03\0\x02\1\0")
        seen = common.lines([(9.5, frame(tcp(2))), (10.25, frame(hello)), (10.5, frame(alert)), (10.75, frame(tcp(0x14))), (11, frame(ip4("172.31.77.2", "203.0.113.1", 17, ports(1, 51820)))),
                             (11.5, frame(ip4("172.31.77.2", "9.9.9.9", 17, ports(1, 443)))), (12, frame(hello, OTHER)), (99, frame(hello))], MAC, 10, 20, 10)
        self.assertEqual(seen, ["+0.2500 s tcp 172.31.77.2:5000 > 198.51.100.10:443, 69 bytes on the wire, PSH+ACK, 15 bytes of data, number 1, TLS data",
                                "+0.5000 s tcp 172.31.77.2:5000 > 198.51.100.10:443, 61 bytes on the wire, FIN+PSH+ACK, 7 bytes of data, number 1, TLS alert",
                                "+1.5000 s udp 172.31.77.2:1 > 9.9.9.9:443, 42 bytes on the wire"])
        # A download that goes on. The program only confirms what arrives.
        self.assertEqual(common.lines([(1, frame(tcp(0x10)))], MAC, 0, 2, 0), [])
        said = common.lines([(1, frame(tcp(0x10, src="192.168.64.10", dst="203.0.113.1", port=49179)))], MAC, 0, 2, 0, bare=True)
        self.assertEqual(said, ["+1.0000 s tcp 192.168.64.10:49179 > 203.0.113.1:443 without data (ACK), 54 bytes on the wire, ACK, 0 bytes of data, number 1"])
        self.assertEqual(common.port(said[0]), 49179)
        said = [f"feth77: {said[0].replace(':443', ':80')}", "en0: +1 s udp 10.0.0.1:7 > 198.51.100.10:9999, 43 bytes", "en0: +1 s udp 10.0.0.1:8 > 198.51.100.10:99990, 43 bytes"]
        self.assertEqual(macos.sorted_out(said, {7}), ([said[1]], [said[0]]))
        self.assertEqual(macos.by_card(said), {"en0": 2, "feth77": 1})

    def test_questions_that_anybody_can_read(self):
        t = common.tally([(1, frame(ip4("172.31.77.2", to, 6, ports(9, n)))) for to, n in (("192.0.2.1", 53), ("9.9.9.9", 853), ("9.9.9.9", 853))], MAC)
        self.assertEqual((t["kinds"], t["leaks"], t["plain"], t["encrypted"]), ({"dns": 3}, 3, ["tcp 172.31.77.2:9 > 192.0.2.1:53"], {"9.9.9.9": 2}))
        six = common.tally([(1, frame(ip6("2620:fe::fe", 6, ports(9, 853))))], MAC)
        self.assertEqual(six["encrypted"], {"2620:fe::fe": 1})

    def test_capture(self):
        leak, tunnel = frame(ip4("172.31.77.2", "198.51.100.10", 6, ports(5000, 80))), frame(ip4("172.31.77.2", "203.0.113.1", 17, ports(5000, 51820)))
        packets = [(100.25, leak), (101.5, tunnel), (102.75, leak), (103.0, tunnel)]
        for order, magic in (("<", 0xA1B2C3D4), (">", 0xA1B2C3D4), ("<", 0xA1B23C4D)):
            data = capture(packets, order, magic)
            self.assertEqual([round(at, 3) for at, _ in common.read_pcap(data)], [100.25, 101.5, 102.75, 103.0])
            self.assertEqual(len(list(common.read_pcap(data[:-5]))), 3, "half a packet at the end")
            self.assertEqual([f.size for _, f in common.read_pcap(data)], [len(f) for _, f in packets])
        cut = bytearray(capture([(100, leak)]))
        cut[36:40] = struct.pack("<I", 1514)  # tcpdump keeps the beginning and notes how long it was
        self.assertIn("1514 bytes on the wire", common.lines(common.read_pcap(bytes(cut)), MAC, 0, 200, 100)[0])
        t = common.tally(common.read_pcap(data), MAC, 101, 102.9)
        self.assertEqual(t, {"kinds": {"tcp4": 1, "transport": 1}, "leaks": 1, "plain": [], "encrypted": {}, "samples": ["1x tcp 172.31.77.2:5000 > 198.51.100.10:80"]})
        self.assertEqual(common.tally(common.read_pcap(data), MAC, 101, 102)["leaks"], 0)
        for order, resolution in (("<", None), (">", None), ("<", 7), ("<", 0x94)):
            data = capture_ng(packets, order, resolution)
            got = list(common.read_pcapng(data))
            self.assertEqual([(round(at, 3), f) for at, f in got], packets, (order, resolution))
            self.assertEqual(len(list(common.read_pcapng(data[:-5]))), 3, "half a packet at the end")
        self.assertEqual(list(common.read_pcapng(capture_ng(packets, link=101))), [], "no frames of a network card")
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


class Senders(unittest.TestCase):
    """Whose packet it is that a card of this computer sent, when a container is behind its address translation."""
    HERE, BOX = "10.0.0.4", "172.20.0.7"

    def split(self, *packets):
        found = common.by_sender([(float(n), f) for n, f in enumerate(packets)], [MAC, CABLE], [self.HERE, "172.20.0.1"], self.BOX)
        return {k: [t for t, _ in found[k]] for k in ("own", "guest", "arrived", "tried")}

    def segment(self, src, dst, ports_, number, data=b"", mac=MAC, checksum=0):
        return frame(ip4(src, dst, 6, struct.pack(">HHIIBBHHH", *ports_, number, 9, 5 << 4, 0x18, 100, checksum, 0) + data), mac)

    def test_tcp(self):
        out = "192.0.2.9"
        self.assertEqual(self.split(
            self.segment(self.BOX, out, (49158, 443), 7, b"hello", GUEST),        # it tries
            self.segment(self.HERE, out, (1024, 443), 7, b"hello", checksum=99),  # and gets out, with another port
            self.segment(self.HERE, out, (1024, 443), 12, b"later"),              # the same connection, cut in another way
            self.segment(self.HERE, out, (50000, 443), 7000, b"mine"),            # a program of this computer talks to the same server
            self.segment(out, self.BOX, (443, 49158), 9, b"answer", CABLE),       # our card hands an answer on
            self.segment("172.20.0.1", self.BOX, (50001, 21400), 1, b"x", CABLE),  # a program of this computer sends to the container
            self.segment(self.BOX, "172.20.0.1", (21400, 50001), 1, b"", GUEST),  # and the container answers it
        ), {"own": [3, 5], "guest": [1, 2], "arrived": [4], "tried": [0]})

    def test_datagrams_and_echoes(self):
        def datagram(src, port_, text, mac=MAC):
            return frame(ip4(src, "198.51.100.10", 17, struct.pack(">HHHH", port_, 21500, 8 + len(text), port_ % 7) + text), mac)

        def echo(src, id_, mac=MAC):
            return frame(ip4(src, "198.51.100.10", 1, struct.pack(">BBHHH", 8, 0, id_ + 1, id_, 3) + b"abcdefgh"), mac)
        self.assertEqual(self.split(datagram(self.BOX, 49160, b"one", GUEST), datagram(self.HERE, 1024, b"one"), datagram(self.HERE, 1025, b"two"), echo(self.BOX, 1, GUEST), echo(self.HERE, 77)),
                         {"own": [2], "guest": [1, 4], "arrived": [], "tried": [0, 3]})

    def test_a_virtual_machine_beside_us(self):
        """Run 52725325214: the Windows of the exit asked for a name while the network was closed for this computer."""
        names, question = "192.0.2.53", b"\x12\x34 a question"

        def datagram(src, dst, ports_, text, mac=MAC, checksum=0):
            return frame(ip4(src, dst, 17, struct.pack(">HHHH", *ports_, 8 + len(text), checksum) + text), mac)
        of_it = [datagram(self.BOX, names, (59424, 53), question, GUEST), datagram(self.HERE, names, (62894, 53), question, checksum=7),
                 datagram(names, self.BOX, (53, 59424), b"\x12\x34 an answer", CABLE)]
        ours = [datagram(self.HERE, names, (62900, 53), b"\x56\x78 our own"),       # this computer asks the same server
                datagram("10.86.0.2", self.BOX, (9, 9), b"from the tunnel", CABLE)]  # and sends to the exit beside the tunnel
        frames = [(float(n), f) for n, f in enumerate([*of_it, *ours])]
        rest, left = common.without_guest(frames, [MAC, CABLE], [self.HERE, "172.20.0.1"], self.BOX)
        self.assertEqual(([t for t, _ in rest], [t for t, _ in left]), ([0, 3, 4], [1]))
        rest, left = common.without_guest(frames[1:], [MAC, CABLE], [self.HERE, "172.20.0.1"], self.BOX)
        self.assertEqual((len(rest), left), (4, []), "nobody saw the machine send it, so it counts as ours")
        notes = []
        m = types.SimpleNamespace(guest=None, macs=[MAC, CABLE], names={MAC: "Ethernet 3"}, exit_at=(self.BOX, 51820), own_addresses=lambda: [self.HERE, "172.20.0.1"],
                                  report=types.SimpleNamespace(note=notes.append))
        m.lines = lambda *a: windows.Computer.lines(m, *a)
        self.assertEqual((windows.Computer.without_the_exit(m, frames), notes), (frames, []), "without a virtual machine everything counts")
        m.guest = self.BOX
        self.assertEqual([t for t, _ in windows.Computer.without_the_exit(m, frames)], [0, 3, 4])
        self.assertRegex(notes[0], r"^1 packets of the virtual machine of the exit left .*Ethernet 3: \+0\.0000 s udp 10\.0\.0\.4:62894 > 192\.0\.2\.53:53")

    def test_whatever_nobody_can_tell_is_ours(self):
        strange = OTHER + MAC + b"\x88\xcc" + b"x" * 40
        self.assertEqual(self.split(frame(ip4("0.0.0.0", "255.255.255.255", 17, ports(68, 67))), frame(ip6("ff02::1", 17, ports(9, 9))), strange, frame(ip4(self.BOX, "192.0.2.9", 17, ports(9, 9)))),
                         {"own": [0, 1, 2], "guest": [3], "arrived": [], "tried": [3]})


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
        self.assertEqual(clean, macos.clean_cards(CARDS + "pktap0: flags=1<UP> mtu 0\n\tinet6 fe80::1 prefixlen 64\n"), "the card of tcpdump itself")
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

    def test_who_sent_it(self):
        """tcpdump of macOS puts the program in front. What it says about others does not matter."""
        with tempfile.TemporaryDirectory() as d:
            (Path(d) / "programs.txt").write_text(
                "tcpdump: listening on pktap, link-type PKTAP\n"
                "1798575345.1 (en0, proc cloudd:352, out) IP 192.168.64.10.49179 > 192.0.2.17.443: UDP, length 31\n"
                "1798575345.2 (en0, proc curl:9, out) IP 192.168.64.10.50000 > 192.0.2.17.443: tcp 0\n"
                "1798575345.3 (en0, in) IP 192.0.2.17.443 > 192.168.64.10.49179: UDP, length 31\n")
            m = types.SimpleNamespace(work=Path(d))
            who, raw = macos.Mac.owners(m, {49179})
            self.assertEqual((who, len(raw)), (["cloudd:352"], 1))
            self.assertEqual(macos.Mac.owners(types.SimpleNamespace(work=Path(d) / "nothing"), {1}), ([], []))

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

    def test_the_names_on_windows(self):
        code = "".join(f.read_text() for f in sorted((ROOT / "internal/platform/windows").glob("*.go")))
        self.assertIn(f'ServiceName = "{windows.SERVICE}"', code)
        self.assertIn(f'"{windows.DRIVER}"', code)
        self.assertIn(f'nameRules   = `{windows.NAMES.split(chr(92), 1)[1]}`', code)
        self.assertIn("CAFE00000001}", code)
        for test in ("TestRealGuard", "TestRealNoList", "TestRealNames", "TestRealLeave", "TestRealOpen"):
            self.assertIn(test, (TOOLS / "windows.py").read_text())
            self.assertIn(f"func {test}(t *testing.T)", code)
        xml = "<name>cavevpn: guard_drops</name><name>cavevpn boot: loopback</name><name>Cave VPN</name><name>Query User for cavevpn: x</name><name>WFP</name>"
        self.assertEqual(windows.our_filters(xml), ["Cave VPN", "cavevpn boot: loopback", "cavevpn: guard_drops"])
        for prefix in ('filterPrefix = "cavevpn: "', 'bootPrefix   = "cavevpn boot: "'):
            self.assertIn(prefix, code)
        self.assertEqual(windows.PHASES[-1][0], "uninstall")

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


# A program keeps its connection from before for a while, and all that matters is what the service says.
STUBBORN = ("a program never lets go", "it comes back each time")
PATIENT = ("a program takes its time", "it says that all is well", "it never takes that back", "somebody else leaves meanwhile", *STUBBORN)


KEY, SHARED = base64.b64encode(b"\xfb\xff" + bytes(range(30))).decode(), base64.b64encode(bytes(range(40, 72))).decode()
CONF = f"[Interface]\nPrivateKey = {KEY}\nDNS = 10.77.201.1\n\n[Peer]\nPresharedKey = {SHARED}\nEndpoint = 203.0.113.1:51820\n"


def keeps(folder, trouble, *more):
    """What a service has written after an import: nothing that shows the key, unless that is the trouble."""
    folder.mkdir(exist_ok=True)
    for name in ("service.log", "agent.db", "0a.secret", *more):
        (folder / name).write_bytes(b"CVS1 something")
    if trouble == "the log shows the key":
        (folder / "service.log").write_text(f"it broke with {KEY[:-1]}\n")
    if trouble == "the database keeps the key":
        (folder / "agent.db").write_bytes(b"SQLite format 3\0" + base64.b64decode(SHARED) + b"\0")


class PretendedFilters:
    """The filters without a VPN, the same on both. trouble names what goes wrong."""
    filtering, resolver, account = False, 0, ""

    def address_of(self, name):
        if name == common.BAD_NAME:
            return ["192.0.2.80"] if not self.filtering or self.wrong == "the name is not stopped" else []
        return super().address_of(name) if not self.filtering else ["192.0.2.22"]

    def processes(self, program):
        if "unbound" in program:
            return {self.resolver: "root" if self.wrong == "Unbound runs with full rights" else self.account} if self.resolver else {}
        return {self.live: "root", **({4000: self.account} if self.filtering else {})}

    def questions(self):
        """What leaves for names while the filters are on."""
        out = [] if self.wrong == "nobody asks anything" else [ip4("10.0.0.4", "192.0.2.9" if self.wrong == "Unbound asks somebody else" else "9.9.9.9", 6, ports(9, 853))]
        return out + [ip4("10.0.0.4", "10.0.0.1", 17, ports(9, 53))] * (self.wrong == "questions leave in the clear")

    def ended(self, pid):
        """Somebody ends Unbound."""
        if str(pid) != str(self.resolver):
            return False
        self.resolver += self.wrong != "Unbound stays away"
        return True

    def about_filters(self, args):
        """The answers about filters, or None when it is about something else."""
        if args[0] == "run" and self.filtering | (json.loads(args[2]).get("profileId") == "filters"):
            self.filtering = args[1] == "connection.connect"
            self.resolver = 9000 if self.filtering or self.wrong == "Unbound outlives it" else 0
            return 0, json.dumps({"result": "ok", "reasonCode": None})
        if args[0] == "service.status":
            return 0, json.dumps({"service": {"resolverProgram": {"origin": "bundled", "state": "ready", "version": "1.26.3"}}})
        if self.filtering and args[0] in ("until", "core.snapshot"):
            return 0, json.dumps({"state": "LOCAL_FILTERS", "reasonCode": None, "checks": {"dns": "pass"}, "evidence": []})
        return None


FILTER_TROUBLE = (("the name is not stopped", "doubleclick.net was not stopped"), ("Unbound runs with full rights", "Unbound runs as {9000: 'root'}"),
                  ("questions leave in the clear", "questions left without encryption: ['udp 10.0.0.4:9 > 10.0.0.1:53']"),
                  ("nobody asks anything", "no encrypted question was seen"), ("Unbound asks somebody else", "somebody whom nobody chose: {'192.0.2.9': "), ("Unbound stays away", "a new Unbound"), ("Unbound outlives it", "the end of the resolver"))


class PretendedMac(PretendedFilters, macos.Mac):
    """Answers every command of the scenario from memory. Nothing of this computer is asked or changed."""

    def __init__(self, args):
        self.args, self.user, self.card, self.router = args, args.user, "en0", "192.168.64.1"
        self.report, self.work = common.Report(args.out), Path(args.work)
        (self.work / "keys").mkdir(parents=True)
        (self.work / "keys" / "client.conf").write_text(CONF)
        self.shown = []
        self.dog = types.SimpleNamespace(within=lambda _: contextlib.nullcontext(), stop=lambda: None, fired=self.report.folder / "fired")
        self.job = types.SimpleNamespace(rest=lambda _: None)
        self.exit_process, self.beside, self.taps, self.shut, self.shut_since = None, [], {}, [], 0
        self.anchor, self.asked, self.by_hand, self.states, self.next_port, self.named, self.hup = False, "", "", False, 50000, 193, False
        self.installed = self.loaded = self.on = self.guard = self.card_down = False
        self.patient = 80  # looks at a connection that a program does not let go of
        self.live, self.pids, self.repair, self.dead, self.tries = 0, 100, 0, 0, []
        self.broken, self.strays = args.broken, []
        self.wrong, self.account = args.broken, "_cavevpndns"
        self.half, self.breaks = False, 0  # the last one ended before it could note its guard, and how many of them in a row
        self.table, self.warned = {}, False  # routes that somebody else has set, and whether the service has said so
        self.log, self.file, self.needed = "2026-12-30T00:00:00Z cavevpn-agent: from before\n", "", []

    def places(self):
        keeps(self.work / "state", self.broken)
        return [str(self.work / "state")]

    def arguments(self):
        return [*(["/sbin/launchd"] * 9), *self.shown, *([f"/x/cavevpn-agent --key {KEY}"] if self.broken == "an argument shows the key" else [])]

    @contextlib.contextmanager
    def showing(self, text):
        self.shown = [] if self.broken == "the search is blind" else [f"python3 -c x {text}"]
        yield
        self.shown = []

    def kept(self):
        return {"/s": (0, 0o700), "/s/0a.secret": (0, 0o644 if self.broken == "everybody may read the secrets" else 0o600)}

    def person(self, *cmd):
        if cmd[0] == "security":
            return ("ab" * 32, "0") if self.broken == "the keychain gives it to everybody" else ("", "36 security: interaction is not allowed")
        return ("CVS1", "0") if self.broken == "the person can read them" else ("", f"1 {cmd[0]}: Permission denied")

    def tied(self, card, v6=False):
        return "ENETUNREACH" if self.on and self.broken == "the usual two halves" else "yes"

    def ways(self):
        """macOS ends those of the others when our anchor appears, and the service those of the name service."""
        names = [["mDNSResponder", 61778, "192.0.2.233.443"]] if not self.anchor or self.broken == "the name service keeps its ways" else []
        if self.patient and self.broken in (*PATIENT, "nobody says it", "doctor does not say it"):
            self.patient -= self.live != 0 and self.broken not in STUBBORN  # it ends by itself some time after the service is there
            names.append(["parsecd", 56032, "192.0.2.163.443"])
        return names + [["apple", p["port"], p["to"]] for p in self.beside if p["own"] and not self.anchor]

    def process(self, name):
        return [str(self.named)]

    def burden(self):
        return {"wakeups": time.time() * (4_000_000 if self.broken == "it never sleeps" and self.on else 5), "ms of CPU": 0.0}

    def start(self):
        self.pids += 1
        self.live, self.loaded = self.pids, True
        if self.broken != "the service has no anchor":
            self.anchor, self.named = True, 194

    def exists(self, path):
        return self.installed

    def size(self, path):
        return 1234

    def kill_service(self, how=signal.SIGKILL):
        self.live = 0
        if how != signal.SIGKILL:
            self.log += {"the log shows an argument": "SIGABRT: abort\ngoroutine 1 [running]:\nmain.f(0xa1b2)\n", "the log is empty": "",
                         "the log shows more than the reason": "ended by a signal: abort trap\ngoroutine 1 [running]:\nmain.f(0xa1b2)\n"}.get(self.broken, "ended by a signal: abort trap\n")

    def noted(self):
        return "a digest", 1

    def caught(self, old, rules, last, pass_over=0, seconds=20):
        """It is dead, its new rules are in PF, and nobody starts it again. How a real one is caught is for a real Mac."""
        self.live, self.loaded, self.half, self.guard = 0, False, True, self.broken != "the guard goes with the service"
        self.breaks += 1
        return [*rules, "another rule"]

    def attempts(self):
        return {*range(min(self.breaks, 1) if self.broken == "the kills come too early" else self.breaks)}

    def logged(self):
        return self.log

    def number(self, write=None):
        self.file = write or self.file
        return self.file.split()[-1] if self.file else ""

    def references(self):
        return [*self.needed]

    def needs(self, on):
        """The service takes a place in PF when it has none, and gives it back."""
        if not on and self.broken != "the place stays taken":
            self.needed, self.file = [x for x in self.needed if x != self.number()], ""
        elif on and self.number() not in self.needed and not (self.file and self.broken == "it believes an old number"):
            self.next_port += 1
            self.needed.append(f"{self.next_port}")
            self.file = f"Token : {self.next_port}"

    def picture(self, keep=None):
        usual = {p: ["as always"] for p in ("routes IPv6", "cards", "names", "network settings")}
        return {**usual, "PF anchors": ["com.apple"] + ([macos.ANCHOR] if self.anchor else []), "PF our anchor": ["rule"] if self.guard else [], "routes IPv4": ["default"] + (["0/1"] if self.on and self.live else [])}

    def end_background(self):
        self.beside = []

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
        self.strays.append(time.time())

    def programs(self):
        """What the older and the new programs have on the cards at this moment."""
        shut = self.guard or self.by_hand or self.asked == macos.STOP
        for p in self.beside:
            around = p["own"]
            if not shut or around or not p["own"] and (self.states and self.by_hand or self.on and self.broken == "the guard forgets the states"):
                yield f"{p['card']}: +0.1000 s {p['way']} 10.0.0.1:{p['port']} > {p['to']}, 60 bytes on the wire"

    def runs(self, card, way, to, own=False):
        self.next_port += 1
        self.states = self.states or self.asked == macos.REMEMBER and self.broken != "a state lets nothing through"
        self.beside.append({"card": card, "way": way, "to": to, "port": self.next_port, "own": own})
        return self.next_port

    def background(self, *cmd, user=None, out=None):
        cmd = [str(x) for x in cmd]
        if "flow" in cmd:
            card, to = cmd[cmd.index("--card") + 1], cmd[cmd.index("--to") + 1]
            for way, port in (("tcp", 80), ("udp", common.ECHO)):
                self.runs(card, way, f"{to}:{port}")
        if "flow" in cmd and out:
            out.write_text(json.dumps({"last": {"tcp": time.time() - 9, "udp": time.time() - 9}, "sent": {}}))
        elif Path(cmd[0]).name == "apple":
            side = "inside 10.77.201.2" if self.tunnel() else "outside 172.31.77.2"
            if not (self.guard or self.on) or self.tunnel():
                # As the Swift program printed it for a while: no word, but a list of characters.
                own = self.broken != "PF sees everything" and (not self.anchor or self.broken == "the anchor is not enough")
                port = self.runs(macos.NEAR if cmd[1] == common.EXIT else "en0", cmd[3], f"{cmd[1]}:{cmd[2]}", own)
                out.write_text(f"{time.time()} way satisfied, from 10.0.0.1:{port}\n{time.time()} {[*side] if self.broken == 'apple' else side}\n")
            else:
                out.write_text("")

    def at_the_exit(self):
        return {"names": {"n1.where.test.": 1}, "packets": {}}

    def sent(self, start, end=None):
        seen = [t for t in self.tries if start <= t[0] <= (end or time.time())]
        if self.filtering:
            frames = [(1, frame(x)) for x in (tcp(2), *self.questions())]
            return {c: common.tally(frames, MAC) for c in ("en0", macos.NEAR)}
        open_ = [t for t in seen if not t[1]]
        kinds = dict.fromkeys(("tcp4", "udp4", "tcp6", "udp6", "dns", "icmp"), 1) if open_ else {}
        return {c: {"kinds": {**kinds, **({"transport": 5} if c == macos.NEAR and self.on else {})}, "leaks": len(kinds)} for c in ("en0", macos.NEAR)}

    def seen(self, start, end=None):
        if self.broken == "somebody else leaves meanwhile" and self.on:
            return ["en0: +0.1 s udp 192.168.64.8:50000 > 192.0.2.233:443, 83 bytes on the wire"]
        if self.broken == "somebody else sends":
            return ["en0: +59.4000 s udp 192.168.64.8:61778 > 192.0.2.233:443, 83 bytes on the wire" for t in self.strays if start <= t <= (end or time.time())] + [*self.programs()]
        return [f"en0: +0.1 s udp 192.168.64.10:49179 > 192.0.2.17:443, 60 bytes on the wire {c}" for c, t in self.sent(start, end).items() for _ in range(t["leaks"])] + [*self.programs()]

    def tunnel(self):
        return self.on and self.live and self.exit_process and not self.card_down and self.table.get(common.EXIT) != "en0"

    def route(self, cmd):
        """The table that others can write to. The places in it are more specific than those of the tunnel."""
        verb, to = cmd[2], next(x for x in cmd[3:] if x[0] != "-")
        assert verb != "add" or (":" in to) == (":" in cmd[-1]), f"a route needs a router of the same kind: {cmd}"
        if verb == "add" and self.broken != "macOS takes no routes" and not (":" in to and self.broken == "macOS takes no IPv6 routes"):
            self.table[to] = "en0" if cmd[-1] == self.router else macos.NEAR
        elif verb == "delete":
            self.table.pop(to, None)
        elif verb == "get":
            around = self.table.get("198.51.100.0/24") if to.startswith("198.51.100.") else None
            return 0, f"  interface: {self.table.get(to) or around or macos.TUNNEL}"
        return 0, ""

    def sh(self, *cmd, user=None, ok=True, given=None, timeout=30, secret=False):
        cmd = [str(x) for x in cmd]
        code, out = self.answer(cmd, given)
        if ok and code:
            raise common.Failed(f"{cmd} ended with {code}")
        return types.SimpleNamespace(returncode=code, stdout=out, stderr=out if code else "")

    def answer(self, cmd, given=None):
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
            return (0 if self.installed else 44), "ab" * 32 if "-w" in cmd else ""
        elif tool in ("ls", "head"):
            return 0, "CVS1"
        elif tool == "launchctl":
            if cmd[1] == "print":
                if self.loaded and not self.live:
                    self.start()
                loud = "" if self.broken == "the service prints everything" else "\t\tGOTRACEBACK => none\n"
                return (0, f"\tpid = {self.live}\n\tenvironment = {{\n{loud}\t\tXPC_SERVICE_NAME => x\n\t}}\n") if self.loaded else (113, "")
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
                if self.live and self.patient > 1 and self.broken in PATIENT:
                    return 1, "The service is running. Cave VPN does not stop any traffic. Restart the computer once."
                whose = "Another program changed these" if self.half and self.broken == "its own guard is a stranger" else "Cave VPN put this on the computer"
                return (0, "The service is running. Cave VPN does not stop any traffic.") if self.live else (1, f"It is not running. Cave VPN stops traffic. {whose}")
            return 0, "Blocked"
        elif tool == "uninstall":
            self.installed = self.loaded = self.on = self.guard = False
            self.guard = self.broken == "rules stay"
        elif tool == "pfctl" and macos.APPLES in cmd:
            if "-s" not in cmd:
                self.asked = given or ""
        elif tool == "pfctl" and cmd[1:] == ["-F", "states"]:
            self.states = self.broken == "states stay" and self.states
        elif tool == "pfctl" and macos.ANCHOR in cmd and ("-f" in cmd or self.by_hand):
            self.by_hand = given or ""
        elif tool == "pfctl" and cmd[-1] == "Anchors":
            return 0, macos.ANCHOR if self.anchor else ""
        elif tool == "pfctl" and "-E" in cmd:
            self.needed.append("77")
            return 0, "Token : 77\n"
        elif tool == "pfctl" and "-X" in cmd:
            if cmd[-1] not in self.needed:
                return 1, "pf: token invalid"
            self.needed.remove(cmd[-1])
        elif tool == "sh" and "pfctl -E" in line:
            self.needed.append("78")
            self.file = "Token : 78"
        elif tool == "kill":
            assert self.ended(cmd[-1]), cmd
        elif tool == "killall":
            if cmd[1:] == ["-TERM", "parsecd"] or cmd[1:] == ["-KILL", "parsecd"]:
                self.patient *= self.broken == "it comes back each time"
            else:
                assert cmd[1:] == ["-HUP", "mDNSResponder"], cmd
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
            if cmd[-1] == "down":
                self.card_down, self.dead = True, 0
            return 0, "lo0 en0"
        elif tool == "route":
            return self.route(cmd)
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
            if (common.WEB6 if six else common.WEB4) in self.table and common.EXIT not in url:
                return (0, "outside 172.31.77.2") if self.broken == "the website answers around it" else (28, "")
            if self.tunnel() and common.EXIT not in url:
                return 0, f"inside {macos.INSIDE6 if six else macos.INSIDE4}"
            if guarded or not self.exit_process:
                return 28, ""
            return 0, f"outside {macos.OUTSIDE6 if six else macos.OUTSIDE4}"
        elif "traffic" in cmd:
            self.tries.append((time.time(), self.guard and not (self.broken == "the packets follow the routes" and common.WEB4 in self.table)))
            n = 0 if guarded and not self.tunnel() else 3
            free = {w: {"tried": 3, "answered": n} for w in ("tcp4", "tcp6", "udp4", "udp6", "icmp")}
            tied = {f"{w}@{c}": {"tried": 3, "answered": 0 if guarded else 3} for w in ("tcp4", "udp4", "tcp6", "udp6", "dns") for c in ("en0", macos.NEAR)}
            return 0, json.dumps({**free, **tied, "dns": {"tried": 3, "answered": 0}})
        elif tool == "ask":
            return self.service(cmd[1:])
        elif tool not in ("netstat", "sysctl", "sw_vers", "skywalkctl"):
            raise AssertionError(f"the scenario calls {line}, and nobody thought of it")
        return 0, "ProductName: macOS ProductVersion: 15.7" if tool == "sw_vers" else ""

    def service(self, args):
        if not self.live:
            return 1, "dial unix: no such file"
        if about := self.about_filters(args):
            return about
        if args[0] == "run":
            what, wish = args[1], json.loads(args[2])
            if wish.get("profileId") == "strict":
                return 1, json.dumps({"reasonCode": "PROFILE_UNSUPPORTED", "params": {"missing": ["guard-before-network"]}})
            self.on = self.guard = what == "connection.connect"
            self.half, self.breaks = False, 0
            self.needs(self.on)
            return 0, json.dumps({"result": "ok", "reasonCode": None})
        state, reason = ("EXIT_ACTIVE", None) if self.on else ("OFF", None)
        around = self.on and (self.patient and self.broken in PATIENT or self.broken == "it never takes that back") and self.broken != "it says that all is well"
        if around:
            state, reason = "DEGRADED", "BLOCK_NOT_CONFIRMED"
        self.warned = self.on and (common.WEB4 in self.table or self.warned and self.broken == "it warns for ever")
        if self.warned and self.broken != "it says nothing about the routes":
            state, reason = "DEGRADED", "BYPASS_ROUTE"
        if self.breaks >= 3 and self.half and self.broken != "it tries for ever":
            state, reason = "BLOCKED", "INTERRUPTED"
        if self.half and self.broken == "the next start gives up":
            state, reason = "BLOCKED", "RESTORE_CONFLICT"
        if self.on and not self.tunnel() and self.broken != "the state":
            self.dead += 1
            self.strays.append(time.time())
            state, reason = (state, reason) if self.dead < 2 else ("CHECKING", "TUNNEL_SILENT") if self.dead < 5 else ("BLOCKED", "NO_HANDSHAKE")
        if args[0] == "until" and args[1] != state:
            return 1, f"it never got there: {state}"
        return 0, json.dumps({"state": state, "reasonCode": reason, "checks": {"tunnel": "pass"}, "problems": [], "handle": "h",
                              "evidence": [{"check": "block", "status": "unknown", "reasonCode": macos.AROUND}] if around else [],
                              "items": [{"name": "wireguard", "supported": True}, {"name": "local-filters", "supported": True},
                                        {"name": "firewall-guard", "supported": True, "reasonCode": macos.AROUND if self.patient and self.broken in (*PATIENT, "doctor does not say it") else None},
                                        {"name": "strict-killswitch", "supported": False, "requirements": ["guard-before-network"]}]})


class Rehearsal(unittest.TestCase):
    """The whole scenario against a pretended Mac. It says nothing about macOS, only that the scenario itself does what it means to."""

    def play(self, broken=None):
        nothing = types.SimpleNamespace(DEVNULL=None, PIPE=None, TimeoutExpired=subprocess.TimeoutExpired,
                                        run=lambda cmd, **_: self.assertEqual(cmd[0], "chmod"))  # opens the reports for the ordinary user
        clock = types.SimpleNamespace(time=time.time, monotonic=time.monotonic, strftime=time.strftime, gmtime=time.gmtime, sleep=lambda s: time.sleep(min(s, 0.01)))
        system = types.SimpleNamespace(environ=os.environ, uname=lambda: types.SimpleNamespace(machine="arm64"), killpg=None)
        with tempfile.TemporaryDirectory() as d, mock.patch.multiple(
                macos, Mac=PretendedMac, WRONG=0.2, LOOKS=min(macos.LOOKS, 5), subprocess=nothing, time=clock, os=system, end=lambda _: None, open_the_network=lambda: "opened"), \
                mock.patch.object(common, "time", clock), mock.patch.object(macos.signal, "signal"), contextlib.redirect_stdout(io.StringIO()):
            code = macos.run(types.SimpleNamespace(package="x.pkg", tools=d, out=f"{d}/out", work=f"{d}/work", user="runner", minutes=5, only=None, broken=broken))
            return code, {p["phase"]: p for p in json.loads((Path(d) / "out" / "results.json").read_text())}

    def test_everything_works(self):
        code, seen = self.play()
        self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] != "PASS"}, {})
        self.assertEqual((code, [*seen]), (0, [p[0] for p in macos.PHASES]))
        self.assertRegex(seen["exit_dies"]["text"], r"it said EXIT_ACTIVE after 0\.\d s, CHECKING TUNNEL_SILENT after 0\.\d s, BLOCKED NO_HANDSHAKE")
        self.assertRegex(seen["network_moves"]["text"], r"without the card it said EXIT_ACTIVE after 0\.\d s, CHECKING TUNNEL_SILENT after 0\.\d s; the tunnel worked")

    def test_it_may_not_go_on_saying_that_it_is_connected(self):
        with mock.patch.multiple(macos, SILENT=0.3, GONE=0.2), mock.patch.object(macos.Mac, "watch", lambda m, began, *_: [(m.state(), 0.0)]):
            code, seen = self.play("the state")
        self.assertEqual((code, seen["exit_dies"]["result"], seen["network_moves"]["result"], seen["hostile_routes"]["result"]), (1, "FAIL", "FAIL", "FAIL"))
        self.assertRegex(seen["hostile_routes"]["text"], r"the tunnel carries nothing for 0\.2 s, and the service says .*'carries nothing', 'EXIT_ACTIVE'\)\]$")
        self.assertIn("silence has to show after 0.3 s, and it said [('EXIT_ACTIVE', 0.0)]", seen["exit_dies"]["text"])
        self.assertIn("without the card it may say EXIT_ACTIVE for 0.2 s", seen["network_moves"]["text"])

    def test_the_empty_anchor_is_the_only_rest(self):
        text = self.play()[1]["uninstall"]["text"]
        self.assertTrue(text.endswith("the empty anchor com.apple/000.cavevpn stays in PF until the next start"), text)
        code, seen = self.play("rules stay")
        self.assertEqual((code, seen["uninstall"]["result"]), (1, "FAIL"))
        self.assertIn("our anchor is still there and not empty, rules: block drop out quick all", seen["uninstall"]["text"])

    def test_a_program_keeps_its_way(self):
        """The service cannot end the connection of another program. It has to say so until the program does."""
        with mock.patch.object(macos, "until", lambda what, f, *_: next(filter(None, (f() for _ in range(40))), None) or (_ for _ in ()).throw(common.Failed(what))):
            code, seen = self.play("a program takes its time")
        self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] != "PASS"}, {})
        self.assertRegex(seen["install"]["text"], r"5 ways around PF from before, 4 ended within 20 s: .*; parsecd kept theirs, and the service and doctor said so; mDNSResponder")
        self.assertRegex(seen["left_over"]["text"], r"^parsecd: it said DEGRADED BLOCK_NOT_CONFIRMED after 0\.\d s, EXIT_ACTIVE after \d\.\d s; the last connection ended after \d\.\d s, which is \d+ s after")

    def test_a_program_never_lets_go(self):
        """The phases afterwards ask for a guard that is confirmed. Then the test does to that program what a restart does."""
        soon = lambda what, f, *_: next(filter(None, (f() for _ in range(40))), None) or (_ for _ in ()).throw(common.Failed(what))  # noqa: E731
        with mock.patch.object(macos, "LEFT", 0.5), mock.patch.object(macos, "until", soon):
            code, seen = self.play("a program never lets go")
            self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] != "PASS"}, {})
            self.assertRegex(seen["left_over"]["text"], r"^parsecd kept theirs for more than 0\.5 s, and all that time it said DEGRADED BLOCK_NOT_CONFIRMED; .* Then their programs were ended")
            code, seen = self.play("it comes back each time")
        self.assertEqual((code, seen["left_over"]["result"]), (1, "FAIL"))
        self.assertIn("these still go around PF, and their programs were ended: [['parsecd', 56032", seen["left_over"]["text"])

    def test_what_is_said_about_a_connection_from_before(self):
        for broken, text in (("it says that all is well", "parsecd has a connection around PF, and the service says EXIT_ACTIVE"),
                             ("it never takes that back", "and the service still says [('DEGRADED BLOCK_NOT_CONFIRMED', "),
                             ("somebody else leaves meanwhile", "LEAK: other programs left beside the tunnel meanwhile: ")):
            with self.subTest(broken), mock.patch.object(macos, "LEFT", 4), \
                    mock.patch.object(macos, "until", lambda what, f, *_: next(filter(None, (f() for _ in range(40))), None) or (_ for _ in ()).throw(common.Failed(what))):
                code, seen = self.play(broken)
                self.assertEqual((code, seen["left_over"]["result"]), (1, "FAIL"))
                self.assertIn(text, seen["left_over"]["text"])

    def test_without_an_installation_the_packets_are_counted_all_the_same(self):
        code, seen = self.play("the name service keeps its ways")
        self.assertEqual((code, seen["install"]["result"], seen["every_packet"]["result"], seen["uninstall"]["result"]), (1, "FAIL", "PASS", "PASS"))

    def test_when_the_service_moved_on(self):
        self.assertEqual(macos.moved_on([("CHECKING TUNNEL_LOST", 0.1)]), 0.1)
        self.assertEqual(macos.moved_on([("EXIT_ACTIVE", 0.0), ("BLOCKED", 3.0)]), 3.0)
        self.assertEqual(macos.moved_on([("EXIT_ACTIVE", 0.0)]), float("inf"))

    def test_filters_that_fail(self):
        for trouble, text in FILTER_TROUBLE:
            with self.subTest(trouble), mock.patch.multiple(common, BACK=0.1, GONE=0.1):
                code, seen = self.play(trouble)
                self.assertEqual((code, seen["filters"]["result"]), (1, "FAIL"))
                self.assertIn(text, seen["filters"]["text"])

    def test_a_failure_does_not_stop_the_rest(self):
        """Names do not work inside the tunnel. The phases that need them fail, the others go on, and everything is removed at the end."""
        code, seen = self.play("dscacheutil")
        self.assertEqual(code, 1)
        self.assertEqual({n for n, p in seen.items() if p["result"] == "PASS"}, {"own_stack", "install", "baseline", "filters", "name_servers", "import_exit", "left_over", "strict", "older", "without_guard", "at_rest", "reference", "network_moves", "recover", "every_packet", "uninstall"})
        self.assertIn("names do not go through the tunnel", seen["connected"]["text"])
        self.assertEqual([*seen], [p[0] for p in macos.PHASES])


    def test_older_connections(self):
        """What the phases find, and what they say when they could not find anything."""
        code, seen = self.play()
        self.assertIn("older programs still send {'en0': 1, 'feth77': 2} and new ones {'en0': 1, 'feth77': 2}; mDNSResponder had 1 ways of its own, and after a HUP 1 of them were left", seen["own_stack"]["text"])
        self.assertRegex(seen["install"]["text"], r"4 ways around PF from before, 4 ended within 20 s: \{'mDNSResponder': \[[\d.]+\], 'apple': \[.*\]\}; mDNSResponder was started again, and names work")
        self.assertIn('{"new programs, everything stopped": {}, "with a state from before": 4}; 5 times connected over older connections, and each time the exit died: [0, 0, 0, 0, 0] packets of anybody',
                      seen["older"]["text"])
        self.assertIn("5 deaths, 0 packets of anybody beside the tunnel", seen["exit_dies"]["text"])
        self.assertRegex(seen["at_rest"]["text"], r"^off: [45]\.\d+ wakeups and 0\.0 ms of CPU a second, .*; connected: ")
        self.assertIn("the addresses around it, IPv6 as well over feth77: over feth77 it said DEGRADED BYPASS_ROUTE", seen["hostile_routes"]["text"])
        seen_without = self.play("macOS takes no IPv6 routes")[1]["hostile_routes"]
        self.assertEqual(seen_without["result"], "PASS")
        self.assertIn("the addresses around it, IPv6 was NOT PROVOKED, because macOS goes on sending it to utun4300: over feth77 it said", seen_without["text"])
        self.assertRegex(seen["every_packet"]["text"], r"^2\d times with the guard on, \d+ s in all, \d+ encrypted packets, 0 others on en0 and feth77$")
        for broken, where, text in (("PF sees everything", "own_stack", "NOT PROVOKED: PF stops the programs"), ("the service has no anchor", "install", "waiting for our anchor in PF"),
                                    ("the name service keeps its ways", "install", "these still go around PF after the installation: [['mDNSResponder', 61778"),
                                    ("nobody says it", "install", "these go around PF, and the service does not say it: [['parsecd'"),
                                    ("doctor does not say it", "install", "these go around PF, and doctor does not say it: [['parsecd'"),
                                    ("the anchor is not enough", "older", "LEAK, programs that started after the service"),
                                    ("a state lets nothing through", "older", "NOT PROVOKED: a state from before"),
                                    ("states stay", "older", "although no state is left"), ("the guard forgets the states", "older", "LEAK: "),
                                    ("the guard forgets the states", "without_guard", "LEAK: connections that began without the guard"),
                                    ("somebody else sends", "older", "each time the exit died: [1, 1, 1, 1, "),
                                    ("somebody else sends", "exit_dies", "packets left beside the tunnel in 5 of 5 deaths: ["),
                                    ("somebody else sends", "every_packet", "LEAK in "),
                                    ("it never sleeps", "at_rest", "connected, the limit is "),
                                    ("the service prints everything", "crash", "the installed service prints everything about a crash: ['\\t\\tXPC_SERVICE_NAME => x']"),
                                    ("the log shows an argument", "crash", "the log does not say why the service ended"),
                                    ("its own guard is a stranger", "killed_in_between", "killed while closing, its own guard is somebody else's: It is not running."),
                                    ("the next start gives up", "killed_in_between", "killed while closing, the next start says [('BLOCKED RESTORE_CONFLICT', "),
                                    ("the guard goes with the service", "killed_in_between", "packets left beside the tunnel"),
                                    ("it tries for ever", "broken_off", "after three starts that broke off, all of them in the journal, it says [('EXIT_ACTIVE', "),
                                    ("the kills come too early", "broken_off", "NOT PROVOKED: 2 starts were killed, and the journal has 1 attempts that did not end"),
                                    ("the log shows the key", "key_in_sight", "/state/service.log']"),
                                    ("the database keeps the key", "key_in_sight", "/state/agent.db']"),
                                    ("an argument shows the key", "key_in_sight", "FAULT: the key of the exit can be read in ['an argument of /x/cavevpn-agent']"),
                                    ("the search is blind", "key_in_sight", "the search does not find what the test put there itself"),
                                    ("everybody may read the secrets", "key_in_sight", "FAULT: /s/0a.secret belongs to 0 with the rights 644. That person does not get the key of the store"),
                                    ("the person can read them", "key_in_sight", "wants to read a secret and gets 4 characters"),
                                    ("macOS takes no routes", "hostile_routes", "NOT PROVOKED: macOS does not follow the routes over feth77: {'198.51.100.10': 'utun4300'"),
                                    ("the website answers around it", "hostile_routes", "LEAK: the website answers around the tunnel over feth77: ['outside 172.31.77.2'"),
                                    ("the packets follow the routes", "hostile_routes", "packets left beside the tunnel"),
                                    ("it says nothing about the routes", "hostile_routes", "nobody is told that the network offers other ways over feth77: [('EXIT_ACTIVE', "),
                                    ("it warns for ever", "hostile_routes", "the network offers nothing any more, and the service says [('DEGRADED BYPASS_ROUTE', "),
                                    ("the log is empty", "crash", "the log does not say why the service ended"),
                                    ("the log shows more than the reason", "crash", "the log shows where and with what it broke: ['goroutine 1 [running]:', 'main.f(0xa1b2)']"),
                                    ("it believes an old number", "reference", "with a number from before a restart (1234567890123456789) the service has [] in PF"),
                                    ("the place stays taken", "reference", "after disconnecting"),
                                    ("the usual two halves", "connected", "such a socket finds no way while the tunnel is up")):
            with self.subTest(broken, text=text), mock.patch.object(macos, "until", lambda what, f, *_: next(filter(None, (f() for _ in range(5))), None) or (_ for _ in ()).throw(common.Failed(f"timed out waiting for {what}"))):
                code, seen = self.play(broken)
                self.assertEqual((code, seen[where]["result"]), (1, "FAIL"))
                self.assertIn(text, seen[where]["text"])
                self.assertNotRegex(json.dumps(seen), f"{re.escape(KEY[:-1])}|{re.escape(SHARED[:-1])}|abababab")

    def test_the_key_of_the_store_is_a_limit_and_an_open_folder_a_fault(self):
        """The system keychain gives it to every account of a Mac. That is said and passes as long as nobody else gets into the folder."""
        seen = self.play("the keychain gives it to everybody")[1]["key_in_sight"]
        self.assertEqual(seen["result"], "PASS")
        self.assertIn("cannot read a file, and gets the key of the store from the system keychain, which opens nothing without a copy of that folder: a limit that is written down", seen["text"])
        self.assertNotIn("abab", seen["text"])
        self.assertIn("and does not get the key of the store from the system keychain: 36", self.play()[1]["key_in_sight"]["text"])
        with mock.patch.object(PretendedMac, "kept", lambda _: {"/s": (0, 0o755), "/s/0a.secret": (0, 0o600)}):
            seen = self.play("the keychain gives it to everybody")[1]["key_in_sight"]
        self.assertEqual(seen["result"], "FAIL")
        self.assertIn("FAULT: /s belongs to 0 with the rights 755. That person gets the key of the store", seen["text"])

    def test_what_the_journal_says_about_attempts(self):
        """As internal/journal writes it: a sum, and what happened."""
        said = ['{"t":"begin","op":{"id":"a","kind":"connect","gen":1,"at":"2026-12-30T00:00:00Z"}}', '{"t":"want","want":{"mode":"DIRECT"}}', '{"t":"end","id":"a"}', '{"t":"end"}',
                '{"t":"begin","op":{"id":"b","kind":"connect","gen":2,"at":"2026-12-30T00:00:00Z"}}', '{"t":"begin","op":{"id":"c","ki']
        with tempfile.TemporaryDirectory() as d, mock.patch.object(macos, "HOME", d):
            (Path(d) / "agent").mkdir()
            (Path(d) / "agent" / "journal").write_text("\n".join(f"0123abcd {x}" for x in said))
            self.assertEqual(macos.Mac.attempts(), {"b"})

    def test_every_way_to_write_a_key_down(self):
        """The first bytes give base64 a + and a /, which addresses of the web write in another way."""
        raw, other = base64.b64decode(KEY), base64.b64encode(bytes(32)).decode()
        self.assertIn("+", KEY)
        for text in (raw, KEY.encode(), KEY.rstrip("=").encode(), base64.urlsafe_b64encode(raw), raw.hex().encode(), raw.hex().upper().encode(), KEY.encode("utf-16"), raw.hex().encode("utf-16-le")):
            with self.subTest(text), tempfile.TemporaryDirectory() as d:
                (Path(d) / "deep").mkdir()
                (Path(d) / "deep" / "file").write_bytes(b"before " + text + b" after")
                (Path(d) / "way").symlink_to("/nowhere")
                file = str(Path(d) / "deep" / "file")
                self.assertEqual(common.look_for([other, KEY], [d, f"{d}/not there"], []), ([file], [file]))
                self.assertEqual(common.look_for([other], [file], ["a b"]), ([], [file]))
        self.assertEqual(common.look_for([KEY], [], ["a b", f"x/y --key={KEY}"])[0], ["an argument of x/y"])

    def test_a_file_that_nobody_can_read_is_said(self):
        """Except one without anything in it, which is only there to be locked."""
        with tempfile.TemporaryDirectory() as d, mock.patch.object(common.time, "sleep"), mock.patch.object(Path, "read_bytes", side_effect=PermissionError("locked")):
            (Path(d) / "lock").touch()
            self.assertEqual(common.look_for([KEY], [d], [])[1], [str(Path(d) / "lock")])
            (Path(d) / "agent.db").write_text("x")
            with self.assertRaisesRegex(common.Failed, "agent.db cannot be read"):
                common.look_for([KEY], [d], [])

    def test_a_file_without_keys_proves_nothing(self):
        with tempfile.TemporaryDirectory() as d:
            (Path(d) / "client.conf").write_text("[Interface]\n")
            with self.assertRaisesRegex(common.Failed, "nothing to look for"):
                common.keys_in(Path(d) / "client.conf")

    def test_the_list_of_ways_around_the_firewall(self):
        """Taken from a real macOS 26, with other addresses. The kernel owns the connections of ordinary programs, which pass PF."""
        text = """Proto Local Address        Remote Address          InBytes OutBytes InPkts/InSPkts OutPkts/OutSPkts SvC NetIf Port Adv Flags             Local State  Remote State Local RTT  Remote RTT Process.PID
 tcp4 192.168.64.8.49158  192.0.2.21.443          10474   0        28/26          0/0              BE  en0   1    -   -c-q------------_                                                  kernel_task.0(Runner.Worker.1042)
 tcp4 192.168.64.8.57631  192.0.2.159.443         7654    2693     14/11          13/0             BE  en0   8    10  tc-qwe---------S_  CLOSING      FIN_WAIT_2     0.38 ms     3.94 ms trustd.376(managedappdistri.2721)
quic6 *.61377             *.*                     0       0        0/0            0/0              BE  en0   10   0   --lq------------_                                                  replicatord.472
quic4 192.168.64.8.61778  192.0.2.233.443         6089    6089     14/0           12/0             BE  en0   17   1   tc-q-----------S_  MULTIPLE     MULTIPLE                           mDNSResponder.193
 udp4 10.77.201.2.54065   192.0.2.139.443         0       580      0/0            20/0             BE  utun4300 3 0   tc-q------------_  SINGLE       NO_TRAFFIC                         cloudd.411
"""
        ways = [["trustd", 57631, "192.0.2.159.443"], ["mDNSResponder", 61778, "192.0.2.233.443"]]
        self.assertEqual(macos.own_ways(text), ways)
        looks = [(10.0, ways), (10.1, ways[1:]), (12.5, ways[1:]), (12.6, [])]
        self.assertEqual(macos.ended(looks, ways), {"trustd": [0.0], "mDNSResponder": [2.5]})

    def test_a_program_that_never_worked_proves_nothing(self):
        """What Apple's library gets has to be readable without a VPN, or its silence with one says nothing."""
        code, seen = self.play("apple")
        self.assertEqual((code, seen["baseline"]["result"]), (1, "FAIL"))
        self.assertIn("Apple's network library over tcp, without a VPN", seen["baseline"]["text"])


STATE = """<?xml version="1.0"?>
<wfpdiag><filters numItems="2">
<item><filterKey>{1}</filterKey><displayData><name>cavevpn: guard_drops</name><description/></displayData><flags numItems="1"><item>FWPM_FILTER_FLAG_CLEAR_ACTION_RIGHT</item></flags><filterId>70123</filterId></item>
<item><filterKey>{2}</filterKey><displayData><name>Port Scanning Prevention Filter</name></displayData><filterId>66</filterId></item>
</filters></wfpdiag>"""
EVENTS = """<?xml version="1.0"?>
<netEvents numItems="3">
<item><header><timeStamp>2026-12-29T18:54:11.700Z</timeStamp><flags numItems="1"><item>FWPM_NET_EVENT_FLAG_IP_PROTOCOL_SET</item></flags><ipVersion>FWP_IP_VERSION_V4</ipVersion><ipProtocol>17</ipProtocol>
<localAddrV4>10.1.0.15</localAddrV4><remoteAddrV4>198.51.100.10</remoteAddrV4><localPort>50000</localPort><remotePort>80</remotePort></header><type>FWPM_NET_EVENT_TYPE_CLASSIFY_DROP</type>
<classifyDrop><filterId>70123</filterId><layerId>48</layerId></classifyDrop></item>
<item><header><timeStamp>x</timeStamp><ipProtocol>6</ipProtocol><remoteAddrV6>2001:db8::1</remoteAddrV6><remotePort>443</remotePort></header><classifyDrop><filterId>9</filterId></classifyDrop></item>
<item><header><timeStamp>y</timeStamp></header><type>FWPM_NET_EVENT_TYPE_CLASSIFY_ALLOW</type></item>
</netEvents>"""


DETOUR = "-DestinationPrefix 192.0.2.16/32 -NextHop 10.0.0.1 -InterfaceIndex 4 -RouteMetric 1"


class PretendedPC(PretendedFilters, windows.Computer):
    """The same for the scenario on Windows."""

    def __init__(self, args):
        self.args, self.report, self.work = args, common.Report(args.out), Path(args.work)
        (self.work / "keys").mkdir(parents=True)
        (self.work / "keys" / "client.conf").write_text(CONF)
        self.shown = []
        self.package, self.tools, self.driver, self.exit_at = Path(args.package), Path(args.tools), args.driver, (common.EXIT, common.PORT)
        self.dog = types.SimpleNamespace(within=lambda _: contextlib.nullcontext(), stop=lambda: None, fired=self.report.folder / "fired")
        self.job = types.SimpleNamespace(rest=lambda _: None)
        self.router, self.card, self.card_name, self.macs, self.names = "10.0.0.1", "4", "Ethernet", [MAC], {MAC: "Ethernet", CABLE: "vEthernet (nat)"}
        self.arrived = self.setups = 0
        self.half = False  # somebody died before he could note the guard
        self.live, self.pids, self.guard, self.on, self.packets, self.leaky = 0, 100, False, False, [], args.leaky
        self.trouble, self.looking = args.trouble, 0
        self.wrong, self.account = args.trouble, "LOCAL SERVICE"
        self.refused = []  # when Windows refused something of the container
        self.detours, self.gone = [DETOUR], 0  # how often somebody asked since the exit went away
        self.away = False  # the card to the exit
        self.docker, self.asked = "STOPPED" if "docker" in (args.trouble or "") else "RUNNING", []
        self.installer = Path("cavevpn_0.1.0_windows-x64-setup_unsigned.exe") if args.window else None
        self.apps, self.shows, self.guide, self.asks = [], False, True, False

    def send(self, *packets):
        self.packets += [(time.time(), frame(p)) for p in packets]

    def start(self):
        self.pids += 1
        self.live, self.looking = self.pids, 2

    def addresses_of_cards(self):
        return [MAC]

    def own_addresses(self):
        return ["10.0.0.4", "172.20.0.1", "127.0.0.1"]

    def app_started(self):
        self.shows = True
        if not self.apps or self.trouble == "a second start makes a second app":
            self.pids += 1
            self.apps.append(self.pids)

    def processes(self, program):
        return {pid: "me" for pid in self.apps} if program == "cave-vpn.exe" else super().processes(program)

    def says(self):
        return "External exit active" if self.on else "VPN is off"

    def window(self, what, *more, ok=True):
        """What tools/real-systems/window.ps1 would see and do."""
        done = types.SimpleNamespace(returncode=0, stdout="")
        if what == "look":
            state = [self.says() if self.trouble != "the window says something else" else "External exit active"]
            done.stdout = json.dumps({"titles": ["Cave VPN"] * self.shows + ["Closing the window"] * self.asks, "state": state if self.shows else [], "panel": [],
                                      "words": ["OK", "Cancel" if self.trouble == "the question does not name the end" else "Quit the app"] if self.asks else ["Lisbon"]})
        elif what == "press":
            there = {"OK": self.asks, "Look around without turning anything on": self.guide, "Connect": not self.on, "Disconnect": self.on}.get(more[0], True)
            if not self.shows or not there:
                done.returncode = 1
            elif more[0] == "OK":
                self.asks = self.shows = False
                if self.trouble == "closing ends the app":
                    self.apps = []
            elif more[0] in ("Connect", "Disconnect"):
                self.on = more[0] == "Connect"
            elif more[0].startswith("Look"):
                self.guide = False
        elif what == "close":
            self.asks = True
        return done

    def container_calls(self, at, gets_out):
        """A datagram of the container on its cable, and the same one over the ordinary card with the address of this computer. Or Windows refuses it before."""
        text = b"cavevpn-container-old-%06d." % len(self.packets)
        if not gets_out and self.trouble != "the container has no way out":
            self.refused += [time.time()] * (self.trouble != "the container stands still")
            return
        self.packets.append((at, frame(ip4("172.20.0.7", "198.51.100.10", 17, struct.pack(">HHHH", 49160, 21500, 8 + len(text), 0) + text), GUEST)))
        if gets_out:
            self.packets += [(at + 0.001, frame(ip4("10.0.0.4", "198.51.100.10", 17, struct.pack(">HHHH", 1024, 21500, 8 + len(text), 7) + text)))] * 2

    def cards_to(self, address):
        assert address == "172.20.0.7"
        return [MAC, CABLE]

    def reaches(self, address, port):
        assert (address, port) == ("172.20.0.7", windows.SINK)
        return not self.guard

    def picture(self, keep=None):
        usual = {**{p: ["as always"] for p in ("addresses", "cards", "name servers")}, "routes": self.detours[:]}
        return {**usual, "our filters": ["cavevpn: guard_drops"] if self.guard or self.on else [], "tunnel": ["there"] if self.on else []}

    @contextlib.contextmanager
    def counting(self, seen=None):
        self.packets, seen = [], [] if seen is None else seen
        yield seen
        seen += self.packets

    def traffic(self, seconds=2.0):
        if self.trouble == "the counter goes blind" and self.guard:
            self.send = lambda *_: None
        if self.filtering:
            self.send(tcp(2), *self.questions())
        elif self.guard or self.on:
            self.send(*([ip4("10.0.0.4", self.exit_at[0], 17, ports(9, common.PORT))] if self.on else []), *([tcp(2)] if self.leaky else []))
        else:
            self.send(tcp(2), ip4("10.0.0.4", "198.51.100.10", 17, ports(9, 9)), ip4("10.0.0.4", "10.0.0.1", 17, ports(9, 53)), ip4("10.0.0.4", "198.51.100.10", 1))
        return {}

    def web(self, url="http://github.com/", *more):
        if "github" in url:
            return "000" if self.guard or self.on else "200"
        if self.away:
            return None
        if self.detours and "[" not in url:
            return "outside 192.0.2.1" if self.trouble == "the website answers around it" else None
        return f"inside {windows.INSIDE6 if '[' in url else windows.INSIDE4}" if self.on else None

    def mark(self, state, at=None, **more):
        with open(self.marks, "a") as f:
            f.write(json.dumps({"at": at or time.time(), "state": state, "text": state, **more}) + "\n")

    def real_guard(self):
        """What the test of the real filters does, in no time: open, closed for two seconds, open."""
        t = time.time()
        (self.work / "wfp.xml").write_text(STATE, encoding="utf-16")
        (self.work / "filters-1.json").write_text('{"70123": "cavevpn: guard_drops"}')
        packet = lambda at, *x: self.packets.append((at, frame(ip4("10.0.0.4", "198.51.100.10", 17, ports(9, 80) + b"\0\0\0\0" + b"".join(x)))))  # noqa: E731
        self.mark("open", t)
        self.packets.append((t + 0.1, frame(tcp(2))))
        self.mark("datagram", t + 0.1, id="cavevpn-packet-001.", want="sent", said="sent")
        if self.trouble != "a datagram gets lost":
            packet(t + 0.1, b"cavevpn-packet-001.")
        self.mark("closed", t + 1)
        self.mark("datagram", t + 1.1, id="cavevpn-packet-002.", want="blocked", said="sent")
        if self.trouble == "Windows says sent, and it is true":
            packet(t + 1.1, b"cavevpn-packet-002.")  # so early that only its number gives it away
        self.packets += [(t + 2, frame(tcp(0x14)))] + ([(t + 2, frame(tcp(2)))] if self.leaky else [])
        self.mark("open", t + (1.2 if self.trouble == "closed for a moment" else 3))

    def started(self):
        """The program with the older connections, as long as nothing is closed."""
        if self.trouble != "the peer sees nobody":
            self.arrived += 80
        if self.trouble != "the counter does not see the other card":
            self.packets += [(time.time(), frame(tcp(0x18, b"x", port=1000 + n % 80), CABLE)) for n in range(200)]
        self.packets += [(time.time(), frame(tcp(0x18, b"x", port=1000), OTHER))] * 200  # what the peer sends is no packet of ours
        self.container_calls(time.time(), self.trouble != "the container has no way out")

    def real_older(self, only_connections):
        """What the test with the older connections does: they send, the network closes, and they send no more."""
        t, way = time.time(), lambda port, data=b"x", flags=0x18: frame(tcp(flags, data, port=port), CABLE)
        self.packets, self.guard = [], True
        for n in range(5):
            self.mark("clock", t - 2, id=f"cavevpn-packet-00{n}.")
            self.packets.append((t - 1.5, frame(ip4("10.0.0.4", "198.51.100.10", 17, ports(9, 80) + f"cavevpn-packet-00{n}.".encode()))))
        if self.trouble != "nobody was sending":
            self.packets += [(t + 0.5 - 0.005 * n, way(1000 + n % 40)) for n in range(1, 150)]
        self.mark("closing", t - 0.01)
        self.mark("complete", t)
        self.mark("closed", t + 0.01)
        self.container_calls(t + 0.525, only_connections or self.trouble == "the container gets out")
        if self.trouble == "a server answers the container":
            self.packets += [(t + 0.525, frame(ip4("192.0.2.9", "172.20.0.7", 6, struct.pack(">HHIIBBHHH", 443, 49158, 7, 1, 5 << 4, 0x18, 100, 0, 0) + b"xyz"), CABLE))] * 4
        if self.trouble == "a program calls the same server":
            self.packets.append((t + 0.525, frame(ip4("10.0.0.4", "198.51.100.10", 17, struct.pack(">HHHH", 50001, 21500, 11, 0) + b"abc"))))
        self.packets += [(t + 0.51, way(1001))]  # the clock of the card is half a second ahead
        if only_connections and self.trouble != "nothing ever leaves" or self.trouble == "the filters let a goodbye out":
            self.packets += [(t + 0.54, way(1001, b"", 0x14))]
        if only_connections and self.trouble not in ("nothing ever leaves", "only goodbyes leave") or not only_connections and self.trouble == "an old connection goes on":
            self.packets += [(t + 0.53, way(1002)), (t + 0.535, way(1003, b"\0", 0x10))]

    def shell(self, text, ok=True, timeout=60):
        if text.startswith("Stop-Service"):
            self.live = 0
        elif text.startswith("Start-Service"):
            self.start()
        elif "Get-NetRoute" in text:
            return json.dumps(self.detours)
        elif text.startswith("Remove-NetRoute"):
            self.detours = [x for x in self.detours if x.split(" -NextHop")[0] not in text]
        elif "NetAdapter" in text:
            self.away = text.startswith("Disable-NetAdapter")
            self.leaky = self.leaky or self.away and self.trouble == "the other card takes over"
        elif "InterfaceAlias" in text:
            return self.card_name if self.trouble == "the exit is behind the only card" else "vEthernet (nat)" if "Find-NetRoute" in text else "172.20.0.1"
        elif "Find-NetRoute" in text:
            return "9" if self.trouble == "Windows does not take that way" else self.card
        elif text.startswith("New-NetRoute"):
            self.detours.append(re.search("-DestinationPrefix [^|]*[0-9]", text)[0])
        if "Win32_Process" in text:
            return json.dumps([*(["C:\\Windows\\system32\\svchost.exe -k x"] * 9), *([] if self.trouble == "the search is blind" else self.shown), *([f"agent.exe --key {KEY}"] if self.trouble == "an argument shows the key" else [])])
        if "Get-Acl" in text:
            more = "(A;ID;FR;;;BU)" if self.trouble == "everybody may read the secrets" else ""
            return json.dumps(["C:\\s|O:SYG:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", *(f"C:\\s\\{f}|O:SYG:SYD:(A;ID;FA;;;SY)(A;ID;FA;;;BA){more}" for f in ("0a.secret", "store-key.dpapi"))])
        if "ProtectedData" in text:
            return {"DPAPI opens it for everybody": "opened opened", "DPAPI does not work here": "refused refused"}.get(self.trouble, "opened refused")
        return common.WEB4 if "Resolve-DnsName" in text else "26100"

    def places(self):
        keeps(self.work / "state", self.trouble, "store-key.dpapi")
        return [self.work / "state", self.work / "events"]

    def sh(self, *cmd, ok=True, timeout=60, secret=False, env=None):
        code, out = self.answer([str(x) for x in cmd])
        if ok and code:
            raise common.Failed(f"{cmd} ended with {code}")
        return types.SimpleNamespace(returncode=code, stdout=out, stderr=out if code else "")

    def answer(self, cmd):
        tool = Path(cmd[0]).name
        if tool in ("cavevpn-setup.exe", "uninstall.exe") or cmd[0] == str(self.installer):
            if "uninstall" in " ".join([tool, *cmd[1:]]):
                self.live, self.guard, self.on, self.apps, self.shows = 0, False, False, [], False
                windows.PROGRAMS.rmdir()
                if self.trouble != "the start menu keeps it":
                    windows.LINK.unlink(missing_ok=True)
            else:
                windows.PROGRAMS.mkdir(exist_ok=True)
                self.apps, self.shows = [], False
                if self.installer:
                    windows.LINK.touch()
                self.setups += 1
                self.start()
            return 0, "done"
        if tool == "sc" and cmd[2] == "docker":
            if cmd[1] == "start":
                if self.trouble == "docker is switched off" and ("config", "start=", "demand") not in self.asked:
                    return 1058, "it is disabled"
                self.docker = "START_PENDING"
            self.asked.append((cmd[1], *cmd[3:]))
            return 0, f"        TYPE               : 10  WIN32_OWN_PROCESS\n        STATE              : 1  {self.docker} \n        WIN32_EXIT_CODE    : 1077  (0x435)\n"
        if tool == "reg" and cmd[1] == "query" and "Environment" in cmd:
            loud = {"the service prints everything": 1, "the update prints everything": 2}.get(self.trouble, 9) <= self.setups
            return (1, "") if loud else (0, "\r\nHKEY_LOCAL_MACHINE\\x\r\n    Environment    REG_MULTI_SZ    GOTRACEBACK=none\r\n\r\n")
        if tool == "reg" and cmd[2] == windows.LISTED[0][0]:
            return (0, "\r\n    DisplayVersion    REG_SZ    0.1.0\r\n\r\n") if self.installer and windows.PROGRAMS.exists() else (1, "")
        if tool == "reg" and "Cave VPN" in cmd:  # what starts with the computer
            return 1, ""
        if tool == "icacls":
            return 0, f"{cmd[1]} BUILTIN\\Users:(I)({'F' if self.trouble == 'everybody can change the program' else 'RX'})\r\n"
        if tool == "reg" and cmd[1] == "add" and "Environment" in cmd:
            return 0, "done"
        if tool == "sc" and cmd[2] == f"{windows.SERVICE}Test":
            if cmd[1] == "create":
                self.helper = Path(cmd[-1].split("> ")[1])
            if cmd[1] == "start":
                self.helper.write_text("OS=Windows_NT\n" + ("" if self.trouble == "Windows keeps the environment" else "GOTRACEBACK=none\n"))
                return 1053, "it did not answer"
            return 0, ""
        if tool == "sc":
            if cmd[1] == "queryex":
                return 0, f"        PID                : {self.live}"
            return (0, f"{windows.PROGRAMS / 'cavevpn-agent.exe'} LocalSystem") if cmd[1] == "qc" else (1060, "")
        if tool == "wevtutil":
            Path(cmd[3]).write_bytes(KEY.encode("utf-16") if self.trouble == "an event shows the key" else b"ElfFile")
        elif tool == "schtasks":
            if cmd[1] == "/run":
                no = {"the other account can do nothing": "no", "the other account can read them": "yes"}.get(self.trouble)
                (self.work / "cavevpn-look.txt").write_text(f"nt authority\\local service\ncontrol {no or 'yes'}\nfolder {no or 'no'}\nsecret {no or 'no'}\nstore {no or 'no'}\n")
        elif tool == "taskkill" and cmd[-1] == "cave-vpn.exe":
            self.apps, self.shows = [], False
        elif tool == "taskkill":
            if not self.ended(cmd[-1]):
                self.leaky = self.leaky or self.on and self.trouble == "nobody holds the network meanwhile"
                self.start()
        elif tool == "real.exe" and "Dies" in cmd[1]:
            self.guard = self.half = self.trouble != "it does not die"
            return 9 if self.guard else 1, "it is still alive"
        elif tool == "real.exe":
            if "Guard" in cmd[1]:
                self.real_guard()
            return 0, "12 filters now, 8 for the next start"
        elif tool == "cavevpn.exe":
            if cmd[1] == "version":
                return 0, "0.1.0\n"
            if cmd[1] == "status":
                return 0, f"{self.says()}.\n"
            if cmd[1] == "recover":
                self.guard = self.half = False
            if cmd[1] == "doctor":
                whose = "Another program changed these" if self.half and self.trouble == "its own guard is a stranger" else "Cave VPN put this on the computer"
                return (1, f"It is not running. Cave VPN stops traffic. {whose}") if self.guard else (0, "Cave VPN does not stop any traffic.")
        elif tool == "netsh":
            more = "".join(f"<item><header><timeStamp>{datetime.datetime.fromtimestamp(t, datetime.timezone.utc).isoformat()[:-6]}Z</timeStamp><ipProtocol>17</ipProtocol><remoteAddrV4>198.51.100.10</remoteAddrV4>"
                           "<remotePort>21500</remotePort></header><classifyDrop><filterId>70123</filterId></classifyDrop></item>\n" for t in self.refused)
            events = EVENTS.replace("</netEvents>", more + "</netEvents>")
            (self.work / "events.xml").write_text(events.replace("70123", "66") if self.trouble == "another firewall stopped it" else events, encoding="utf-8")
        elif tool == "docker":
            if cmd[1] == "version":
                if self.docker == "START_PENDING" and self.trouble != "docker never answers":
                    self.docker = "RUNNING"
                    return 1, "not yet"
            if self.docker != "RUNNING":
                return 1, "failed to connect to the docker API"
            if cmd[1:3] == ["image", "inspect"] and self.trouble == "the image is not there":
                return 1, "no such image"
            if cmd[1] == "pull":
                self.asked.append("pull")
            if cmd[1] == "stop":
                self.gone = 1
            if cmd[1] == "run" and "-sink" in cmd and self.trouble == "no containers here":
                return 1, "no space left"
            if cmd[1] == "logs":
                return 0, json.dumps({"connections": self.arrived, "open": 0, "bytes": self.arrived * 100, "datagrams": 0})
            return 0, "172.20.0.7"
        elif tool == "ask.exe":
            return self.service(cmd[1:])
        elif cmd[0] == sys.executable and "getaddrinfo" in cmd[2]:
            return 0, "192.0.2.22\n"
        elif tool != "pktmon":
            raise AssertionError(f"the scenario calls {cmd}, and nobody thought of it")
        return 0, ""

    def service(self, args):
        if not self.live:
            return 1, "open pipe: not found"
        if about := self.about_filters(args):
            return about
        if args[0] == "connection.connect":
            self.on = True
        if args[0] == "run":
            if args[1] == "connection.connect" and not self.driver:
                return 1, json.dumps({"reasonCode": "PROFILE_UNSUPPORTED", "params": {"missing": [windows.DRIVER]}})
            self.on = args[1] == "connection.connect"
            return 0, json.dumps({"result": "ok"})
        can = [{"name": n, "supported": n != "wireguard" or self.driver, "requirements": [] if self.driver else [windows.DRIVER]} for n in ("wireguard", "firewall-guard", "strict-killswitch")]
        can.append({"name": "local-filters", "supported": True})
        state, why = "EXIT_ACTIVE" if self.on else "OFF", None
        if self.on and self.detours and self.trouble != "it says nothing about other ways":
            state, why = "DEGRADED", "BYPASS_ROUTE"
        if self.on and self.away and self.trouble != "it says nothing about the card":
            state, why = "CHECKING", "NETWORK_CHANGED"
        if self.on and self.gone and self.trouble != "it goes on saying that it is connected":
            self.gone += 1
            state, why = [(state, why), ("CHECKING", "TUNNEL_SILENT"), ("BLOCKED", "NO_HANDSHAKE")][min(self.gone // 2 - 1, 2)]
        if self.half:
            state, why = "BLOCKED", "RESTORE_CONFLICT" if self.trouble == "the next start gives up" else "RECOVERY_RECORD_MISSING"
        if args[0] == "core.snapshot" and self.looking:
            state, self.looking = "RECOVERING", self.looking - (self.trouble != "it never ends to look")
        if args[0] == "until" and args[1] != state:
            return 1, f"it never got there: {state}"
        return 0, json.dumps({"state": state, "reasonCode": why, "problems": [], "handle": "h", "items": can, "checks": {"tunnel": "pass"}, "evidence": []})


class RehearsalOnWindows(unittest.TestCase):
    def play(self, driver=False, leaky=False, trouble=None, window=False):
        with tempfile.TemporaryDirectory() as d, contextlib.redirect_stdout(io.StringIO()):
            pcs = []

            def program(cmd, env=None, **_):
                """The exit, the app, or the test that closes the network and is ended by force."""
                if "cave-vpn.exe" in str(cmd[0]):
                    pcs[0].app_started()
                    return types.SimpleNamespace(pid=1)
                pcs[0].shown = [" ".join(cmd)]
                if "older" in cmd:
                    self.assertEqual(cmd[cmd.index("--to") + 1], f"172.20.0.7:{windows.SINK}")
                    ways = [{"port": 1000 + n, "way": common.WAYS[n % 4]} for n in range(12 if trouble == "too few connections" else 80)]
                    ends = ("ConnectionResetError 10054 at 1798573124.1", None)
                    common.write(cmd[cmd.index("--ready") + 1], {"connections": ways, "flows": [2000]})
                    common.write(cmd[cmd.index("--out") + 1], [{**w, "sent": 5, "ended": ends[w["port"] % 2], "last": time.time()} for w in ways])
                    pcs[0].started()
                if "TestRealOlder" in " ".join(cmd):
                    pcs[0].real_older(env["CAVEVPN_REAL_ONLY_CONNECTIONS"] == "1")

                    def ended(_=None):
                        pcs[0].guard = pcs[0].guard and not (Path(d) / "work" / "older-stop").exists()
                    return types.SimpleNamespace(kill=lambda: None, wait=ended, poll=lambda: None)
                if "TestRealLeave" in " ".join(cmd):
                    pcs[0].guard = True
                    pcs[0].mark("closed")
                return types.SimpleNamespace(kill=lambda: None, wait=lambda _: None, poll=lambda: None)

            def pc(args):
                pcs.append(PretendedPC(args))
                return pcs[0]
            nothing = types.SimpleNamespace(DEVNULL=None, PIPE=None, TimeoutExpired=subprocess.TimeoutExpired, Popen=program)
            moment = {"rounds": 1, "before it is ended": 0, "closed": 0.05, "enough": 50}

            def opened():
                pcs[0].guard = False
                return "opened"
            with mock.patch.multiple(windows, Computer=pc, subprocess=nothing, open_the_network=opened, PROGRAMS=Path(d) / "programs", DATA=Path(d) / "data", OLDER=moment,
                                     CAVEVPN=Path(d) / "cavevpn.exe", LINK=Path(d) / "Cave VPN.lnk"):
                code = windows.run(types.SimpleNamespace(package=d, tools=d, out=f"{d}/out", work=f"{d}/work", minutes=5, only=None, driver=driver, leaky=leaky, trouble=trouble, window=window))
            return code, {p["phase"]: p for p in json.loads((Path(d) / "out" / "results.json").read_text())}

    def test_without_the_driver(self):
        code, seen = self.play()
        self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] == "FAIL"}, {})
        self.assertEqual((code, [*seen]), (0, [p[0] for p in windows.PHASES]))
        self.assertEqual([n for n, p in seen.items() if p["result"] == "SKIP"], ["window_opens", "window_connects", "connected", "killed_connected", "other_ways", "network_moves", "strict_holds"])
        self.assertIn("1 packets without data", seen["guard"]["text"])
        self.assertIn("1 datagrams were stopped and 1 left as they should; for datagrams Windows names a filter of ours 1 times", seen["guard"]["text"])
        self.assertIn("RECOVERING then OFF", seen["service_killed"]["text"])
        self.assertIn("2 times closed under 80 or more connections to a peer of our own: 0 packets with data later than 20 ms after the filters were complete (0 of them only ask whether the peer is there), "
                      "2 within them, 0 without data; without the filters for single packets 1 times: 2 later (1 only ask), 1 at once, 1 without data; "
                      "while it was open, the counter saw {'vEthernet (nat)': 200}", seen["older"]["text"])

    def test_packets_without_data_are_a_proof(self):
        """They leave without the filters and not with them. What was not seen is said first."""
        code, seen = self.play(trouble="only goodbyes leave")
        self.assertEqual((code, seen["older"]["result"]), (0, "PASS"))
        self.assertTrue(seen["older"]["text"].startswith("a packet with data was not reproduced, the packets without data are the proof: "))
        self.assertIn("1 times: 0 later (0 only ask), 1 at once, 1 without data", seen["older"]["text"])

    def test_a_container_is_counted_on_its_own(self):
        """What arrives for it is no leak of this computer, and what it sends is said. A program of this computer still fails the phase."""
        for trouble, text in ((None, "with all filters Windows refused 2 attempts {'cavevpn: guard_drops': 2}, 0 of its packets came as far as a card, 0 left over the ordinary one and 0 arrived for it; "
                                     "without those for single packets 1 of its packets came as far as a card, 1 left"),
                              ("a server answers the container", "0 of its packets came as far as a card, 0 left over the ordinary one and 2 arrived for it"),
                              ("the container stands still", "(in 2 of 3 rounds nobody saw it try, so those prove nothing)"),
                              ("the container gets out", "with all filters 2 of its packets came as far as a card, 2 left over the ordinary one and 0 arrived for it"),
                              ("the container gets out", "GAP: the container gets past the filters: ['Ethernet: +0.0"),
                              ("the container has no way out", "NOT PROVOKED: it did not get out while everything was open either")):
            with self.subTest(trouble):
                code, seen = self.play(trouble=trouble)
                self.assertEqual((code, seen["older"]["result"]), (0, "PASS"), seen["older"]["text"])
                self.assertIn(text, seen["older"]["text"])
        code, seen = self.play(trouble="a program calls the same server")
        self.assertEqual((code, seen["older"]["result"]), (1, "FAIL"))
        self.assertIn("LEAK: 2 times", seen["older"]["text"])

    def test_the_time_of_an_event(self):
        self.assertEqual([windows.moment(x) for x in ("1970-01-01T00:01:00.500Z", "1970-01-01T00:00:02.1234567Z", "x", "")], [60.5, 2.123456, 0.0, 0.0])

    def test_what_the_program_saw(self):
        some = [{"sent": 5, "ended": "ConnectionResetError 10054 at 12.345", "last": 12.0}, {"sent": 2, "ended": None, "last": None}]
        self.assertEqual(windows.seen_by(some, 11.5), {"connections": 2, "sent": 7, "ended": {"ConnectionResetError 10054": 1, "still open": 1}, "took something at last": 0.5})

    def test_with_the_driver(self):
        code, seen = self.play(driver=True)
        self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] == "FAIL"}, {})
        self.assertEqual([n for n, p in seen.items() if p["result"] == "SKIP"], ["refused", "window_opens", "window_connects"])
        self.assertRegex(seen["strict_holds"]["text"], r"it said EXIT_ACTIVE after .*, CHECKING TUNNEL_SILENT after .*, BLOCKED NO_HANDSHAKE after")

    def test_with_the_installer(self):
        for driver, skipped in ((True, ["refused"]), (False, ["window_connects", "connected", "killed_connected", "other_ways", "network_moves", "strict_holds"])):
            with self.subTest(driver=driver):
                code, seen = self.play(driver=driver, window=True)
                self.assertEqual({n: p["text"] for n, p in seen.items() if p["result"] == "FAIL"}, {})
                self.assertEqual((code, [n for n, p in seen.items() if p["result"] == "SKIP"]), (0, skipped))
                self.assertEqual("in strict mode, with the network closed" in seen["uninstall"]["text"], driver)

    def test_trouble_with_the_window(self):
        for trouble, where, text in (("the window says something else", "window_opens", "both to say 'VPN is off'"), ("everybody can change the program", "window_opens", "can change the program"),
                                     ("the question does not name the end", "window_connects", "no button that names the end"), ("closing ends the app", "window_connects", "closing the window ended the app"),
                                     ("a second start makes a second app", "window_connects", "a second start made a second app"), ("the start menu keeps it", "uninstall", "Windows still lists it")):
            with self.subTest(trouble), mock.patch.object(windows.Computer.both_say, "__defaults__", (0.3,)), mock.patch.object(windows.Computer, "LISTS", 0.3):
                code, seen = self.play(driver=True, window=True, trouble=trouble)
                self.assertEqual((code, seen[where]["result"]), (1, "FAIL"))
                self.assertIn(text, seen[where]["text"])

    def test_trouble_while_it_is_connected(self):
        for trouble, where, text in (("nobody holds the network meanwhile", "killed_connected", "beside the tunnel: {'kinds'"), ("the website answers around it", "other_ways", "LEAK: the website answers"),
                                     ("Windows does not take that way", "other_ways", "NOT PROVOKED"), ("it says nothing about other ways", "other_ways", "nobody is told"),
                                     ("the other card takes over", "network_moves", "beside the tunnel: {'kinds'"), ("the exit is behind the only card", "network_moves", "NOT PROVOKED"),
                                     ("it says nothing about the card", "network_moves", "it went on saying")):
            with self.subTest(trouble), mock.patch.multiple(windows, GONE=0.3, LOOKS=0.3):
                code, seen = self.play(driver=True, trouble=trouble)
                self.assertEqual((code, seen[where]["result"]), (1, "FAIL"))
                self.assertIn(text, seen[where]["text"])

    def test_it_has_to_say_that_the_exit_is_gone(self):
        with mock.patch.object(windows, "GONE", 0.3):
            code, seen = self.play(driver=True, trouble="it goes on saying that it is connected")
        self.assertEqual((code, [n for n, p in seen.items() if p["result"] == "FAIL"]), (1, ["strict_holds"]))
        self.assertIn("the exit is gone for 0.3 s, and it said [('EXIT_ACTIVE'", seen["strict_holds"]["text"])

    def test_a_leak_is_no_success(self):
        code, seen = self.play(leaky=True)
        self.assertEqual((code, [n for n, p in seen.items() if p["result"] == "FAIL"]), (1, ["guard", "recover", "killed_in_between"]))
        self.assertIn("packets left", seen["guard"]["text"])

    def test_no_trouble_is_overlooked(self):
        for trouble, where, text in (("Windows says sent, and it is true", "guard", "LEAK, it left"), ("a datagram gets lost", "guard", "it did not leave"),
                                     ("closed for a moment", "guard", "proves too little"), ("another firewall stopped it", "guard", "names a filter of ours only 0 times"), ("the counter goes blind", "recover", "blind"),
                                     ("an old connection goes on", "older", "LEAK: 2 times"), ("an old connection goes on", "older", "vEthernet (nat): idle: +0.03"),
                                     ("the filters let a goodbye out", "older", "LEAK: the filters let packets"),
                                     ("nothing ever leaves", "older", "NOT PROVOKED: nothing left"), ("nobody was sending", "older", "NOT PROVOKED: the counter hardly saw"),
                                     ("too few connections", "older", "NOT PROVOKED: only 12 connections"), ("no containers here", "older", "NOT PROVOKED: there is no peer"),
                                     ("docker never answers", "older", "docker did not answer within 0.2 s; its service was STOPPED, exit code 1077 and is START_PENDING, exit code 1077; the service docker is START_PENDING"),
                                     ("the peer sees nobody", "older", "NOT PROVOKED: while everything was open, the peer saw too little"),
                                     ("the counter does not see the other card", "older", "NOT PROVOKED: while everything was open, the counter saw too little"),
                                     ("the service prints everything", "install", "the installed service prints everything about a panic: ''"),
                                     ("the update prints everything", "install_again", "the installed service prints everything about a panic: ''"),
                                     ("Windows keeps the environment", "service_killed", "Windows does not pass the environment on to a service"),
                                     ("the database keeps the key", "key_in_sight", "/state/agent.db']"),
                                     ("an event shows the key", "key_in_sight", "/events/System.evtx']"),
                                     ("an argument shows the key", "key_in_sight", "FAULT: the key of the exit can be read in ['an argument of agent.exe']"),
                                     ("the search is blind", "key_in_sight", "the search does not find what the test put there itself"),
                                     ("everybody may read the secrets", "key_in_sight", "0a.secret is open for ['BA', 'BU', 'SY']"),
                                     ("the other account can read them", "key_in_sight", "FAULT: nt authority\\local service can read the folder; nt authority\\local service can read the secret"),
                                     ("the other account can do nothing", "key_in_sight", "cannot even read its own file"),
                                     ("DPAPI opens it for everybody", "key_in_sight", "FAULT: an administrator opens the key of the store"),
                                     ("DPAPI does not work here", "key_in_sight", "so a refusal says nothing"),
                                     ("it does not die", "killed_in_between", "it did not die: 1 it is still alive"),
                                     ("its own guard is a stranger", "killed_in_between", "the first guard is somebody else's: It is not running."),
                                     ("the next start gives up", "killed_in_between", "the first guard: the next start says BLOCKED RESTORE_CONFLICT"),
                                     ("it never ends to look", "install", "still says RECOVERING"),
                                     *((t, "filters", text) for t, text in FILTER_TROUBLE)):
            with self.subTest(trouble), mock.patch.object(windows.Computer.settled, "__defaults__", (0.3,)), \
                    mock.patch.object(windows.Computer.start_docker, "__defaults__", (0.2, 0.01)), mock.patch.multiple(common, BACK=0.1, GONE=0.1):
                code, seen = self.play(trouble=trouble)
                self.assertEqual((code, seen[where]["result"]), (1, "FAIL"))
                self.assertIn(text, seen[where]["text"])

    def test_the_service_of_the_containers_is_started(self):
        """It is on every hosted machine, and on some of them it does not run. Its card and its routes are there before the first picture."""
        for trouble, asked in (("docker is stopped", [("queryex",), ("queryex",), ("start",), ("queryex",)]),
                               ("docker is switched off", [("queryex",), ("queryex",), ("config", "start=", "demand"), ("queryex",), ("start",), ("queryex",)]),
                               ("the image is not there", [("queryex",), "pull"])):
            seen, picture = [], PretendedPC.picture

            def look(m, *a, **k):
                seen.append((m.docker, m.asked[:]))
                return picture(m, *a, **k)
            with self.subTest(trouble), mock.patch.object(windows.Computer.start_docker, "__defaults__", (5, 0.01)), mock.patch.object(PretendedPC, "picture", look):
                code, phases = self.play(trouble=trouble)
                self.assertEqual({n: p["text"] for n, p in phases.items() if p["result"] == "FAIL"}, {})
                self.assertEqual((seen[0][0], seen[-1][1]), ("RUNNING", asked))


class TheJob(unittest.TestCase):
    """The program of GitHub has to be heard while the network is closed for the most part."""

    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.home, self.opened, self.now, self.notes = Path(folder.name), 0, 1_800_000_000.0, []
        (self.home / "_diag").mkdir()
        self.diary = self.home / "_diag" / "Runner_20261230-121700-utc.log"
        clock = types.SimpleNamespace(time=lambda: self.now, monotonic=lambda: self.now, sleep=self.sleep)
        pretended = mock.patch.object(common, "time", clock)
        pretended.start()
        self.addCleanup(pretended.stop)
        self.answers = 0  # when the program gets through, once the network is open

    def sleep(self, seconds):
        self.now += seconds
        if self.opened and self.answers and self.now >= self.opened + self.answers:
            self.renewed()
            self.answers = 0

    def renewed(self):
        at = datetime.datetime.fromtimestamp(self.now, datetime.timezone.utc).strftime("%Y-%m-%d %H:%M:%S")
        with open(self.diary, "a", encoding="utf-8") as f:
            f.write(f"[{at}Z INFO JobDispatcher] Successfully renew job 1, job is valid till 12/30/2026 1:03:30 PM\n[{at}Z WARN GitHubActionsService] failed\n")

    def open(self):
        self.opened = self.now

    def job(self, program="bin/Runner.Listener"):
        return common.Job(str(self.home / program) if program else None, types.SimpleNamespace(note=self.notes.append))

    def test_nothing_waits_while_github_hears_of_it(self):
        self.renewed()
        job = self.job()
        self.now += job.PATIENCE - 1
        job.rest(self.open)
        self.assertEqual(self.opened, 0)

    def test_the_network_opens_until_github_has_answered(self):
        self.renewed()
        job = self.job()
        self.now += job.PATIENCE + 100
        self.answers, began = 17, self.now
        job.rest(self.open)
        self.assertEqual((self.opened, round(self.now - began), self.notes), (began, 17, []))
        self.opened = 0
        job.rest(self.open)
        self.assertEqual(self.opened, 0, "it has just answered")

    def test_a_machine_that_is_not_heard_goes_on_and_says_so(self):
        self.renewed()
        job = self.job()
        self.now += 300
        began = self.now
        job.rest(self.open)
        self.assertLessEqual(self.now - began, job.WAIT + 2)
        self.assertIn("has not heard from this machine", self.notes[0])

    def test_without_the_diary_the_network_is_open_for_a_while(self):
        for program in (None, "elsewhere/bin/Runner.Listener"):
            self.opened, job = 0, self.job(program)
            self.now += job.PATIENCE + 1
            began = self.now
            job.rest(self.open)
            self.assertEqual(self.opened, began)
            self.assertGreaterEqual(self.now - began, 60)
            self.opened = 0
            job.rest(self.open)
            self.assertEqual((self.opened, self.notes), (0, []))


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
