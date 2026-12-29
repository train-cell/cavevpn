#!/usr/bin/env python3
"""The check that keeps the lab away from this computer's own networks."""
import contextlib
import io
import ipaddress
import json
import unittest
from unittest import mock

import host_guard as guard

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


if __name__ == "__main__":
    unittest.main()
