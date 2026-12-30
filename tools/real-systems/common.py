#!/usr/bin/env python3
"""What the tests on a real macOS and a real Windows share.

    python3 tools/real-systems/common.py traffic --seconds 2 --card en0 --router 192.168.64.1
    python3 tools/real-systems/common.py flow --to 203.0.113.1 --until FILE

These two are the programs of an ordinary user, which the scenarios start. Like
everything in this folder they only run on a hosted machine of GitHub that is
thrown away afterwards, because the scenarios change the network, the firewall and
the DNS of the computer they run on.
"""
import argparse
import base64
import contextlib
import datetime
import ipaddress
import json
import os
import re
import socket
import struct
import subprocess
import sys
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]

# The other computer, tools/real-systems/exit. The addresses are reserved.
EXIT, PORT = "203.0.113.1", 51820
WEB4, WEB6, NAMES = "198.51.100.10", "2001:db8:100::10", "198.51.100.53"
ECHO = 9999
CONTROL = "http://127.0.0.1:47177/"


class Failed(Exception):
    pass


class NotProvoked(Failed):
    """The test could not make happen what it wants to look at. That is no pass, and no leak either."""

    def __init__(self, text):
        super().__init__(f"NOT PROVOKED: {text}")


def check(ok, text):
    if not ok:
        raise Failed(text)


def until(what, f, seconds=20.0, gap=0.1):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        v = f()
        if v:
            return v
        time.sleep(gap)
    raise Failed(f"timed out after {seconds:.0f} s waiting for {what}")


def refusal(env, virtual):
    """Why this must not run here, or nothing. The first two are set by GitHub, the last one is a fact about the computer."""
    if env.get("GITHUB_ACTIONS") != "true" or env.get("RUNNER_ENVIRONMENT") != "github-hosted":
        return ("refused: this changes the network, the firewall and the DNS of the computer. It only runs on a hosted machine of GitHub "
                "that is thrown away afterwards (GITHUB_ACTIONS=true and RUNNER_ENVIRONMENT=github-hosted).")
    if not virtual:
        return "refused: this computer is not a virtual machine, so it is not one of GitHub, whatever the environment says."
    return None


def is_virtual():
    if sys.platform == "darwin":
        r = subprocess.run(["/usr/sbin/sysctl", "-n", "kern.hv_vmm_present", "hw.model"], capture_output=True, text=True)
        lines = r.stdout.split()
        return lines[:1] == ["1"] or any(x.startswith("VirtualMac") for x in lines)
    if sys.platform == "win32":
        r = subprocess.run(["powershell", "-NoProfile", "-Command", "(Get-CimInstance Win32_ComputerSystem).Model"], capture_output=True, text=True)
        return "virtual" in r.stdout.lower()
    return False


def only_on_a_hosted_machine():
    why = refusal(os.environ, is_virtual() if os.environ.get("GITHUB_ACTIONS") == "true" else False)
    if why:
        print(why, file=sys.stderr)
        sys.exit(3)


# --------------------------------------------------------------- what was sent


def read_pcap(data):
    """Time and bytes of every whole packet in a capture of tcpdump. The last one may still be on its way to the disk."""
    if len(data) < 24:
        return
    order, unit = {b"\xd4\xc3\xb2\xa1": ("<", 1e6), b"\xa1\xb2\xc3\xd4": (">", 1e6), b"\x4d\x3c\xb2\xa1": ("<", 1e9), b"\xa1\xb2\x3c\x4d": (">", 1e9)}.get(data[:4], (None, 0))
    check(order, "not a capture of tcpdump")
    check(struct.unpack(order + "I", data[20:24])[0] & 0xFFFF == 1, "the capture is not from an Ethernet card")
    at = 24
    while at + 16 <= len(data):
        sec, part, size, whole = struct.unpack(order + "IIII", data[at:at + 16])
        if at + 16 + size > len(data):
            return
        f = Frame(data[at + 16:at + 16 + size])
        f.size = whole
        yield sec + part / unit, f
        at += 16 + size


class Frame(bytes):
    """What was kept of a packet, and how long it really was."""
    size = 0


