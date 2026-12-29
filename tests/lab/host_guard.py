#!/usr/bin/env python3
"""Host guard: verify that lab IPv4 & IPv6 subnets never collide with
any host interface address or host routing table entry.

Run automatically before every `lab-up`. Exits non-zero on any collision.
Never modifies any host network configuration (strictly read-only).
"""
import ipaddress
import json
import re
import subprocess
import sys

# The lab uses three small networks. The two ranges around them are reserved for
# it as a whole, so a later network cannot collide either.
LAB_V4_NETS = [ipaddress.ip_network("10.82.0.0/16")]
LAB_V6_NETS = [ipaddress.ip_network("fd82::/32")]
LAB_LABEL = "io.github.train-cell.cavevpn=true"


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


def route_network(text, version):
    """Reads a destination the way netstat prints it: 10.82.10/24, 10.82, fd82::/32."""
    dest, _, bits = text.split("%")[0].partition("/")
    try:
        if version == 4:
            parts = dest.split(".")
            if not all(p.isdigit() for p in parts):
                return None
            full = ".".join(parts + ["0"] * (4 - len(parts)))
            return ipaddress.ip_network(f"{full}/{bits or 8 * len(parts)}", strict=False)
        return ipaddress.ip_network(f"{dest}/{bits or 128}", strict=False)
    except ValueError:
        return None


def running_lab():
    """Subnets of a lab that is already up. Docker may show them on this computer."""
    try:
        ids = subprocess.run(["docker", "network", "ls", "-q", "--filter", "label=" + LAB_LABEL],
                             capture_output=True, text=True, timeout=20).stdout.split()
        if not ids:
            return []
        found = json.loads(subprocess.run(["docker", "network", "inspect", *ids],
                                          capture_output=True, text=True, timeout=20).stdout)
    except (OSError, ValueError, subprocess.SubprocessError):
        return []
    return [ipaddress.ip_network(c["Subnet"]) for n in found for c in n["IPAM"]["Config"]]


def check_guard(v4_addrs, v6_addrs, routes_v4, routes_v6, own=()):
    bad = []
    for version, nets, addrs, routes in ((4, LAB_V4_NETS, v4_addrs, routes_v4), (6, LAB_V6_NETS, v6_addrs, routes_v6)):
        for n in nets:
            mine = [o for o in own if o.version == version]
            bad += [f"host IPv{version} {a} inside lab subnet {n}" for a in addrs
                    if a in n and not any(a in o for o in mine)]
            for line in routes.splitlines():
                cols = line.split()
                r = route_network(cols[0], version) if cols else None
                # Wider routes such as a default route are no collision.
                if r is not None and r.subnet_of(n) and not any(r.subnet_of(o) for o in mine):
                    bad.append(f"host IPv{version} route {cols[0]} collides with lab {n}")
    return bad


def main():
    v4, v6 = host_addrs()
    r4, r6 = host_routes()
    bad = check_guard(v4, v6, r4, r6, running_lab())
    if bad:
        print("HOST GUARD FAIL")
        for b in bad:
            print(" -", b)
        return 1
    print(f"host guard ok: {len(v4)} IPv4 + {len(v6)} IPv6 host addrs checked, 0 lab collisions")
    return 0


if __name__ == "__main__":
    sys.exit(main())
