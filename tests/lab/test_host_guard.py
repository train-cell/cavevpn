#!/usr/bin/env python3
"""The check that keeps the lab away from this computer's own networks."""
import ipaddress
import unittest

import host_guard as guard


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


if __name__ == "__main__":
    unittest.main()