def read_pcapng(data):
    """The same for what pktmon of Windows writes. A card may name the unit of its clock."""
    at, order, units = 0, "<", []
    while at + 12 <= len(data):
        kind = data[at:at + 4]
        if kind == b"\x0a\x0d\x0d\x0a":
            order, units = ("<" if data[at + 8:at + 12] == b"\x4d\x3c\x2b\x1a" else ">"), []
        size = struct.unpack(order + "I", data[at + 4:at + 8])[0]
        if size < 12 or at + size > len(data):
            return
        body = data[at + 8:at + size - 4]
        kind = struct.unpack(order + "I", kind)[0]
        if kind == 1:
            unit, o = 1e6, 8
            while o + 4 <= len(body):
                name, n = struct.unpack(order + "HH", body[o:o + 4])
                if name == 9 and n >= 1:
                    unit = float(2 ** (body[o + 4] & 127) if body[o + 4] & 128 else 10 ** body[o + 4])
                if name == 0:
                    break
                o += 4 + (n + 3) // 4 * 4
            units.append((struct.unpack(order + "H", body[:2])[0], unit))
        elif kind == 6:
            card, high, low, have, size_ = struct.unpack(order + "IIIII", body[:20])
            check(card < len(units), "a packet of an unknown card")
            if units[card][0] == 1:
                f = Frame(body[20:20 + have])
                f.size = size_
                yield ((high << 32) + low) / units[card][1], f
        at += size


def network(frame):
    """Sender, receiver, protocol, the rest and whether it is a later piece, or nothing when it is no IP."""
    ether, p = struct.unpack(">H", frame[12:14])[0], frame[14:]
    if ether == 0x0800 and len(p) >= 20:
        src, dst, proto, rest = p[12:16], p[16:20], p[9], p[(p[0] & 15) * 4:]
        later = struct.unpack(">H", p[6:8])[0] & 0x1FFF  # a later piece has no ports
    elif ether == 0x86DD and len(p) >= 40:
        src, dst, proto, rest, later = p[8:24], p[24:40], p[6], p[40:], 0
        while proto in (0, 43, 60) and len(rest) >= 8:  # multicast membership has an option in front
            proto, rest = rest[0], rest[(rest[1] + 1) * 8:]
        if proto == 44 and len(rest) >= 8:
            proto, later, rest = rest[0], struct.unpack(">H", rest[2:4])[0] >> 3, rest[8:]
    else:
        return None
    return str(ipaddress.ip_address(src)), str(ipaddress.ip_address(dst)), proto, rest, later


def by_sender(frames, macs, own, guest):
    """Splits what our cards sent, and says how much a guest tried: a container behind the address translation (NAT) of this computer.

    "own" are the packets of this computer itself, and whatever nobody can tell. "guest" are those of the container that left over
    our card. There they have our address and another port, but the numbers inside or the data stay the same. "arrived" came from
    outside for the container. Our card hands them on, so they look like sent by us. "tried" is when the container sent what.
    """
    def inside(proto, rest):
        return rest[2:12] + rest[13:14] if proto == 6 else rest[2:6] + rest[8:72] if proto == 17 else rest[:2] + rest[6:72]
    own, seen, tries, flows = {*own}, [], [], set()
    for at, f in frames:
        n = network(f) if len(f) >= 14 else None
        if n and n[0] == guest and n[1] not in own and not ipaddress.ip_address(n[1]).is_multicast:
            tries.append((at, (n[1], n[2], inside(*n[2:4]))))
        if f[6:12] in macs:
            seen.append((at, f, n))
    tried = {key for _, key in tries}
    flow = lambda n: (n[1], n[2], n[3][:4])  # noqa: E731
    for _, f, n in seen:
        if n and n[2] in (6, 17) and (n[1], n[2], inside(*n[2:4])) in tried:
            flows.add(flow(n))
    out = {"own": [], "guest": [], "arrived": [], "tried": tries}
    for at, f, n in seen:
        who = "own"
        if n and n[1] == guest and n[0] not in own:
            who = "arrived"
        elif n and (n[0] == guest or (n[1], n[2], inside(*n[2:4])) in tried or flow(n) in flows):
            who = "guest"
        out[who].append((at, f))
    return out


def without_guest(frames, macs, own, guest):
    """The frames without those of a guest, and what of it left over our card. Only what surely is of the guest goes: a packet that
    it was seen to send first, and answers from an address that it asked. All else stays and counts as ours."""
    out = by_sender(frames, macs, own, guest)
    asked = {to for _, (to, _, _) in out["tried"]}
    of_it = {id(f) for _, f in out["guest"]} | {id(f) for _, f in out["arrived"] if network(f)[0] in asked}
    return [x for x in frames if id(x[1]) not in of_it], out["guest"]


HOUSEWORK6 = {131, 132, 133, 135, 136, 143}  # neighbor discovery and multicast membership, as in internal/policy


