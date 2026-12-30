#!/usr/bin/env python3
"""Host guard: verify that lab IPv4 & IPv6 subnets never collide with
any host interface address or host routing table entry.

Run automatically before every `lab-up`. Exits non-zero on any collision.
Never modifies any host network configuration (strictly read-only).

It also remembers how the network of this computer looks, so that a lab can
tell afterwards whether it left everything as it was.
"""
import ipaddress
import json
import os
import pathlib
import re
import subprocess
import sys

# The lab uses three small networks. The two ranges around them are reserved for
# it as a whole, so a later network cannot collide either.
LAB_V4_NETS = [ipaddress.ip_network("10.82.0.0/16")]
LAB_V6_NETS = [ipaddress.ip_network("fd82::/32")]
LAB_LABEL = "io.github.train-cell.cavevpn=true"
LINUX = sys.platform == "linux"


def says(*cmd, check=False):
    return subprocess.run(cmd, capture_output=True, text=True, check=check).stdout


def host_addrs():
    if LINUX:
        return ip_addresses(says("ip", "-json", "address", "show", check=True))
    out = says("ifconfig")
    v4 = [ipaddress.IPv4Address(m) for m in re.findall(r"\binet (\d+\.\d+\.\d+\.\d+)\b", out)]
    v6 = []
    for m in re.findall(r"\binet6 ([0-9a-fA-F:]+)(?:%\S+)?\b", out):
        try:
            v6.append(ipaddress.IPv6Address(m))
        except ValueError:
            pass
    return v4, v6


def host_routes():
    if LINUX:
        # Every table, because a VPN keeps its routes in one of its own.
        return tuple(ip_routes(says("ip", "-json", family, "route", "show", "table", "all", check=True)) for family in ("-4", "-6"))
    return says("netstat", "-rn", "-f", "inet"), says("netstat", "-rn", "-f", "inet6")


def ip_addresses(text):
    """What `ip -json address` says. A fresh Linux has no ifconfig."""
    found = [ipaddress.ip_address(a["local"]) for card in json.loads(text or "[]")
             for a in card.get("addr_info", []) if "local" in a]
    return [a for a in found if a.version == 4], [a for a in found if a.version == 6]


def ip_routes(text):
    """What `ip -json route` says, with one destination in a line, as netstat has it."""
    return "\n".join(r["dst"] for r in json.loads(text or "[]") if "dst" in r)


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


def passing(address):
    """Addresses that come and go without anybody changing something."""
    return address.partition("%")[0].partition("/")[0].lower().startswith(("fe8", "fe9", "fea", "feb", "ff"))


def state():
    """The network of this computer, each part as lines. It only reads. What
    changes by itself is left out: temporary and link-local addresses, and what
    the computer knows about its neighbours."""
    if not LINUX:
        found = {"addresses": set(), "routes": set()}
        card = ""
        for line in says("ifconfig", check=True).splitlines():
            cols = line.split()
            if not line[:1].isspace():
                card = line.partition(":")[0]
            elif cols[0] in ("inet", "inet6") and "temporary" not in cols and not passing(cols[1]):
                found["addresses"].add(f"{card} {' '.join(cols[1:4])}")
        for family in ("inet", "inet6"):
            for cols in map(str.split, says("netstat", "-rn", "-f", family, check=True).splitlines()):
                # L and W are neighbours, m is for groups of computers.
                if len(cols) > 3 and cols[0] != "Destination" and not set(cols[2]) & set("LWm") and not passing(cols[0]):
                    found["routes"].add(f"{cols[0]} via {cols[1]} on {cols[3]}")
        found["names"] = {line.strip() for line in says("scutil", "--dns", check=True).splitlines() if re.search(r"nameserver|domain", line)}
        return {part: sorted(lines) for part, lines in found.items()}
    read = lambda *cmd: json.loads(says("ip", "-json", *cmd, check=True) or "[]")
    found = {
        "addresses": {f"{card['ifname']} {a['local']}/{a['prefixlen']}" for card in read("address", "show")
                      for a in card.get("addr_info", []) if "local" in a and not a.get("temporary") and not passing(a["local"])},
        "routes": {" ".join(f"{k} {r[k]}" for k in ("type", "dst", "gateway", "dev", "table", "metric") if k in r)
                   for family in ("-4", "-6") for r in read(family, "route", "show", "table", "all")
                   if r.get("table") != "local" and not passing(r.get("dst", ""))},
        "rules": {json.dumps(r, sort_keys=True) for family in ("-4", "-6") for r in read(family, "rule", "show")},
    }
    for part, files in (("names", ["/etc/resolv.conf"]), ("forwarding", ["/proc/sys/net/ipv4/ip_forward", "/proc/sys/net/ipv6/conf/all/forwarding"])):
        found[part] = {f"{file}: {line}" for file in files for line in (pathlib.Path(file).read_text().splitlines() if os.path.exists(file) else ["is not there"])}
    # Only root may read it, and nobody becomes root for this.
    if os.geteuid() == 0:
        found["firewall"] = set(says("nft", "-s", "list", "ruleset", check=True).splitlines())
    return {part: sorted(lines) for part, lines in found.items()}


def changes(before, after):
    """What is different, by part. A part that can no longer be read is, too."""
    found = {}
    for part in sorted({*before, *after}):
        was, now = set(before.get(part, ["cannot be read"])), set(after.get(part, ["cannot be read"]))
        if was != now:
            found[part] = [*(f"- {x}" for x in sorted(was - now)), *(f"+ {x}" for x in sorted(now - was))]
    return found


def main():
    try:
        v4, v6 = host_addrs()
        r4, r6 = host_routes()
    except (OSError, ValueError, subprocess.SubprocessError) as e:
        # Not looking is not the same as finding nothing.
        print(f"HOST GUARD FAIL\n - the networks of this computer cannot be read: {e}")
        return 1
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
