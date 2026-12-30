#!/usr/bin/env python3
"""The check that keeps the lab away from this computer's own networks."""
import contextlib
import io
import ipaddress
import json
import pathlib
import signal
import sys
import unittest
from unittest import mock

import host_guard as guard

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[2] / "tools" / "lab-gateway"))
import lab  # noqa: E402

# In the form of `ip -json`, shortened.
ADDRESSES = json.dumps([
    {"ifname": "lo", "addr_info": [{"family": "inet", "local": "127.0.0.1", "prefixlen": 8}, {"family": "inet6", "local": "::1", "prefixlen": 128}]},
    {"ifname": "eth0", "addr_info": [{"family": "inet", "local": "192.168.1.5", "prefixlen": 24}, {"family": "inet6", "local": "fe80::1", "prefixlen": 64}]},
    {}, {"ifname": "wlan0", "addr_info": []},
])
ROUTES = json.dumps([
    {"dst": "default", "gateway": "192.168.1.1", "dev": "eth0"}, {"dst": "192.168.1.0/24", "dev": "eth0"},
    {"type": "local", "dst": "192.168.1.5", "dev": "eth0", "table": "local"}, {"type": "unreachable", "dst": "default", "table": "51820"},
])


class HostGuard(unittest.TestCase):
    def collides(self, v4=(), v6=(), r4="", r6="", own=()):
        return bool(guard.check_guard([ipaddress.ip_address(a) for a in v4], [ipaddress.ip_address(a) for a in v6],
                                      r4, r6, [ipaddress.ip_network(o) for o in own]))

    def test_collisions(self):
        self.assertTrue(self.collides(v4=["10.82.3.4"]))
        self.assertTrue(self.collides(v6=["fd82:0:20::1"]))
        self.assertTrue(self.collides(r4="default 192.0.2.1 en0\n10.82.10/24 link#5 bridge1"))
        self.assertTrue(self.collides(r4="10.82 link#5 en0"))
        self.assertTrue(self.collides(r6="fd82:0:10::/64 link#9 utun3"))

    def test_other_networks_are_fine(self):
        self.assertFalse(self.collides(v4=["10.8.2.4", "192.168.1.5"], v6=["fe80::1", "fd82:1::1"]))
        self.assertFalse(self.collides(r4="Destination Gateway\ndefault x\n0/1 utun4\n10 utun4\n10.8.2/24 link#4\n10.8.2.1 link"))
        self.assertFalse(self.collides(r6="default x\nfe80::%lo0/64 y\nfd82:1::/64 z"))

    def test_a_running_lab_is_no_collision(self):
        own = ["10.82.10.0/24", "fd82:0:10::/64"]
        self.assertFalse(self.collides(v4=["10.82.10.0"], r4="10.82.10/24 link#5", r6="fd82:0:10::/64 x", own=own))
        self.assertTrue(self.collides(v4=["10.82.77.1"], own=own))

    def on_linux(self, addresses=ADDRESSES, v4=ROUTES, v6="[]"):
        """The whole check, with the answers of a Linux computer."""
        asked = []

        def run(cmd, **_):
            asked.append(cmd)
            if cmd[0] == "docker":
                raise FileNotFoundError(cmd[0])
            self.assertEqual(tuple(cmd[:2]), ("ip", "-json"), "a fresh Linux has nothing else")
            self.assertIn("show", cmd, "it only ever reads")
            return mock.Mock(stdout=addresses if "address" in cmd else v4 if "-4" in cmd else v6)

        out = io.StringIO()
        with mock.patch.object(guard, "LINUX", True), mock.patch.object(guard.subprocess, "run", run), contextlib.redirect_stdout(out):
            code = guard.main()
        self.assertEqual(len(asked), 4)
        return code, out.getvalue()

    def test_linux_without_net_tools(self):
        self.assertEqual(self.on_linux(), (0, "host guard ok: 2 IPv4 + 2 IPv6 host addrs checked, 0 lab collisions\n"))

    def test_linux_finds_a_collision(self):
        with_route = json.dumps([*json.loads(ROUTES), {"dst": "10.82.10.0/24", "dev": "wg0", "table": "51820"}])
        self.assertIn("route 10.82.10.0/24 collides", self.on_linux(v4=with_route)[1])
        self.assertIn("route fd82:0:10::/64 collides", self.on_linux(v6='[{"dst": "fd82:0:10::/64"}]')[1])
        code, said = self.on_linux(addresses='[{"ifname": "br0", "addr_info": [{"local": "10.82.3.4"}, {"local": "fd82::7"}]}]')
        self.assertEqual(code, 1)
        self.assertIn("10.82.3.4", said)
        self.assertIn("fd82::7", said)

    def test_a_computer_that_cannot_be_read_is_not_fine(self):
        for linux in (True, False):
            out = io.StringIO()
            with mock.patch.object(guard, "LINUX", linux), mock.patch.object(guard.subprocess, "run", side_effect=FileNotFoundError("no such program")), \
                    contextlib.redirect_stdout(out):
                self.assertEqual(guard.main(), 1)
            self.assertIn("cannot be read", out.getvalue())

    def state(self, linux, answers, root=False):
        """How this computer looks, with these answers of its programs."""
        def run(cmd, **_):
            self.assertFalse({"add", "del", "set", "flush", "replace", "-f"} & set(cmd) - ({"-f"} if cmd[0] == "netstat" else set()), "it only ever reads")
            self.assertNotIn("sudo", cmd)
            return mock.Mock(stdout=next(said for asked, said in answers.items() if asked in " ".join(cmd)))

        with mock.patch.object(guard, "LINUX", linux), mock.patch.object(guard.subprocess, "run", run), \
                mock.patch.object(guard.os, "geteuid", lambda: 0 if root else 1000), mock.patch.object(guard.os.path, "exists", lambda _: False):
            return guard.state()

    LINUX_SAYS = {"address": ADDRESSES, "-4 route": ROUTES, "-6 route": "[]", "rule show": '[{"priority": 0, "src": "all", "table": "local"}]', "nft": "table ip nat {\n}\n"}

    def test_what_changes_by_itself_on_linux_is_no_change(self):
        before = self.state(True, self.LINUX_SAYS)
        self.assertEqual(set(before), {"addresses", "routes", "rules", "names", "forwarding"}, "without rights nobody reads the firewall")
        cards = json.loads(ADDRESSES)
        cards[1]["addr_info"] += [{"local": "fe80::77", "prefixlen": 64}, {"local": "2001:db8::5", "prefixlen": 64, "temporary": True}]
        routes = [*json.loads(ROUTES), {"dst": "192.168.1.9", "table": "local", "type": "local"}]
        self.assertEqual(guard.changes(before, self.state(True, {**self.LINUX_SAYS, "address": json.dumps(cards), "-4 route": json.dumps(routes), "-6 route": '[{"dst": "fe80::/64", "dev": "docker0"}]'})), {})

    def test_what_a_lab_leaves_behind_on_linux_is_found(self):
        before = self.state(True, self.LINUX_SAYS, root=True)
        cards = [*json.loads(ADDRESSES), {"ifname": "br-lab", "addr_info": [{"local": "10.83.10.254", "prefixlen": 24}]}]
        for asked, said, part, line in (
            ("address", json.dumps(cards), "addresses", "+ br-lab 10.83.10.254/24"),
            ("-4 route", json.dumps(json.loads(ROUTES)[1:]), "routes", "- dst default gateway 192.168.1.1 dev eth0"),
            ("rule show", "[]", "rules", '- {"priority": 0, "src": "all", "table": "local"}'),
            ("nft", "table ip nat {\n}\ntable inet lab {\n}\n", "firewall", "+ table inet lab {"),
        ):
            with self.subTest(part):
                self.assertEqual(guard.changes(before, self.state(True, {**self.LINUX_SAYS, asked: said}, root=True)), {part: [line]})
        self.assertIn("firewall", guard.changes(before, self.state(True, self.LINUX_SAYS)), "not looking is not the same as finding nothing")

    MAC_SAYS = {
        "ifconfig": "lo0: flags=8049<UP> mtu 16384\n\tinet 127.0.0.1 netmask 0xff000000\nen0: flags=8863<UP> mtu 1500\n\tinet6 fe80::1%en0 prefixlen 64 secured scopeid 0x4\n\tinet 192.168.1.5 netmask 0xffffff00 broadcast 192.168.1.255\n",
        "-f inet6": "Destination Gateway Flags Netif Expire\ndefault fe80::9%en0 UGcg en0\nff00::/8 ::1 UmCI lo0\n",
        "-f inet": "Routing tables\n\nInternet:\nDestination Gateway Flags Netif Expire\ndefault 192.168.1.1 UGScg en0\n192.168.1.1 0:0:5e:0:1:1 UHLWIir en0 1197\n",
        "scutil": "resolver #1\n  nameserver[0] : 192.168.1.1\n  flags    : Request A records\n",
    }

    def test_a_mac(self):
        before = self.state(False, self.MAC_SAYS)
        self.assertEqual(before, {"addresses": ["en0 192.168.1.5 netmask 0xffffff00", "lo0 127.0.0.1 netmask 0xff000000"],
                                  "routes": ["default via 192.168.1.1 on en0", "default via fe80::9%en0 on en0"], "names": ["nameserver[0] : 192.168.1.1"]})
        later = {**self.MAC_SAYS, "-f inet": self.MAC_SAYS["-f inet"].replace("1197", "20") + "192.168.1.7 0:0:5e:0:1:2 UHLWI en0 900\n"}
        self.assertEqual(guard.changes(before, self.state(False, later)), {})
        later = {**self.MAC_SAYS, "-f inet": self.MAC_SAYS["-f inet"] + "10.83.10/24 link#22 UC bridge101\n", "scutil": ""}
        self.assertEqual(guard.changes(before, self.state(False, later)), {"routes": ["+ 10.83.10/24 via link#22 on bridge101"], "names": ["- nameserver[0] : 192.168.1.1"]})