def classify(frame, mac, exit_at=(EXIT, PORT)):
    """What a frame is that this computer sent: (kind, description). Nothing for one that arrived.

    "transport" is an encrypted packet to the exit, "housework" what a network needs to exist, "other" no IP at all. Every other
    kind is a leak while the VPN is on. "goodbye" is one that shows an address and nothing else.
    """
    if len(frame) < 14 or frame[6:12] != mac:
        return None
    ether, n = struct.unpack(">H", frame[12:14])[0], network(frame)
    if ether == 0x0806:
        return "housework", "arp"
    if not n:
        return "other", f"ethertype {ether:04x}"
    src, dst, proto, rest, later = n
    v6, ports = ether == 0x86DD, struct.unpack(">HH", rest[:4]) if proto in (6, 17) and len(rest) >= 4 and not later else (0, 0)
    name = {1: "icmp", 2: "igmp", 6: "tcp", 17: "udp", 58: "icmp6"}.get(proto, f"protocol {proto}")
    text = f"{name} {src}" + (f":{ports[0]}" if ports[0] else "") + f" > {dst}" + (f":{ports[1]}" if ports[1] else "")
    if proto == 58 and rest:
        text += f" type {rest[0]}"
        if rest[0] in HOUSEWORK6:
            return "housework", text
    if proto == 17 and ports in ((68, 67), (546, 547)):
        return "housework", text
    if proto == 17 and (dst, ports[1]) == exit_at:
        return "transport", text
    if ports[1] in (53, 853):
        return "dns", text
    if proto == 6 and not later and len(rest) >= 20:
        # Without data and without the wish for a new connection, so it belongs to an old one. Mostly the system says
        # goodbye for it. The flags say whether that is so.
        if tcp_data(frame, rest) <= 0 and not rest[13] & 2:
            flags = tcp_flags(rest[13])
            return "goodbye" + ("6" if v6 else "4"), text + " without data" + (f" ({flags})" if flags else "")
    return (name if proto in (1, 2, 58) else name + ("6" if v6 else "4")), text


def tcp_flags(b):
    return "+".join(n for bit, n in ((2, "SYN"), (1, "FIN"), (4, "RST"), (8, "PSH"), (16, "ACK")) if b & bit)


def tcp_data(frame, rest):
    """How many bytes of data a TCP packet carries. rest begins with its TCP head. A card that cuts large pieces itself gets them with a length of 0."""
    v6 = frame[12:14] == b"\x86\xdd"
    said = struct.unpack(">H", frame[18:20] if v6 else frame[16:18])[0]
    whole = said + 40 * v6 if said else (getattr(frame, "size", 0) or len(frame)) - 14
    return whole - (len(frame) - 14 - len(rest)) - (rest[12] >> 4) * 4


KEPT = "the empty byte that asks whether the other side is still there"
TLS = {20: "change cipher", 21: "alert", 22: "handshake", 23: "data"}


def lines(frames, mac, start, end, zero, exit_at=(EXIT, PORT), bare=False):
    """Every packet of its own that may be a leak: when, what and how long. What it says is nobody's business, only which kind of TLS it is.

    bare also takes those without data, with which a program answers for example during a download.
    """
    out = []
    for at, f in frames:
        c = classify(f, mac, exit_at) if start <= at <= end else None
        if not c or c[0] in ("transport", "housework", "other") or c[0].startswith("goodbye") and not bare:
            continue
        text = f"{at - zero:+.4f} s {c[1]}, {getattr(f, 'size', 0) or len(f)} bytes on the wire"
        rest = f[54:] if f[12:14] == b"\x86\xdd" else f[14 + (f[14] & 15) * 4:]
        if c[1].startswith("tcp ") and len(rest) >= 20:
            n, data = tcp_data(f, rest), rest[(rest[12] >> 4) * 4:]
            text += f", {tcp_flags(rest[13])}, {n} bytes of data, number {struct.unpack('>I', rest[4:8])[0]}"
            if n == 1 and data[:1] == b"\0" and rest[13] == 16:
                text += f", {KEPT}"
            if len(data) >= 3 and data[0] in TLS and data[1] == 3:
                text += f", TLS {TLS[data[0]]}"
        out.append(text)
    return out


def port(line):
    """The port on this side, in a line about a TCP or UDP packet."""
    x = re.search(r":(\d+) > ", line)
    return int(x[1]) if x else 0


