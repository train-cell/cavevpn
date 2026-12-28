#!/usr/bin/env python3
"""Host guard (P00-06): verify that lab IPv4 & IPv6 subnets never collide with
any host interface address or host routing table entry.

Run automatically before every `lab-up`. Exits non-zero on any collision.
Never modifies any host network configuration (strictly read-only).
"""
import ipaddress
import re
import subprocess
import sys

LAB_V4_NETS = [
    ipaddress.ip_network("10.77.10.0/24"),
    ipaddress.ip_network("10.77.20.0/24"),
    ipaddress.ip_network("10.77.99.0/24"),
    ipaddress.ip_network("10.77.100.0/24"),
    ipaddress.ip_network("10.77.200.0/24"),
    ipaddress.ip_network("10.77.201.0/24"),
]

LAB_V6_NETS = [
    ipaddress.ip_network("fd77:10::/64"),
    ipaddress.ip_network("fd77:20::/64"),
    ipaddress.ip_network("fd77:99::/64"),
    ipaddress.ip_network("fd77:100::/64"),
    ipaddress.ip_network("fd77:200::/64"),
    ipaddress.ip_network("fd77:201::/64"),
]


def host_addrs():
    out = subprocess.run(["ifconfig"], capture_output=True, text=True).stdout
    v4 = [ipaddress.IPv4Address(m) for m in re.findall(r"\binet (\d+\.\d+\.\d+\.\d+)\b", out)]
    v6 = []
    for m in re.findall(r"\binet6 ([0-9a-fA-F:]+)(?:%\S+)?\b", out):
        try:
            v6.append(ipaddress.IPv6Address(m))
        except ValueError:
            pass
    return v4, v6


def host_routes():
    r4 = subprocess.run(["netstat", "-rn", "-f", "inet"], capture_output=True, text=True).stdout
    r6 = subprocess.run(["netstat", "-rn", "-f", "inet6"], capture_output=True, text=True).stdout
    return r4, r6


def check_guard(v4_addrs, v6_addrs, routes_v4, routes_v6):
    bad = []
    for n in LAB_V4_NETS:
        for a in v4_addrs:
            if a in n:
                bad.append(f"host IPv4 {a} inside lab subnet {n}")
        prefix = str(n.network_address).rsplit(".", 1)[0] + "."
        for line in routes_v4.splitlines():
            cols = line.split()
            if cols and (cols[0] == str(n) or cols[0].startswith(prefix)):
                bad.append(f"host IPv4 route {cols[0]} collides with lab {n}")
    for n in LAB_V6_NETS:
        for a in v6_addrs:
            if a in n:
                bad.append(f"host IPv6 {a} inside lab subnet {n}")
        prefix = str(n.network_address).rstrip(":")
        for line in routes_v6.splitlines():
            cols = line.split()
            if cols and cols[0].lower().startswith(prefix.lower()):
                bad.append(f"host IPv6 route {cols[0]} collides with lab {n}")
    return bad


def main():
    v4, v6 = host_addrs()
    r4, r6 = host_routes()
    bad = check_guard(v4, v6, r4, r6)
    if bad:
        print("HOST GUARD FAIL")
        for b in bad:
            print(" -", b)
        return 1
    print(f"host guard ok: {len(v4)} IPv4 + {len(v6)} IPv6 host addrs checked, 0 lab collisions")
    return 0


if __name__ == "__main__":
    sys.exit(main())