class Borrowed(unittest.TestCase):
    """The lab gives this computer back. No container runs for this."""

    def setUp(self):
        self.now, self.done = {"routes": ["default"]}, []
        for a, f in (("state", lambda: {k: list(v) for k, v in self.now.items()}),):
            p = mock.patch.object(guard, a, f)
            p.start()
            self.addCleanup(p.stop)
        self.lab = mock.Mock(left=lambda: [], down=lambda: self.done.append("down"))

    def test_any_way_it_ends_the_lab_goes_down(self):
        for n in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(n.name):
                was, self.done = signal.getsignal(n), []
                with self.assertRaises(KeyboardInterrupt), lab.borrowed(self.lab, lambda: False):
                    self.done.append("up")
                    signal.raise_signal(n)
                    self.done.append("not reached")
                self.assertEqual(self.done, ["down", "up", "down"])
                self.assertIs(signal.getsignal(n), was)

    def test_a_second_signal_does_not_stop_the_end(self):
        def down():
            if self.done:
                signal.raise_signal(signal.SIGINT)
                signal.raise_signal(signal.SIGTERM)
            self.done.append("down")
        self.lab.down = down
        with self.assertRaises(KeyboardInterrupt), lab.borrowed(self.lab, lambda: False):
            signal.raise_signal(signal.SIGTERM)
        self.assertEqual(self.done, ["down", "down"])

    def test_it_tells_what_is_different(self):
        with lab.borrowed(self.lab, lambda: False, patience=0) as different:
            self.now["routes"].append("10.83.10.0/24")
            self.lab.left = lambda: ["cvgw-lan"]
        self.assertEqual(different, {"routes": ["+ 10.83.10.0/24"], "the lab": ["cvgw-lan"]})
        with lab.borrowed(self.lab, lambda: False, patience=0) as different:
            self.lab.left = lambda: []
        self.assertEqual(different, {})

    def test_somebody_who_wants_to_keep_it_keeps_it(self):
        with lab.borrowed(self.lab, lambda: True):
            self.done.clear()
        self.assertEqual(self.done, [])


if __name__ == "__main__":
    unittest.main()