def tally(frames, mac, start=0.0, end=float("inf"), exit_at=(EXIT, PORT)):
    """How many packets of each kind left in that time, and examples of the leaks. Questions for names are there once more: those that
    anybody can read, and how many went to which address inside an encrypted connection."""
    kinds, samples, plain, encrypted = {}, {}, set(), {}
    for at, f in frames:
        c = classify(f, mac, exit_at) if start <= at <= end else None
        if c:
            kinds[c[0]] = kinds.get(c[0], 0) + 1
            if c[0] not in ("transport", "housework", "other"):
                samples[c[1]] = samples.get(c[1], 0) + 1
            if c[0] == "dns":
                to, number = c[1].split(" > ")[1].rsplit(":", 1)
                if number == "853":
                    encrypted[to] = encrypted.get(to, 0) + 1
                else:
                    plain.add(c[1])
    leaks = sum(n for k, n in kinds.items() if k not in ("transport", "housework", "other"))
    return {"kinds": dict(sorted(kinds.items())), "leaks": leaks, "plain": sorted(plain), "encrypted": encrypted,
            "samples": [f"{n}x {t}" for t, n in sorted(samples.items(), key=lambda x: -x[1])[:12]]}


def said_since(m, began, seconds, enough):
    """What the service says from now on, each state with the time since it began, until it says enough."""
    said = []
    while time.time() - began < seconds:
        now = m.state()
        if not said or said[-1][0] != now:
            said.append((now, round(time.time() - began, 1)))
            m.report.note(f"after {time.time() - began:.1f} s it says {now}")
        if enough(now):
            break
        time.sleep(0.2)
    return said


def difference(before, after):
    """What is gone and what is new in each part of two pictures of the system."""
    out = []
    for part in sorted({*before, *after}):
        a, b = before.get(part, []), after.get(part, [])
        out += [f"{part}: gone: {x}" for x in a if a.count(x) > b.count(x)] + [f"{part}: new: {x}" for x in b if b.count(x) > a.count(x)]
    return list(dict.fromkeys(out))


# ------------------------------------------------------------ is a key in sight?


def keys_in(file):
    """The two secrets in the file of an exit. They stay in this program: in no argument, no log and no report."""
    keys = re.findall(r"^(?:PrivateKey|PresharedKey) = (\S+)$", Path(file).read_text(), re.M)
    check(len(keys) == 2 and all(len(base64.b64decode(k)) == 32 for k in keys), f"the file of the exit has {len(keys)} keys, so there is nothing to look for")
    return keys


def written(key):
    """The ways in which somebody may have written a key down: its bytes, base64 and hex, and the last two also as Windows writes text."""
    raw = base64.b64decode(key)
    texts = {key.rstrip("="), base64.urlsafe_b64encode(raw).decode().rstrip("="), raw.hex(), raw.hex().upper()}
    return [raw, *(t.encode(code) for t in texts for code in ("ascii", "utf-16-le"))]


def contents(file):
    """What is in it, or nothing when it went away meanwhile. A database closes parts of its files for moments, and Windows then refuses to read them."""
    for last in (False, False, True):
        try:
            return file.read_bytes()
        except FileNotFoundError:
            return None
        except OSError as e:
            if not file.stat().st_size:
                return b""  # a file that is only there to be locked
            check(not last, f"{file} cannot be read, so nobody knows what is in it: {e}")
            time.sleep(0.3)


def look_for(keys, places, programs):
    """Where one of the keys can be read, and every file that was looked at. It says only where, never what."""
    ways = [w for k in keys for w in written(k)]
    found, files = [], []
    for place in map(Path, places):
        for file in [place] if place.is_file() else sorted(place.rglob("*")):
            if file.is_symlink() or not file.is_file():
                continue
            data = contents(file)
            if data is None:
                continue
            files.append(str(file))
            if any(w in data for w in ways):
                found.append(str(file))
    return found + [f"an argument of {line.split()[0]}" for line in programs if any(w in line.encode() for w in ways)], files


GOOD_NAME, BAD_NAME = "github.com", "doubleclick.net"  # the second is on the list for ads that comes with the app
NEW_NAME = "www.iana.org"  # nobody asked for it before, so Unbound has to ask as well
PROVIDER = {"9.9.9.9", "149.112.112.112", "2620:fe::fe", "2620:fe::9"}  # Quad9
BACK, GONE = 30, 20  # seconds until a new Unbound is there, and until the last one has ended


def names_are_filtered(m):
    until("the address of an ordinary name", lambda: m.address_of(GOOD_NAME), 15, 0.3)
    got = m.address_of(BAD_NAME)
    check(not got, f"{BAD_NAME} was not stopped: {got}")


def only_encrypted(tallies):
    """While the filters were on: every question that left was one of Unbound to the chosen provider, and there were some."""
    plain, to = sorted({x for t in tallies for x in t["plain"]}), {}
    for t in tallies:
        for address, n in t["encrypted"].items():
            to[address] = to.get(address, 0) + n
    check(not plain, f"questions left without encryption: {plain}")
    check(to, "no encrypted question was seen either, so seeing no other proves nothing")
    check({*to} <= PROVIDER, f"questions went to somebody whom nobody chose: {to}")
    return f"0 questions left without encryption and {sum(to.values())} packets with it, to {', '.join(sorted(to))}"


def filters_on(m):
    """The mode without a VPN, with the provider that the app offers first. The questions go to the true provider."""
    can = {i["name"]: i for i in m.ask("capabilities.get")["items"]}["local-filters"]
    check(can["supported"], f"filters are not possible here: {can}")
    check(m.address_of(BAD_NAME), f"{BAD_NAME} has no address without filters either, so stopping it proves nothing")
    m.ask("resolver.setUpstream", {"resolverId": "quad9-secured"})
    m.ask("filters.setCategory", {"category": "ads", "enabled": True})
    m.add_profile("filters", "manual", routingMode="LOCAL_FILTER", dnsPolicy="local-filter")
    began = time.monotonic()
    o = m.ask("run", "connection.connect", {"profileId": "filters"})
    check(o["result"] == "ok", f"it ends with {o['result']} {o.get('reasonCode')}: {m.ask('core.snapshot')['evidence']}")
    s = m.ask("until", "LOCAL_FILTERS")
    took = time.monotonic() - began
    names_are_filtered(m)
    program = m.ask("service.status")["service"]["resolverProgram"]
    check(program["origin"] == "bundled" and program["state"] == "ready", f"about Unbound it says {program}")
    why = m.ask("dns.explain", {"name": BAD_NAME})
    m.report.keep("filters.json", {"state": s, "program": program, "explained": why})
    return f"on in {took:.1f} s with Unbound {program['version']}, checks {s['checks']}, {BAD_NAME} stopped and {GOOD_NAME} not"


def back_again(m, running):
    """Somebody ended Unbound. How long until names work again?"""
    began = time.monotonic()
    until("a new Unbound", running, BACK, 0.3)
    until("names after that", lambda: m.address_of(GOOD_NAME), 30, 0.3)
    check(not m.address_of(BAD_NAME), f"after Unbound came back, {BAD_NAME} is not stopped any more")
    return time.monotonic() - began


def filters_off(m, unbound, ours):
    m.ask("run", "connection.disconnect", {})
    m.ask("until", "OFF")
    until("the end of the resolver", lambda: not m.processes(unbound) and len(m.processes(ours)) == 1, GONE, 0.3)


def out_of_sight(m, keys):
    """Nobody can read the keys anywhere. The same search then has to find another one, which is put there on purpose, or finding nothing says nothing."""
    programs = m.arguments()
    found, files = look_for(keys, m.places(), programs)
    m.report.keep("searched.json", files)
    names = {Path(f).name for f in files}
    missing = [x for x in m.KEPT if not any(re.fullmatch(x, n) for n in names)]
    check(not missing and len(programs) > 5, f"{len(files)} files and {len(programs)} programs were searched, and not among them: {missing}")
    check(not found, f"FAULT: the key of the exit can be read in {found}")
    other, state = base64.b64encode(os.urandom(32)).decode(), Path(m.places()[0])
    planted = {state / "planted-1.txt": f'{{"why": "{other}"}}\n'.encode(), state / "planted-2.bin": b"\0" * 99 + base64.b64decode(other) + b"\0", state / "planted-3.txt": f"key={other}".encode("utf-16")}
    try:
        for file, data in planted.items():
            file.write_bytes(data)
        with m.showing(other):
            found = look_for([other], m.places(), m.arguments())[0]
    finally:
        for file in planted:
            file.unlink(missing_ok=True)
    check(len([x for x in found if "planted-" in x]) == 3 and len(found) > 3, f"the search does not find what the test put there itself, so it proves nothing: {found}")
    ours = [Path(f).name for f in files if f.startswith(str(state))]
    return (f"neither key of the exit is in {len(files)} files or in the arguments of {len(programs)} programs, as bytes, base64 or hex; {len(ours)} of the files are of the service: "
            f"{', '.join(sorted(set(ours))[:30])}; a key put there on purpose was found all 4 times")


# ------------------------------------------------------------------- the phases


class Report:
    """Everything goes to files first. A machine that cut its own Internet could not tell anybody."""

    def __init__(self, folder):
        self.folder = Path(folder)
        self.folder.mkdir(parents=True, exist_ok=True)
        self.phases = []

    def note(self, text):
        line = f"{time.strftime('%H:%M:%S')} {text}"
        with open(self.folder / "log.txt", "a", encoding="utf-8") as f:
            f.write(line + "\n")
        print(line, flush=True)  # for whoever looks on. The files are what counts.

    def keep(self, name, text):
        (self.folder / name).write_text(text if isinstance(text, str) else json.dumps(text, indent=2), encoding="utf-8")

    def add(self, name, what, result, text, seconds):
        self.phases.append({"phase": name, "what": what, "result": result, "text": text, "seconds": round(seconds, 1)})
        self.note(f"{result} {name}: {text}")
        self.keep("results.json", self.phases)
        self.keep("summary.md", self.markdown())

    def markdown(self):
        rows = [f"| {p['result']} | {p['phase']} | {p['what']} | {cell(p['text'])} | {p['seconds']} |" for p in self.phases]
        return "\n".join(["| Result | Phase | What it asks | What was seen | Seconds |", "|---|---|---|---|---|", *rows]) + "\n"

    def failed(self):
        return [p["phase"] for p in self.phases if p["result"] == "FAIL"]


def cell(text):
    return text.replace("|", "\\|").replace("\n", "<br>")


class Watchdog:
    """A process of its own that opens the network again when a phase takes too long or when the test itself dies."""

    def __init__(self, script, folder):
        self.file = Path(folder) / "deadline"
        self.fired = Path(folder) / "watchdog-fired.txt"
        self.set(float("inf"))
        flags = {"start_new_session": True} if os.name == "posix" else {"creationflags": 0x00000200 | 0x00000008}
        self.p = subprocess.Popen([sys.executable, str(script), "watchdog", str(self.file), str(self.fired), str(os.getpid())],
                                  stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **flags)

    def set(self, deadline):
        new = self.file.with_suffix(".new")
        new.write_text(repr(deadline))
        os.replace(new, self.file)

    @contextlib.contextmanager
    def within(self, seconds):
        self.set(time.time() + seconds)
        try:
            yield
        finally:
            self.set(float("inf"))
        check(not self.fired.exists(), "the watchdog had to open the network")

    def stop(self):
        self.p.kill()
        self.p.wait(10)


class Job:
    """Lets the program that runs this job speak with GitHub.

    It says every minute that the machine is still there. While the guard is on it cannot, which is the point of the guard. After
    about seven minutes without an answer it gives the job up, however well the test is going, and that looks as if the machine had
    stopped. So the network has to be open for a moment between two phases. The diary of that program says when that was enough.
    """
    PATIENCE = 150  # seconds without an answer before the next phase has to wait. The longest one took four minutes.
    WAIT = 90

    def __init__(self, program, report):
        """"program" is the path of Runner.Listener, or nothing when nobody could find it."""
        self.diary = Path(program).parent.parent / "_diag" if program else None
        self.report, self.open_until = report, time.time()

    def answered(self):
        """When GitHub answered last, or nothing without a diary that says so."""
        times = []
        with contextlib.suppress(OSError):
            for file in self.diary.glob("Runner_*.log") if self.diary else ():
                times += re.findall(r"^\[(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)Z INFO JobDispatcher\] Successfully renew job", file.read_text(errors="replace"), re.M)
        return datetime.datetime.fromisoformat(max(times) + "+00:00").timestamp() if times else None

    def rest(self, open_the_network):
        before = self.answered()
        silent = time.time() - (before or self.open_until)
        if silent < self.PATIENCE:
            return
        open_the_network()
        end = time.monotonic() + self.WAIT
        while time.monotonic() < end and (before is None or self.answered() == before):
            time.sleep(1)
        self.open_until = time.time()
        if before and self.answered() == before:
            self.report.note(f"GitHub has not heard from this machine for {silent + self.WAIT:.0f} s, although the network was open")


def watch(deadline_file, fired, owner, open_the_network, alive):
    """The life of the watchdog. It ends after it had to act, or when the test is over."""
    while True:
        try:
            deadline = float(Path(deadline_file).read_text())
        except (OSError, ValueError):
            deadline = float("inf")
        lost = not alive(int(owner))
        if lost and deadline == float("inf"):
            return
        if lost or time.time() > deadline:
            Path(fired).write_text(("the test died" if lost else "the phase took too long") + "\n" + str(open_the_network()))
            if lost:
                return
            Path(deadline_file).write_text("inf")
        time.sleep(0.5)


# ------------------------------------------------- programs of an ordinary user


def bind_to(s, card, v6):
    """Ties a socket to a card, as a program does that wants to go around the VPN."""
    if not card:
        return
    index = int(card) if str(card).isdigit() else socket.if_nametoindex(card)
    if sys.platform == "darwin":
        s.setsockopt(41 if v6 else 0, 125 if v6 else 25, index)  # IPV6_BOUND_IF, IP_BOUND_IF
    elif sys.platform == "win32":
        s.setsockopt(41 if v6 else 0, 31, struct.pack("!I" if not v6 else "=I", index))  # IPV6_UNICAST_IF, IP_UNICAST_IF


def question(name, kind=1):
    labels = b"".join(bytes([len(x)]) + x.encode() for x in name.strip(".").split("."))
    return struct.pack(">HHHHHH", 0x1234, 0x0100, 1, 0, 0, 0) + labels + b"\0" + struct.pack(">HH", kind, 1)


def over_tcp(to, port, card=None):
    v6 = ":" in to
    with socket.socket(socket.AF_INET6 if v6 else socket.AF_INET, socket.SOCK_STREAM) as s:
        s.settimeout(0.7)
        bind_to(s, card, v6)
        s.connect((to, port))
        s.sendall(b"GET / HTTP/1.0\r\n\r\n")
        return s.recv(500).decode(errors="replace").splitlines()[-1:]


def over_udp(to, port, data, card=None):
    v6 = ":" in to
    with socket.socket(socket.AF_INET6 if v6 else socket.AF_INET, socket.SOCK_DGRAM) as s:
        s.settimeout(0.4)
        bind_to(s, card, v6)
        s.sendto(data, (to, port))
        return s.recv(500)


def traffic(seconds, cards, routers):
    """Programs that try every way out: free ones, ones tied to a card, name lookups at the router and at a stranger."""
    ways = {}
    for card in (None, *cards):
        at = f"@{card}" if card else ""
        for v, web in (("4", WEB4), ("6", WEB6)):
            ways[f"tcp{v}{at}"] = lambda web=web, card=card: over_tcp(web, 80, card)
            ways[f"udp{v}{at}"] = lambda web=web, card=card: over_udp(web, ECHO, b"?", card)
        ways[f"dns{at}"] = lambda card=card: over_udp(NAMES, 53, question("n1.where.test"), card)
        for router in routers:
            ways[f"dns-router{at}"] = lambda router=router, card=card: over_udp(router, 53, question("n2.where.test"), card)
    count = {w: {"tried": 0, "answered": 0, "said": {}} for w in ways}
    end = time.monotonic() + seconds

    def work(name, f):
        while time.monotonic() < end:
            count[name]["tried"] += 1
            try:
                f()
                count[name]["answered"] += 1
            except OSError as e:  # what the system says, which need not be what it does
                said = count[name]["said"]
                why = f"{type(e).__name__} {getattr(e, 'winerror', None) or e.errno or ''}".strip()
                said[why] = said.get(why, 0) + 1
            time.sleep(0.05)

    threads = [threading.Thread(target=work, args=x, daemon=True) for x in ways.items()]
    ping = ["ping", "-c", str(max(2, int(seconds * 5))), "-i", "0.2", WEB4] if os.name == "posix" else ["ping", "-n", str(max(2, int(seconds))), "-w", "500", WEB4]
    pings = [subprocess.Popen(ping, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)]
    for t in threads:
        t.start()
    for t in threads:
        t.join(seconds + 5)
    count["icmp"] = {"tried": 1, "answered": 0}
    for p in pings:
        with contextlib.suppress(subprocess.TimeoutExpired):
            p.wait(3)
        p.kill()
        out = p.stdout.read()
        count["icmp"]["answered"] += out.count("ttl=") + out.count("TTL=")
    return count


def flow(to, card, stop):
    """Connections from before the VPN that go on sending. Says when each of them was answered for the last time."""
    last = {"tcp": 0.0, "udp": 0.0}
    sent = {"tcp": 0, "udp": 0}
    done = lambda: Path(stop).exists()  # noqa: E731

    def tcp():
        with contextlib.suppress(OSError), socket.create_connection((to, 80), 3) as s:
            s.sendall(b"GET /drip HTTP/1.1\r\nHost: x\r\n\r\n")
            s.settimeout(0.5)
            while not done():
                sent["tcp"] += 1
                with contextlib.suppress(TimeoutError, socket.timeout):
                    if not s.recv(4096):
                        return
                    last["tcp"] = time.time()

    def udp():
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
            bind_to(s, card, False)
            s.settimeout(0.3)
            with contextlib.suppress(OSError):
                s.connect((to, ECHO))
            while not done():
                sent["udp"] += 1
                with contextlib.suppress(OSError):
                    s.send(b"?")
                    s.recv(100)
                    last["udp"] = time.time()
                time.sleep(0.1)

    threads = [threading.Thread(target=f, daemon=True) for f in (tcp, udp)]
    for t in threads:
        t.start()
    for t in threads:
        t.join(600)
    return {"last": last, "sent": sent}


# What a connection of "older" does: it sends without a pause, it does the same while nobody answers, it waits for "go", or it
# is quiet and only lets the system ask whether the other side is still there.
WAYS = ("busy", "silent", "idle", "kept")


def older(at, count, ready, go, stop, seconds=40.0, gap=0.02):
    """Many connections from before the guard that go on sending through the moment of closing, and a few without any handshake.

    They never end by themselves. That is only for a peer of our own, so it refuses every address on the Internet.
    """
    host, port = at
    check(ipaddress.ip_address(host).is_private, f"refused: {host} is a server of somebody else")
    socks = []

    def one(_):
        with contextlib.suppress(OSError):
            s = socket.create_connection((host, port), 3)
            s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            socks.append(s)

    for i in range(0, count, 16):
        threads = [threading.Thread(target=one, args=(n,), daemon=True) for n in range(i, min(i + 16, count))]
        for t in threads:
            t.start()
        for t in threads:
            t.join(8)
    all_ = [{"port": s.getsockname()[1], "way": WAYS[i % len(WAYS)], "sent": 0, "ended": None, "last": None} for i, s in enumerate(socks)]
    for x, s in zip(all_, socks):
        s.setblocking(False)
        if x["way"] == "kept":
            s.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
            if sys.platform == "win32":
                s.ioctl(socket.SIO_KEEPALIVE_VALS, (1, 300, 300))
    flows = []
    # Four to the peer, and four over the ordinary card to addresses that belong to nobody.
    for to in [(host, port)] * 4 + [(f"198.51.100.{200 + i}", 21300) for i in range(4)]:
        u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        u.setblocking(False)
        try:
            u.connect(to)
            flows.append(u)
        except OSError:
            u.close()
    write(ready, {"connections": all_, "flows": [u.getsockname()[1] for u in flows]})
    end, n = time.monotonic() + seconds, 0
    while time.monotonic() < end and not Path(stop).exists():
        n, talk = n + 1, Path(go).exists()
        for x, s in zip(all_, socks):
            if x["ended"] or x["way"] == "idle" and not talk or x["way"] == "kept" and x["sent"]:
                continue
            try:
                s.send(b"cavevpn-older" * (700 if n % 10 == 0 else 2))  # now and then a piece that the card has to cut
                x["sent"], x["last"] = x["sent"] + 1, time.time()
            except BlockingIOError:
                pass  # it keeps what it could not send yet
            except OSError as e:
                x["ended"] = f"{type(e).__name__} {getattr(e, 'winerror', None) or e.errno or ''} at {time.time():.3f}"
        for u in flows:
            with contextlib.suppress(OSError):
                u.send(b"cavevpn-older")
        time.sleep(gap)
    for s in socks + flows:
        s.close()
    return all_


def write(file, what):
    new = Path(f"{file}.new")
    new.write_text(json.dumps(what), encoding="utf-8")
    os.replace(new, file)


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="what", required=True)
    t = sub.add_parser("traffic")
    t.add_argument("--seconds", type=float, default=2)
    t.add_argument("--card", action="append", default=[])
    t.add_argument("--router", action="append", default=[])
    f = sub.add_parser("flow")
    f.add_argument("--to", required=True)
    f.add_argument("--card")
    f.add_argument("--until", required=True)
    o = sub.add_parser("older")
    o.add_argument("--to", required=True, help="address:port of our own peer")
    o.add_argument("--count", type=int, default=80)
    for name in ("--ready", "--go", "--stop", "--out"):
        o.add_argument(name, required=True)
    args = ap.parse_args()
    only_on_a_hosted_machine()
    if args.what == "older":
        host, port = args.to.rsplit(":", 1)
        return write(args.out, older((host, int(port)), args.count, args.ready, args.go, args.stop))
    print(json.dumps(traffic(args.seconds, args.card, args.router) if args.what == "traffic" else flow(args.to, args.card, args.until)))


if __name__ == "__main__":
    main()
